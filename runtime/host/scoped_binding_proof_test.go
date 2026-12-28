package host

import (
	"database/sql"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/runtime/preview"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/sdk/connectivity"
	sqltransport "github.com/viant/datly-studio/sdk/transport/sql"
	"github.com/viant/datly-studio/studio/authorization"
	"github.com/viant/datly/exec"
	druntime "github.com/viant/datly/runtime"
	"github.com/viant/datly/spec"
	"github.com/viant/datly/typecatalog"
)

func TestPublishedScopedReaderReload(t *testing.T) {
	ctx := t.Context()
	makeDQL := func(id string) string {
		return strings.ReplaceAll(strings.Replace(unscopedRecordsDQL, "SELECT t.id, t.name", "SELECT t.*", 1), "records", id)
	}
	f, err := newScopedHost(t, map[string]string{"east": makeDQL("east"), "east2": makeDQL("east2"), "west": makeDQL("west")}, map[string]authz.Policy{"east": {Mode: "public"}, "east2": {Mode: "public"}, "west": {Mode: "public"}})
	require.NoError(t, err)
	s := f.service
	modify := func(q string, args ...any) {
		t.Helper()
		_, err := s.studio.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	east := namespaceaccess.ID("owner", "east")
	eastKey, err := connectorkey.Local(east, "analytics")
	require.NoError(t, err)
	modify("INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,created_at,updated_at) SELECT 'analytics',driver,dsn_template,owner_id,status,options_json,created_at,updated_at FROM connectors WHERE name='source'")
	for _, id := range []string{"east", "west"} {
		ns := namespaceaccess.ID("owner", id)
		modify("INSERT INTO namespaces(namespace_id,name,owner_id,title,status,created_at,updated_at) VALUES (?,?,'owner',?,'active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", ns, id, id)
		modify("UPDATE components SET default_connector_name='analytics',namespace_id=?,namespace=? WHERE id=?", ns, id, id)
		dql := strings.Replace(makeDQL(id), "$connector('source')", "$connector('analytics')", 1)
		dql = strings.Replace(dql, "#define", "#setting($_ = $cache('local'))\n#define", 1)
		modify("UPDATE component_versions SET authored_dql=?,generated_dql=? WHERE report_id=?", dql, dql, id)
	}
	cacheDir := t.TempDir()
	s.config.ReaderCaches = map[string]*spec.CacheSettings{"local": {Name: "local", Enabled: true, Provider: "afs", Location: cacheDir, TTL: "10m"}}
	destination := func(col, marker string) string {
		dsn := filepath.Join(t.TempDir(), "source.db")
		db, err := sql.Open("sqlite", dsn)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, "create table tasks(id integer primary key,name text not null,"+col+" integer);")
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, "insert into tasks values(1,?,1)", marker)
		require.NoError(t, err)
		require.NoError(t, db.Close())
		return dsn
	}
	original := destination("original", "east-original")
	modify("INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,created_at,updated_at) VALUES (?,'sqlite',?,'owner','active','{}',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", eastKey, original)
	exact, err := s.exactDefinition(ctx, "east", 1)
	require.NoError(t, err)
	require.Equal(t, east, exact.namespaceID)
	require.Equal(t, original, exact.dsn)
	require.NoError(t, s.Reload(ctx, 0))
	published := func(id, marker, column string) {
		t.Helper()
		v, err := s.manager.InvokeComponent(ctx, exec.ComponentRequest{Target: exec.ComponentTarget{Component: spec.Key{Kind: spec.KindComponent, Scope: "example.com/runtime/" + id, Name: id}, Route: spec.RouteRef{Method: "GET", Path: "/" + id}}})
		require.NoError(t, err)
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		require.Contains(t, string(raw), marker)
		require.Contains(t, strings.ToLower(string(raw)), `"`+column+`"`)
	}
	inspectAndPreview := func(id, col, marker string) {
		t.Helper()
		d := preview.Dynamic{StudioDB: s.studio, RootDir: s.config.RootDir, ReaderCaches: s.config.ReaderCaches}
		contract, err := d.InspectContract(ctx, id, 1)
		require.NoError(t, err)
		cols := []string{}
		for _, c := range contract.RootView.Columns {
			cols = append(cols, strings.ToLower(c.Name))
		}
		require.Contains(t, cols, col)
		v, err := d.Execute(ctx, id, 1, sdk.PreviewInput{})
		require.NoError(t, err)
		require.Contains(t, string(v.Data), marker)
	}
	published("east", "east-original", "original")
	inspectAndPreview("east", "original", "east-original")
	published("west", "alpha-101", "name")
	entries, err := os.ReadDir(cacheDir)
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	authorizer, err := authorization.NewSDKAuthorizer(s.studio)
	require.NoError(t, err)
	defer authorizer.Close(ctx)
	client, err := sdk.NewClient(&sqltransport.Transport{DB: s.studio, Authorizer: authorizer, Probe: connectivity.SQLProbe{}})
	require.NoError(t, err)
	owner := sdk.WithPrincipal(ctx, sdk.Principal{Subject: "owner"})
	api := client.Connectors()
	binding, err := api.GetScoped(owner, east, "analytics")
	require.NoError(t, err)
	replacement := destination("replacement", "east-replaced")
	edited, err := api.UpdateScoped(owner, east, "analytics", sdk.UpdateConnectorInput{DSNTemplate: &replacement, ETag: binding.ETag})
	require.NoError(t, err)
	probe, err := api.TestScoped(owner, east, "analytics")
	require.NoError(t, err)
	require.Equal(t, "passed", probe.Status)
	_, err = api.ActivateScoped(owner, east, "analytics", edited.ETag)
	require.NoError(t, err)
	inspectAndPreview("east", "replacement", "east-replaced")
	published("east", "east-original", "original")
	published("west", "alpha-101", "name")
	require.NoError(t, s.Reload(ctx, 0))
	published("east", "east-replaced", "replacement")
	published("west", "alpha-101", "name")
	// Model an encoded default retained after a global binding became available.
	modify("UPDATE components SET default_connector_name=? WHERE id='east'", eastKey)
	modify("UPDATE components SET default_connector_name='analytics',namespace_id=?,namespace='east' WHERE id='east2'", east)
	east2DQL := strings.Replace(makeDQL("east2"), "$connector('source')", "$connector('analytics')", 1)
	modify("UPDATE component_versions SET authored_dql=?,generated_dql=? WHERE report_id='east2'", east2DQL, east2DQL)
	westKey, err := connectorkey.Local(namespaceaccess.ID("owner", "west"), "analytics")
	require.NoError(t, err)
	modify("INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,created_at,updated_at) VALUES (?,'sqlite',?,'owner','active','{}',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", westKey, destination("western", "west-local"))
	binding, err = api.GetScoped(owner, east, "analytics")
	require.NoError(t, err)
	require.NoError(t, api.DeleteScoped(owner, east, "analytics", binding.ETag))
	for _, id := range []string{"east", "east2"} {
		inspectAndPreview(id, "name", "alpha-101")
	}
	inspectAndPreview("west", "western", "west-local")
	require.NoError(t, s.Reload(ctx, 0))
	for _, id := range []string{"east", "east2"} {
		published(id, "alpha-101", "name")
	}
	published("west", "west-local", "western")

}

func TestPublishedChildWarmupOnlyConnector(t *testing.T) {
	for _, tc := range []struct {
		name       string
		withGlobal bool
	}{{"override", true}, {"independent", false}} {
		t.Run(tc.name, func(t *testing.T) { testPublishedChildWarmupOnlyConnector(t, tc.withGlobal) })
	}
}

func testPublishedChildWarmupOnlyConnector(t *testing.T, withGlobal bool) {
	ctx := t.Context()
	fixture, err := newScopedHost(t, map[string]string{"records": unscopedRecordsDQL, "healthy": strings.ReplaceAll(unscopedRecordsDQL, "records", "healthy")}, map[string]authz.Policy{"records": {Mode: "public"}, "healthy": {Mode: "public"}})
	require.NoError(t, err)
	s := fixture.service
	namespace := namespaceaccess.ID("owner", "general")
	for _, source := range []struct{ name, scope, marker string }{{"child", "", "global-child"}, {"child", namespace, "local-child"}, {"batch", "", "global-batch"}, {"batch", namespace, "local-batch"}} {
		if source.scope == "" && !withGlobal {
			continue
		}
		dsn := filepath.Join(t.TempDir(), "records.db")
		db, err := sql.Open("sqlite", dsn)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, "CREATE TABLE tasks(id INTEGER PRIMARY KEY,name TEXT); INSERT INTO tasks VALUES(1,?)", source.marker)
		require.NoError(t, err)
		require.NoError(t, db.Close())
		name := source.name
		if source.scope != "" {
			name, err = connectorkey.Local(source.scope, name)
			require.NoError(t, err)
		}
		_, err = s.studio.ExecContext(ctx, "INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,created_at,updated_at) VALUES(?,'sqlite',?,'owner','active','{}',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", name, dsn)
		require.NoError(t, err)
	}
	cacheDir := t.TempDir()
	s.config.ReaderCaches = map[string]*spec.CacheSettings{"storage": {Enabled: true, Location: cacheDir, TTL: "10m"}, "policy": {Warmup: &spec.CacheWarmupSettings{IndexColumn: "id", Connector: "batch"}}}
	dql := strings.Replace(unscopedRecordsDQL, "type(records,'Record')", "type(records,'Record'), children.*, type(children,'Child'), use_connector(children,'child'), use_cache(children,'storage'), cache_warmup(children,'policy')", 1) + "\nLEFT JOIN (SELECT id,name FROM tasks) children ON children.id=records.id"
	_, err = s.studio.ExecContext(ctx, "UPDATE component_versions SET authored_dql=?,generated_dql=? WHERE report_id='records'", dql, dql)
	require.NoError(t, err)
	build, err := s.compile(ctx, typecatalog.NewCatalog(), nil)
	require.NoError(t, err)
	defer build.Shutdown(ctx)
	rt, err := druntime.NewRuntime(build.Components, druntime.WithResources(build.Resources))
	require.NoError(t, err)
	defer rt.Shutdown(ctx)
	target := exec.ComponentTarget{Component: spec.Key{Kind: spec.KindComponent, Scope: "example.com/runtime/records", Name: "records"}, Route: spec.RouteRef{Method: "GET", Path: "/records"}}
	v, err := rt.InvokeComponent(ctx, exec.ComponentRequest{Target: target})
	require.NoError(t, err)
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	require.Contains(t, string(raw), "local-child")
	count, err := rt.Warmup(ctx, target)
	require.NoError(t, err)
	require.Positive(t, count)
	found := false
	require.NoError(t, filepath.WalkDir(cacheDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		require.NotContains(t, string(data), "global-batch")
		found = found || strings.Contains(string(data), "local-batch")
		return err
	}))
	require.True(t, found, "child warmup must query the namespace-specific batch database")
	batchKey, err := connectorkey.Local(namespace, "batch")
	require.NoError(t, err)
	_, err = s.studio.ExecContext(ctx, "UPDATE connectors SET status='disabled' WHERE name=?", batchKey)
	require.NoError(t, err)
	defs, err := s.definitions(ctx, nil)
	require.NoError(t, err)
	var failures []sdk.Diagnostic
	partial, err := s.compileDefinitionsObserved(ctx, typecatalog.NewCatalog(), defs, &failures, nil)
	require.NoError(t, err)
	defer partial.Shutdown(ctx)
	require.NotEmpty(t, failures)
	for _, failure := range failures {
		require.Equal(t, "records", failure.Field)
	}
	recovered, err := druntime.NewRuntime(partial.Components, druntime.WithResources(partial.Resources))
	require.NoError(t, err)
	defer recovered.Shutdown(ctx)
	_, err = recovered.InvokeComponent(ctx, exec.ComponentRequest{Target: target})
	require.Error(t, err)
	healthy := exec.ComponentTarget{Component: spec.Key{Kind: spec.KindComponent, Scope: "example.com/runtime/healthy", Name: "healthy"}, Route: spec.RouteRef{Method: "GET", Path: "/healthy"}}
	_, err = recovered.InvokeComponent(ctx, exec.ComponentRequest{Target: healthy})
	require.NoError(t, err)
}
