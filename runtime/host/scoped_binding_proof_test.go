package host

import (
	"database/sql"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/runtime/preview"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly/exec"
	druntime "github.com/viant/datly/runtime"
	"github.com/viant/datly/spec"
	"github.com/viant/datly/typecatalog"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScopedOrdinaryReaderProof(t *testing.T) {
	ctx := t.Context()
	makeDQL := func(id string) string {
		return strings.ReplaceAll(strings.Replace(unscopedRecordsDQL, "SELECT t.id, t.name", "SELECT t.*", 1), "records", id)
	}
	f, err := newScopedHost(t, map[string]string{"east": makeDQL("east"), "west": makeDQL("west")}, map[string]authz.Policy{"east": {Mode: "public"}, "west": {Mode: "public"}})
	require.NoError(t, err)
	s := f.service
	modify := func(q string, args ...any) {
		t.Helper()
		_, err := s.studio.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	east := namespaceaccess.ID("owner", "east")
	for _, id := range []string{"east", "west"} {
		ns := namespaceaccess.ID("owner", id)
		modify("INSERT INTO namespaces(namespace_id,name,owner_id,title,status,created_at,updated_at) VALUES (?,?,'owner',?,'active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", ns, id, id)
		modify("UPDATE components SET namespace_id=?,namespace=? WHERE id=?", ns, id, id)
		dql := strings.Replace(makeDQL(id), "#define", "#setting($_ = $cache('local'))\n#define", 1)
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
	modify("INSERT INTO connectors(scope_id,name,driver,dsn_template,owner_id,status,options_json,created_at,updated_at) VALUES (?,'source','sqlite',?,'owner','active','{}',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", east, original)
	exact, err := s.exactDefinition(ctx, "east", 1)
	require.NoError(t, err)
	require.Equal(t, east, exact.namespaceID)
	require.Equal(t, original, exact.dsn)
	require.NoError(t, s.Reload(ctx, 0))
	published := func(id, marker string) {
		t.Helper()
		v, err := s.manager.InvokeComponent(ctx, exec.ComponentRequest{Target: exec.ComponentTarget{Component: spec.Key{Kind: spec.KindComponent, Scope: "example.com/runtime/" + id, Name: id}, Route: spec.RouteRef{Method: "GET", Path: "/" + id}}})
		require.NoError(t, err)
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		require.Contains(t, string(raw), marker)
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
	inspectAndPreview("east", "original", "east-original")
	published("east", "east-original")
	published("west", "alpha-101")
	entries, err := os.ReadDir(cacheDir)
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	modify("UPDATE connectors SET dsn_template=?,etag=etag+1 WHERE scope_id=? AND name='source'", destination("replacement", "east-replaced"), east)
	inspectAndPreview("east", "replacement", "east-replaced")
	published("east", "east-original")
	published("west", "alpha-101")
	require.NoError(t, s.Reload(ctx, 0))
	published("east", "east-replaced")
	published("west", "alpha-101")
}

func TestPublishedChildWarmupOnlyConnector(t *testing.T) {
	ctx := t.Context()
	fixture, err := newScopedHost(t, map[string]string{"records": unscopedRecordsDQL, "healthy": strings.ReplaceAll(unscopedRecordsDQL, "records", "healthy")}, map[string]authz.Policy{"records": {Mode: "public"}, "healthy": {Mode: "public"}})
	require.NoError(t, err)
	s := fixture.service
	namespace := namespaceaccess.ID("owner", "general")
	for _, source := range []struct{ name, scope, marker string }{{"child", "", "global-child"}, {"child", namespace, "local-child"}, {"batch", "", "global-batch"}, {"batch", namespace, "local-batch"}} {
		dsn := filepath.Join(t.TempDir(), "records.db")
		db, err := sql.Open("sqlite", dsn)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, "CREATE TABLE tasks(id INTEGER PRIMARY KEY,name TEXT); INSERT INTO tasks VALUES(1,?)", source.marker)
		require.NoError(t, err)
		require.NoError(t, db.Close())
		_, err = s.studio.ExecContext(ctx, "INSERT INTO connectors(scope_id,name,driver,dsn_template,owner_id,status,options_json,created_at,updated_at) VALUES(?,?,'sqlite',?,'owner','active','{}',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", source.scope, source.name, dsn)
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
	_, err = s.studio.ExecContext(ctx, "UPDATE connectors SET status='disabled' WHERE scope_id=? AND name='batch'", namespace)
	require.NoError(t, err)
	defs, err := s.definitions(ctx, nil)
	require.NoError(t, err)
	var failures []sdk.Diagnostic
	partial, err := s.compileDefinitionsObserved(ctx, typecatalog.NewCatalog(), defs, &failures)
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
