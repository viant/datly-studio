package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/runtime/accessprovider"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/sdk/connectivity"
	transport "github.com/viant/datly-studio/sdk/transport/sql"
	"github.com/viant/datly-studio/studio/authorization"
)

func checkManagerConnectorAccess(t *testing.T, server http.Handler, request func(string, string) *http.Request, db *sql.DB, token, dsn string, callMCP func(string, map[string]any) (int, []byte)) {
	t.Helper()
	t.Setenv("STUDIO_NAMESPACE_ADMIN_ROLE", "")
	ctx := t.Context()
	managed := namespaceaccess.ID("alice", "connector.managed")
	unmanaged := namespaceaccess.ID("alice", "connector.unmanaged")
	for _, ns := range []struct{ id, name, grants string }{
		{managed, "connector.managed", `{"view":["READER"],"manage":["TEAM_MANAGER"]}`},
		{unmanaged, "connector.unmanaged", `{"view":["READER","TEAM_MANAGER"],"manage":[]}`},
	} {
		_, err := db.ExecContext(ctx, `INSERT INTO namespaces(namespace_id,name,title,owner_id,status,allowed_roles_json,created_at,updated_at)
			VALUES(?,?,?,'alice','active',?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, ns.id, ns.name, ns.name, ns.grants)
		require.NoError(t, err)
	}
	const global, local, outside = "visibility-global", "visibility-local", "visibility-outside"
	localDSN := filepath.Join(t.TempDir(), "explorer-local.db")
	localDB, err := sql.Open("sqlite", localDSN)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, localDB.Close()) })
	_, err = localDB.ExecContext(ctx, "CREATE TABLE local_explorer_fixture (value INTEGER NOT NULL)")
	require.NoError(t, err)
	_, err = localDB.ExecContext(ctx, "INSERT INTO local_explorer_fixture (value) VALUES (731)")
	require.NoError(t, err)
	for _, binding := range []struct{ namespace, name string }{{"", global}, {managed, local}, {unmanaged, outside}} {
		name := binding.name
		if binding.namespace != "" {
			var err error
			name, err = connectorkey.Local(binding.namespace, binding.name)
			require.NoError(t, err)
		}
		connectorDSN := dsn
		if binding.namespace == managed {
			connectorDSN = localDSN
		}
		_, err := db.ExecContext(ctx, `INSERT INTO connectors(name,driver,dsn_template,owner_id,status,etag,created_at,updated_at)
			VALUES(?,'sqlite',?,'alice','active',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, name, connectorDSN)
		require.NoError(t, err)
	}
	withRole := func(req *http.Request, role string) *http.Request {
		req.Header.Set("Authorization", "Bearer "+token)
		provider := namespaceAdminProvider{facts: authz.Facts{Subject: "bob", Issuer: "https://idp.viantinc.com", Tenant: "test",
			Roles: []string{role}, ValidUntil: time.Now().Add(time.Minute)}}
		return req.WithContext(accessprovider.WithProvider(req.Context(), provider))
	}
	call := func(operation, role string, input map[string]any, status int) []byte {
		t.Helper()
		body, err := json.Marshal(input)
		require.NoError(t, err)
		response := httptest.NewRecorder()
		req := withRole(request("/v1/studio/sdk/"+operation, string(body)), role)
		if namespaceID, ok := input["namespaceId"].(string); ok {
			req.Header.Set("X-Studio-Namespace", namespaceID)
		}
		server.ServeHTTP(response, req)
		require.Equal(t, status, response.Code, "%s (%s, %v): %s", operation, role, input["defaultConnectorName"], response.Body.String())
		return response.Body.Bytes()
	}
	checkNames := func(page *sdk.ConnectorPage, want ...string) {
		t.Helper()
		names := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			names = append(names, item.Name)
		}
		require.ElementsMatch(t, want, names)
	}
	authorizer, err := authorization.NewSDKAuthorizer(db)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, authorizer.Close(context.WithoutCancel(ctx))) })
	legacy := &transport.Transport{DB: db, Authorizer: authorizer, Catalog: connectivity.SQLCatalog{}}
	client, err := sdk.NewClient(legacy)
	require.NoError(t, err)
	for _, tc := range []struct {
		role, namespace string
		want            []string
	}{
		{"TEAM_MANAGER", "", []string{global, local}},
		{"READER", "", []string{global}},
		{"TEAM_MANAGER", managed, []string{global, local}},
		{"TEAM_MANAGER", unmanaged, nil},
		{"READER", managed, nil},
	} {
		args := map[string]any{"includeScoped": true, "query": "visibility-"}
		sdkInput := sdk.ListConnectorsInput{IncludeScoped: true, Query: "visibility-"}
		if tc.namespace != "" {
			args["effectiveForNamespaceId"] = tc.namespace
			sdkInput.EffectiveForNamespaceID = &tc.namespace
		}
		body := call("connectors.list", tc.role, args, 200)
		require.NotContains(t, string(body), dsn)
		var page sdk.ConnectorPage
		require.NoError(t, json.Unmarshal(body, &page))
		checkNames(&page, tc.want...)
		trusted := withRole(httptest.NewRequest(http.MethodGet, "/", nil), tc.role).Context()
		trusted = sdk.WithVerifiedCredential(sdk.WithPrincipal(trusted, sdk.Principal{Subject: "bob"}), sdk.VerifiedCredential{Bearer: token})
		sdkPage, err := client.Connectors().List(trusted, sdkInput)
		require.NoError(t, err)
		checkNames(sdkPage, tc.want...)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO connectors(name,driver,dsn_template,owner_id,status,etag,created_at,updated_at)
		VALUES(?,'sqlite',?,'alice','active',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, local, dsn)
	require.NoError(t, err)
	browse := map[string]any{"name": local, "scopeId": managed, "input": map[string]any{"schema": "main", "limit": 25}}
	require.Contains(t, string(call("connectors.tables", "TEAM_MANAGER", browse, 200)), "local_explorer_fixture")
	call("connectors.tables", "READER", browse, 403)
	run := map[string]any{"name": local, "scopeId": managed, "namespaceId": managed,
		"input": map[string]any{"sql": "SELECT value FROM local_explorer_fixture", "limit": 1}}
	require.Contains(t, string(call("connectors.test_sql", "TEAM_MANAGER", run, 200)), "731")
	status, response := callMCP("studio.sdk.connectors.test_sql", run)
	require.Equal(t, 200, status)
	require.NotContains(t, string(response), `"isError":true`)
	require.Contains(t, string(response), "731")
	call("connectors.test_sql", "READER", run, 403)
	trusted := withRole(httptest.NewRequest(http.MethodGet, "/", nil), "TEAM_MANAGER").Context()
	trusted = sdk.WithVerifiedCredential(sdk.WithPrincipal(trusted, sdk.Principal{Subject: "bob"}), sdk.VerifiedCredential{Bearer: token})
	var tables sdk.TableCatalog
	require.NoError(t, legacy.Invoke(trusted, sdk.OperationConnectorTables, browse, &tables))
	require.Len(t, tables.Items, 1)
	require.Equal(t, "local_explorer_fixture", tables.Items[0].Name)
	run["scopeId"], run["namespaceId"] = unmanaged, unmanaged
	run["name"] = outside
	call("connectors.test_sql", "TEAM_MANAGER", run, 403)
	for _, connector := range []string{global, local} {
		raw := call("components.create", "TEAM_MANAGER", map[string]any{
			"namespaceId": managed, "namespace": "connector.managed", "slug": connector, "title": connector, "defaultConnectorName": connector,
		}, 200)
		var report sdk.Component
		require.NoError(t, json.Unmarshal(raw, &report))
		require.Equal(t, "connector.managed", report.Namespace)
		require.Equal(t, "alice", report.OwnerID)
		require.Equal(t, connector, report.DefaultConnectorName)
		if connector == local {
			// Keep component execution permission independent of connector visibility.
			_, err := db.ExecContext(ctx, `INSERT INTO component_acl(report_id,subject_type,subject_id,can_view,can_run)
				VALUES(?,'user','bob',TRUE,TRUE)`, report.ID)
			require.NoError(t, err)
			dql := fmt.Sprintf("#package('%s')\n#setting($_ = $route('/visibility','GET'))\n#define($_ = $Rows<[]*Result>(output/view))\nSELECT result.*, type(result,'Result') FROM (SELECT 42 AS value) result", report.ComponentScope)
			call("versions.create", "TEAM_MANAGER", map[string]any{"namespaceId": managed, "reportId": report.ID, "input": map[string]any{"authoringMode": "dql", "authoredDql": dql}}, 200)
			result := call("preview.execute", "TEAM_MANAGER", map[string]any{"namespaceId": managed, "reportId": report.ID, "versionNo": 1}, 200)
			require.Contains(t, string(result), "42")
		}
	}
	call("connectors.update", "TEAM_MANAGER", map[string]any{
		"name": global, "input": map[string]any{"description": "denied", "etag": 1},
	}, 403)
	call("connectors.update", "TEAM_MANAGER", map[string]any{
		"name": outside, "scopeId": unmanaged, "input": map[string]any{"description": "denied", "etag": 1},
	}, 403)
}

func checkLocalDefaultPreview(t *testing.T, server http.Handler, request func(string, string) *http.Request, store *sql.DB, token string, mcpUpdate func(map[string]any) (int, []byte)) {
	call := func(t *testing.T, namespace, op string, input any, status int) []byte {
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
		call(t, "", "namespaces.create", map[string]any{"name": ns, "title": ns}, 200)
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
		call(t, scope, "connectors.create", args, 200)
		require.Contains(t, string(call(t, scope, "connectors.test", target, 200)), "passed")
		target["etag"] = 1
		call(t, scope, "connectors.activate", target, 200)
	}
	provision(east, "east-marker")
	checkChoices := func(ns string, count int) {
		t.Helper()
		var page sdk.ConnectorPage
		require.NoError(t, json.Unmarshal(call(t, ns, "connectors.list", map[string]any{"effectiveForNamespaceId": ns, "includeScoped": true, "query": "my_db"}, 200), &page))
		require.Len(t, page.Items, count)
		if count > 0 {
			require.Equal(t, "my_db", page.Items[0].Name)
		}
	}
	checkChoices(east, 1)
	checkChoices(west, 0)
	input := map[string]any{"slug": "local-default", "title": "Local default", "defaultConnectorName": "my_db"}
	call(t, west, "components.create", input, 404)
	var report sdk.Component
	require.NoError(t, json.Unmarshal(call(t, east, "components.create", input, 200), &report))
	require.Equal(t, "my_db", report.DefaultConnectorName)
	require.NotEmpty(t, report.ID)
	require.Contains(t, string(call(t, east, "components.get", map[string]any{"id": report.ID}, 200)), `"defaultConnectorName":"my_db"`)
	var matches sdk.ComponentPage
	require.NoError(t, json.Unmarshal(call(t, east, "components.list", map[string]any{"connectorName": "my_db"}, 200), &matches))
	require.Len(t, matches.Items, 1)
	require.Equal(t, report.ID, matches.Items[0].ID)
	require.Equal(t, "my_db", matches.Items[0].DefaultConnectorName)

	dql := fmt.Sprintf("#package('%s')\n#setting($_ = $route('/markers','GET'))\n#define($_ = $Rows<[]*Marker>(output/view))\nSELECT markers.*, type(markers,'Marker') FROM (SELECT id,name FROM markers) markers", report.ComponentScope)
	call(t, east, "versions.create", map[string]any{"reportId": report.ID, "input": map[string]any{"authoringMode": "dql", "authoredDql": dql}}, 200)
	preview := func() {
		t.Helper()
		rows := string(call(t, east, "preview.execute", map[string]any{"reportId": report.ID, "versionNo": 1}, 200))
		require.Contains(t, rows, "east-marker")
		require.NotContains(t, rows, "global-marker")
	}
	preview()
	auth, err := authorization.NewSDKAuthorizer(store)
	require.NoError(t, err)
	defer auth.Close(t.Context())
	client, err := sdk.NewClient(&transport.Transport{DB: store, Authorizer: auth})
	require.NoError(t, err)
	for _, protocol := range []string{"http", "mcp", "sdk"} {
		t.Run(protocol+" component edits", func(t *testing.T) {
			initial := map[string]any{"slug": "edit-default-" + protocol, "title": "Edit default", "defaultConnectorName": "activate_http"}
			var item sdk.Component
			require.NoError(t, json.Unmarshal(call(t, east, "components.create", initial, 200), &item))
			update := func(input sdk.UpdateComponentInput) {
				t.Helper()
				input.ETag = item.ETag
				args := map[string]any{"namespaceId": east, "id": item.ID, "input": input}
				var updated sdk.Component
				switch protocol {
				case "http":
					require.NoError(t, json.Unmarshal(call(t, east, "components.update", args, 200), &updated))
				case "mcp":
					status, body := mcpUpdate(args)
					require.Equal(t, 200, status)
					var response struct {
						Result struct {
							IsError           bool
							StructuredContent sdk.Component
						}
					}
					require.NoError(t, json.Unmarshal(body, &response))
					require.False(t, response.Result.IsError, string(body))
					updated = response.Result.StructuredContent
				case "sdk":
					ctx := sdk.WithNamespaceSelection(sdk.WithPrincipal(t.Context(), sdk.Principal{Subject: "alice"}), east)
					ctx = sdk.WithVerifiedCredential(ctx, sdk.VerifiedCredential{Bearer: token})
					result, err := client.Components().Update(ctx, item.ID, input)
					require.NoError(t, err, "update cause: %v", errors.Unwrap(err))
					updated = *result
				}
				require.Equal(t, item.ETag+1, updated.ETag)
				require.Equal(t, "my_db", updated.DefaultConnectorName)
				item = updated
			}
			local, title := "my_db", "Edited"
			update(sdk.UpdateComponentInput{DefaultConnectorName: &local})
			update(sdk.UpdateComponentInput{Title: &title})
			source := strings.Replace(dql, report.ComponentScope, item.ComponentScope, 1)
			call(t, east, "versions.create", map[string]any{"reportId": item.ID, "input": map[string]any{"authoringMode": "dql", "authoredDql": source}}, 200)
			require.NoError(t, json.Unmarshal(call(t, east, "components.get", map[string]any{"id": item.ID}, 200), &item))
			update(sdk.UpdateComponentInput{DefaultConnectorName: &local})
			require.Contains(t, string(call(t, east, "preview.execute", map[string]any{"reportId": item.ID, "versionNo": 1}, 200)), "east-marker")
		})
	}
	provision("", "global-marker")
	preview()
	// A disabled local binding shadows an active global for new components too.
	var local sdk.Connector
	require.NoError(t, json.Unmarshal(call(t, east, "connectors.get", map[string]any{"scopeId": east, "name": "my_db"}, 200), &local))
	call(t, east, "connectors.disable", map[string]any{"scopeId": east, "name": "my_db", "etag": local.ETag}, 200)
	checkChoices(east, 0)
	checkChoices(west, 1)
	input["slug"] = "disabled-default"
	call(t, east, "components.create", input, 400)
	var inherited sdk.Component
	require.NoError(t, json.Unmarshal(call(t, west, "components.create", input, 200), &inherited))
	require.Equal(t, "my_db", inherited.DefaultConnectorName)
}

func checkEffectiveDefaultMCP(t *testing.T, db *sql.DB, list func(map[string]any) (int, []byte)) {
	t.Helper()
	t.Setenv("STUDIO_NAMESPACE_ADMIN_ROLE", "")
	east := namespaceaccess.ID("alice", "east")
	west := namespaceaccess.ID("alice", "west")
	for _, binding := range []struct{ scope, name, owner, status string }{
		{"", "picker-inherited", "alice", "active"}, {"", "picker-private", "alice", "active"}, {"", "picker-disabled", "alice", "active"}, {"", "picker-override", "alice", "active"},
		{east, "picker-private", "other", "active"}, {east, "picker-disabled", "alice", "disabled"}, {east, "picker-local", "alice", "active"}, {east, "picker-override", "alice", "active"}, {west, "picker-west", "alice", "active"},
	} {
		key := binding.name
		if binding.scope != "" {
			var err error
			key, err = connectorkey.Local(binding.scope, binding.name)
			require.NoError(t, err)
		}
		_, err := db.ExecContext(t.Context(), "INSERT INTO connectors(name,driver,owner_id,status,created_at,updated_at) VALUES(?,'sqlite',?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", key, binding.owner, binding.status)
		require.NoError(t, err)
	}
	args := map[string]any{"effectiveForNamespaceId": east, "includeScoped": true, "limit": 1, "query": "picker-"}
	for i, expected := range []string{"picker-inherited", "picker-local", "picker-override", "picker-private", ""} {
		args["offset"] = i
		status, raw := list(args)
		require.Equal(t, 200, status)
		var wire struct {
			Result struct {
				IsError           bool
				StructuredContent *sdk.ConnectorPage
			}
		}
		require.NoError(t, json.Unmarshal(raw, &wire))
		require.False(t, wire.Result.IsError, string(raw))
		require.NotNil(t, wire.Result.StructuredContent, string(raw))
		rows := wire.Result.StructuredContent.Items
		if expected == "" {
			require.Empty(t, rows)
			break
		}
		require.Len(t, rows, 1)
		require.Equal(t, expected, rows[0].Name)
	}
	args["effectiveForNamespaceId"] = namespaceaccess.ID("other", "missing")
	_, raw := list(args)
	require.Contains(t, string(raw), "Selected namespace is unavailable")
}
