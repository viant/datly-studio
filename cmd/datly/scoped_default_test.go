package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/sdk"
)

func checkLocalDefaultPreview(t *testing.T, server http.Handler, request func(string, string) *http.Request) {
	call := func(namespace, op string, input any, status int) []byte {
		t.Helper()
		payload, err := json.Marshal(input)
		require.NoError(t, err)
		req := request("/v1/studio/sdk/"+op, string(payload))
		if namespace != "" {
			req.Header.Set("X-Studio-Namespace", namespace)
		}
		res := httptest.NewRecorder()
		server.ServeHTTP(res, req)
		require.Equal(t, status, res.Code, res.Body.String())
		require.NotContains(t, res.Body.String(), "scoped:")
		return res.Body.Bytes()
	}
	east, west := namespaceaccess.ID("alice", "east"), namespaceaccess.ID("alice", "west")
	for _, ns := range []string{"east", "west"} {
		call("", "namespaces.create", map[string]any{"name": ns, "title": ns}, 200)
	}
	provision := func(scope, marker string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "markers.db")
		db, err := sql.Open("sqlite", path)
		require.NoError(t, err)
		_, err = db.ExecContext(t.Context(), "CREATE TABLE markers(id INTEGER PRIMARY KEY,name TEXT); INSERT INTO markers VALUES(1,?)", marker)
		require.NoError(t, err)
		require.NoError(t, db.Close())
		args := map[string]any{"name": "my_db", "driver": "sqlite", "dsnTemplate": path}
		target := map[string]any{"name": "my_db"}
		if scope != "" {
			args["scopeId"] = scope
			target["scopeId"] = scope
		}
		call(scope, "connectors.create", args, 200)
		require.Contains(t, string(call(scope, "connectors.test", target, 200)), "passed")
		target["etag"] = 1
		call(scope, "connectors.activate", target, 200)
	}
	provision(east, "east-marker")
	input := map[string]any{"slug": "local-default", "title": "Local default", "defaultConnectorName": "my_db"}
	call(west, "components.create", input, 404)
	var report sdk.Component
	require.NoError(t, json.Unmarshal(call(east, "components.create", input, 200), &report))
	require.Equal(t, "my_db", report.DefaultConnectorName)
	require.NotEmpty(t, report.ID)
	require.Contains(t, string(call(east, "components.get", map[string]any{"id": report.ID}, 200)), `"defaultConnectorName":"my_db"`)
	var matches sdk.ComponentPage
	require.NoError(t, json.Unmarshal(call(east, "components.list", map[string]any{"connectorName": "my_db"}, 200), &matches))
	require.Len(t, matches.Items, 1)
	require.Equal(t, report.ID, matches.Items[0].ID)
	require.Equal(t, "my_db", matches.Items[0].DefaultConnectorName)

	dql := fmt.Sprintf("#package('%s')\n#setting($_ = $route('/markers','GET'))\n#define($_ = $Rows<[]*Marker>(output/view))\nSELECT markers.*, type(markers,'Marker') FROM (SELECT id,name FROM markers) markers", report.ComponentScope)
	call(east, "versions.create", map[string]any{"reportId": report.ID, "input": map[string]any{"authoringMode": "dql", "authoredDql": dql}}, 200)
	preview := func() {
		t.Helper()
		rows := string(call(east, "preview.execute", map[string]any{"reportId": report.ID, "versionNo": 1}, 200))
		require.Contains(t, rows, "east-marker")
		require.NotContains(t, rows, "global-marker")
	}
	preview()
	provision("", "global-marker")
	preview()
	// A disabled local binding shadows an active global for new components too.
	var local sdk.Connector
	require.NoError(t, json.Unmarshal(call(east, "connectors.get", map[string]any{"scopeId": east, "name": "my_db"}, 200), &local))
	call(east, "connectors.disable", map[string]any{"scopeId": east, "name": "my_db", "etag": local.ETag}, 200)
	input["slug"] = "disabled-default"
	call(east, "components.create", input, 400)
	var inherited sdk.Component
	require.NoError(t, json.Unmarshal(call(west, "components.create", input, 200), &inherited))
	require.Equal(t, "my_db", inherited.DefaultConnectorName)
}
