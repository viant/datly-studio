package execute

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/runtime/preview"
	"github.com/viant/datly-studio/studio/host"
	"github.com/viant/datly/observability"
	druntime "github.com/viant/datly/runtime"
)

func checkIndexedReplay(t *testing.T, db *sql.DB, handler http.Handler, bearer, source string) {
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	dest := func(marker string) string {
		path := filepath.Join(t.TempDir(), "fixture.db")
		data, err := sql.Open("sqlite", path)
		require.NoError(t, err)
		_, err = data.ExecContext(ctx, "CREATE TABLE records(ID INTEGER PRIMARY KEY, NAME TEXT); INSERT INTO records VALUES(1,?),(2,?)", marker, marker+"-cold")
		require.NoError(t, err)
		require.NoError(t, data.Close())
		return path
	}
	east, west := namespaceaccess.ID("owner", "east"), namespaceaccess.ID("owner", "west")
	for _, ns := range []struct{ id, name string }{{east, "east"}, {west, "west"}} {
		exec("INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,'owner',?,?,'active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", ns.id, ns.name, ns.name)
	}
	call := func(op string, args map[string]any, want int) map[string]any {
		t.Helper()
		body, err := json.Marshal(args)
		require.NoError(t, err)
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/studio/sdk/connectors."+op, bytes.NewReader(body))
		req.Header.Set("Authorization", bearer)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		require.Equal(t, want, res.Code, res.Body.String())
		require.NotContains(t, res.Body.String(), "scoped:")
		if want == http.StatusNoContent {
			return nil
		}
		var out map[string]any
		require.NoError(t, json.Unmarshal(res.Body.Bytes(), &out))
		return out
	}
	t.Run("explicit child uses its namespace connector with a global main default", func(t *testing.T) {
		childDQL := strings.Replace(source, "type(records,'Record')", "type(records,'Record'), items.*, type(items,'Item'), use_connector(items,'my_db')", 1) +
			" LEFT JOIN (SELECT id,name FROM records) items ON items.id=records.id"
		exec("UPDATE component_versions SET authored_dql=?,generated_dql=?,source_revision=source_revision+1 WHERE report_id='reader'", childDQL, childDQL)
		read := func(ns, namespace string) *httptest.ResponseRecorder {
			exec("UPDATE components SET namespace_id=?,namespace=? WHERE id='reader'", ns, namespace)
			exec("UPDATE component_versions SET namespace_id=? WHERE report_id='reader'", ns)
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/studio/sdk/preview.execute", strings.NewReader(`{"reportId":"reader","versionNo":1}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", bearer)
			req.Header.Set("X-Studio-Namespace", ns)
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			return res
		}
		for _, ns := range []struct{ id, name string }{{east, "east"}, {west, "west"}} {
			target := map[string]any{"scopeId": ns.id, "name": "my_db"}
			call("create", map[string]any{"scopeId": ns.id, "name": "my_db", "driver": "sqlite", "dsnTemplate": dest(ns.name + "-items")}, 200)
			require.Equal(t, "passed", call("test", target, 200)["status"])
			target["etag"] = 1
			call("activate", target, 200)
			res := read(ns.id, ns.name)
			require.Equal(t, 200, res.Code, res.Body.String())
			require.Contains(t, res.Body.String(), ns.name+"-items")
			if ns.id == east {
				denied := read(west, "west")
				require.GreaterOrEqual(t, denied.Code, 400, denied.Body.String())
				require.NotContains(t, denied.Body.String(), "east-items")
			}
		}
		call("get", map[string]any{"name": "my_db"}, 404)
		target := map[string]any{"scopeId": east, "name": "my_db"}
		target["etag"] = call("get", target, 200)["etag"]
		target["etag"] = call("disable", target, 200)["etag"]
		call("delete", target, 204)
		call("get", target, 404)
		require.GreaterOrEqual(t, read(east, "east").Code, 400)
		res := read(west, "west")
		require.Equal(t, 200, res.Code, res.Body.String())
		require.Contains(t, res.Body.String(), "west-items")
	})
	for _, binding := range []struct{ scope, marker string }{{"", "global-primary"}, {east, "east-primary"}} {
		path := dest(binding.marker)
		create := map[string]any{"name": "analytics", "driver": "sqlite", "dsnTemplate": "file:" + path + "?mode=rw"}
		test := map[string]any{"name": "analytics"}
		activate := map[string]any{"name": "analytics", "etag": 1}
		if binding.scope != "" {
			create["scopeId"], test["scopeId"], activate["scopeId"] = east, east, east
		}
		require.Equal(t, "draft", call("create", create, 200)["status"])
		call("activate", activate, 400)
		if binding.scope != "" {
			globalEvidence := func() string {
				var snapshot string
				require.NoError(t, db.QueryRowContext(ctx, "SELECT json_array(status,etag,last_test_status,last_test_error_code,last_tested_at,updated_at) FROM connectors WHERE name='analytics'").Scan(&snapshot))
				return snapshot
			}
			before := globalEvidence()
			require.NoError(t, os.Rename(path, path+".offline"))
			require.Equal(t, "failed", call("test", test, 200)["status"])
			call("activate", activate, 400)
			require.Equal(t, before, globalEvidence())
			require.NoError(t, os.Rename(path+".offline", path))
		}
		require.Equal(t, "passed", call("test", test, 200)["status"])
		activate["etag"] = 99
		call("activate", activate, 409)
		activate["etag"] = 1
		require.Equal(t, "active", call("activate", activate, 200)["status"])
	}
	source = strings.Replace(source, "$connector('main')", "$connector('analytics')", 1)
	exec("UPDATE components SET default_connector_name='analytics' WHERE id='reader'")
	physical := func(scope, name string) string {
		key, err := connectorkey.Local(scope, name)
		require.NoError(t, err)
		return key
	}
	for _, binding := range []struct{ scope, marker string }{{east, "east-warmed"}, {west, "west-batch"}} {
		target := map[string]any{"scopeId": binding.scope, "name": "batch"}
		call("create", map[string]any{"scopeId": binding.scope, "name": "batch", "driver": "sqlite", "dsnTemplate": dest(binding.marker)}, 200)
		require.Equal(t, "passed", call("test", target, 200)["status"])
		target["etag"] = 1
		call("activate", target, 200)
	}
	cacheDir := t.TempDir()
	dql := strings.Replace(source, "#define", "#setting($_ = $cache('records','10m').WithLocation('"+cacheDir+"'))\n#setting($_ = $cache_warmup('ID','IndexParameter=ID','Connector=batch','Limit=0'))\n#define($_ = $ID<*int>(query/id).Optional().WithPredicate(0,'equal','v','ID'))\n#define", 1)
	dql = strings.Replace(dql, "SELECT * FROM records", `SELECT ID, NAME FROM records v ${predicate.Builder().CombineAnd($predicate.FilterGroup(0,"AND")).Build("WHERE")}`, 1)
	exec("UPDATE component_versions SET namespace_id=?,authored_dql=?,generated_dql=?,source_revision=source_revision+1 WHERE report_id='reader'", east, dql, dql)
	move := func(ns, name string) {
		exec("UPDATE components SET namespace_id=?,namespace=? WHERE id='reader'", ns, name)
		exec("UPDATE component_versions SET namespace_id=? WHERE report_id='reader'", ns)
	}
	move(east, "east")
	logfile, err := os.Create(filepath.Join(t.TempDir(), "native.log"))
	require.NoError(t, err)
	defer logfile.Close()
	enabled, sqlText := true, false
	stdout := os.Stdout
	os.Stdout = logfile
	observer, err := druntime.NewObservability(druntime.ObservabilityConfig{Logging: &observability.Logging{EnableAudit: &enabled, EnableTracing: &enabled, IncludeSQL: &sqlText}})
	os.Stdout = stdout
	require.NoError(t, err)
	defer observer.Shutdown(ctx)
	h, err := host.NewAuthoring(host.AuthoringConfig{Config: host.Config{Observability: observer}})
	require.NoError(t, err)
	handler = h.Middleware(handler)
	previewRequest := func(t *testing.T, ns string, id int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]any{"reportId": "reader", "versionNo": 1, "input": map[string]any{"input": map[string]int{"id": id}}})
		require.NoError(t, err)
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/studio/sdk/preview.execute", bytes.NewReader(body))
		req.Header.Set("Authorization", bearer)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Studio-Namespace", ns)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	request := func(t *testing.T, ns, want string, id int, hit bool) {
		start, err := logfile.Stat()
		require.NoError(t, err)
		res := previewRequest(t, ns, id)
		require.Equal(t, 200, res.Code, res.Body.String())
		logs, err := os.ReadFile(logfile.Name())
		require.NoError(t, err)
		trace := logs[start.Size():]
		var out Output
		require.NoError(t, json.Unmarshal(res.Body.Bytes(), &out))
		require.Contains(t, string(out.Data), want)
		require.Contains(t, string(trace), "datly cache read")
		if id == 2 {
			require.Contains(t, string(trace), "found_warmup=false found_lazy=false")
		}
		require.Equal(t, hit, bytes.Contains(trace, []byte("found_warmup=true")))
	}
	t.Run("east local primary", func(t *testing.T) { request(t, east, "east-primary-cold", 2, false) })
	warm := preview.Dynamic{StudioDB: db, ModulePath: h.ModulePath(), Observability: observer}
	result, err := warm.Warmup(ctx, "reader", 1)
	require.NoError(t, err)
	require.Positive(t, result.Entries)
	t.Run("east warmed", func(t *testing.T) { request(t, east, "east-warmed", 1, true) })
	// Relocate the disposable reader to hold the DQL, component key, index and cache path constant.
	move(west, "west")
	t.Run("west isolated", func(t *testing.T) { request(t, west, "global-primary", 1, false) })
	move(east, "east")
	exec("UPDATE connectors SET dsn_template=? WHERE name=?", dest("east-batch-replaced"), physical(east, "batch"))
	t.Run("warmup source redirected", func(t *testing.T) { request(t, east, "east-warmed", 1, true) })
	batch := map[string]any{"name": "batch", "scopeId": east}
	batch["etag"] = call("get", batch, 200)["etag"]
	call("disable", batch, 200)
	t.Run("east batch disabled", func(t *testing.T) {
		request(t, east, "east-warmed", 1, true)
	})
	local := map[string]any{"scopeId": east, "name": "analytics"}
	global := map[string]any{"name": "analytics"}
	before := call("get", global, 200)
	old := call("get", local, 200)
	require.Equal(t, before["etag"], old["etag"])
	require.Equal(t, "active", old["status"])
	patch := map[string]any{"scopeId": east, "name": "analytics", "input": map[string]any{"etag": old["etag"], "dsnTemplate": dest("east-new-primary")}}
	updated := call("update", patch, 200)
	require.Equal(t, "analytics", updated["name"])
	require.Equal(t, "draft", updated["status"])
	edited := call("get", local, 200)
	patch["input"].(map[string]any)["dsnTemplate"] = "stale-destination"
	call("update", patch, 409)
	require.Equal(t, edited, call("get", local, 200))
	require.Equal(t, "draft", edited["status"])
	require.Equal(t, old["etag"].(float64)+1, edited["etag"])
	require.Empty(t, edited["lastTestStatus"])
	require.Empty(t, edited["lastTestedAt"])
	activate := map[string]any{"scopeId": east, "name": "analytics", "etag": edited["etag"]}
	call("activate", activate, 400)
	move(west, "west")
	request(t, west, "global-primary-cold", 2, false)
	move(east, "east")
	require.Equal(t, "passed", call("test", local, 200)["status"])
	require.Equal(t, "active", call("activate", activate, 200)["status"])
	require.Equal(t, before, call("get", global, 200))
	t.Run("redirected east primary", func(t *testing.T) { request(t, east, "east-new-primary-cold", 2, false) })
	t.Run("disabled override blocks only east", func(t *testing.T) {
		current := call("get", local, 200)
		args := map[string]any{"scopeId": east, "name": "analytics", "etag": current["etag"]}
		disabled := call("disable", args, 200)
		require.Equal(t, "disabled", disabled["status"])
		require.Equal(t, current["etag"].(float64)+1, disabled["etag"])
		require.Equal(t, "passed", disabled["lastTestStatus"])
		require.NotEmpty(t, current["lastTestedAt"])
		require.Equal(t, current["lastTestedAt"], disabled["lastTestedAt"])
		call("disable", args, 409)
		blocked := previewRequest(t, east, 2)
		require.Equal(t, http.StatusConflict, blocked.Code, blocked.Body.String())
		require.Contains(t, blocked.Body.String(), "connector is unavailable")
		var response map[string]any
		require.NoError(t, json.Unmarshal(blocked.Body.Bytes(), &response))
		require.NotContains(t, response, "data")
		move(west, "west")
		request(t, west, "global-primary", 1, false)
		require.Equal(t, before, call("get", global, 200))
		move(east, "east")
		args["etag"] = disabled["etag"]
		require.Equal(t, "active", call("activate", args, 200)["status"])
		request(t, east, "east-new-primary", 1, false)
	})
	t.Run("removed override restores global", func(t *testing.T) {
		current := call("get", local, 200)
		args := map[string]any{"scopeId": east, "name": "analytics", "etag": current["etag"]}
		disabled := call("disable", args, 200)
		call("delete", args, 409)
		require.Equal(t, disabled["etag"], call("get", local, 200)["etag"])
		require.Equal(t, http.StatusConflict, previewRequest(t, east, 1).Code)
		args["etag"] = disabled["etag"]
		call("delete", args, 204)
		call("get", local, 404)
		request(t, east, "global-primary", 1, false)
		move(west, "west")
		request(t, west, "global-primary", 1, false)
		require.Equal(t, before, call("get", global, 200))
		recreated := call("create", map[string]any{"name": "analytics", "scopeId": east, "driver": "sqlite", "dsnTemplate": dest("east-recreated")}, 200)
		require.Equal(t, disabled["etag"].(float64)+2, recreated["etag"])
		require.Equal(t, "draft", recreated["status"])
		move(east, "east")
		require.Equal(t, 409, previewRequest(t, east, 1).Code)
		call("delete", args, 409)
		call("update", map[string]any{"name": "analytics", "scopeId": east, "input": map[string]any{"etag": disabled["etag"], "description": "stale"}}, 409)
		args["etag"] = recreated["etag"]
		call("activate", args, 400)
		require.Equal(t, "passed", call("test", local, 200)["status"])
		call("activate", args, 200)
		request(t, east, "east-recreated", 1, false)
		move(west, "west")
		request(t, west, "global-primary", 1, false)
		require.Equal(t, before, call("get", global, 200))
	})
}
