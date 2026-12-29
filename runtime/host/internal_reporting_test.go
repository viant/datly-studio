package host

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"github.com/viant/datly-studio/internal/settingstore"
	"github.com/viant/datly-studio/runtime/namespacemcp"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/mcp-protocol/schema"
)

func TestInternalReportingFiveReleasesMCP(t *testing.T) {
	runWindowReleaseFixture(t, true, &releaseMatrix{direct: true, reporting: true, bounded: true})
}

func prepareReportFixture(ctx context.Context, t *testing.T, s *Service) {
	t.Helper()
	var dql string
	require.NoError(t, s.studio.QueryRowContext(ctx, "SELECT authored_dql FROM component_versions WHERE report_id='records' AND version_no=1").Scan(&dql))
	dql = strings.Replace(dql, "#setting($_ = $mcp('records.read','Read records'))", "#setting($_ = $internal(true))\n#setting($_ = $const('StudioReportID','items'))", 1)
	require.Contains(t, dql, "StudioReportID")
	_, err := s.studio.ExecContext(ctx, "UPDATE component_versions SET authored_dql=?,generated_dql=? WHERE report_id='records' AND version_no=1", dql, dql)
	require.NoError(t, err)
	_, err = s.studio.ExecContext(ctx, `INSERT INTO namespace_settings(owner_id,namespace,setting_key,value_json,updated_at,updated_by) VALUES('owner','demo','reporting','{"enabled":true,"toolPrefix":"demo_","tools":{"run":"demo_run_report"}}',CURRENT_TIMESTAMP,'owner')`)
	require.NoError(t, err)
}

func verifyReportTools(ctx context.Context, t *testing.T, address, token string, want int) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": schema.MethodToolsList, "params": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": schema.LatestProtocolVersion, "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}})
	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+address+"/mcp", bytes.NewReader(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set(schema.HeaderProtocolVersion, schema.LatestProtocolVersion)
	req.Header.Set(schema.HeaderMethod, schema.MethodToolsList)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Equal(t, 200, res.StatusCode)
	var inventory struct {
		Tools []schema.Tool `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(decodeHostRPC(t, string(data))["result"], &inventory), string(data))
	var names []string
	for _, tool := range inventory.Tools {
		names = append(names, tool.Name)
	}
	require.Subset(t, names, []string{"demo_list_reports", "demo_describe_report", "demo_run_report"})
	require.NotContains(t, names, "items")
	require.NotContains(t, names, "records.read")
	require.NotContains(t, names, "demo_demo_run_report")
	h := &scopedHost{mcpAddr: address}
	_, list := h.callTool(t, token, "demo_list_reports", nil)
	_, describe := h.callTool(t, token, "demo_describe_report", map[string]any{"reportId": "items"})
	_, run := h.callTool(t, token, "demo_run_report", map[string]any{"reportId": "items"})
	require.NotContains(t, run, "second-project")
	if want == 0 {
		require.NotContains(t, list, "items")
		require.NotContains(t, describe, "inputSchema")
		require.NotContains(t, run, "ready")
		return
	}
	require.Contains(t, list, "items")
	require.Contains(t, describe, "inputSchema")
	marker := "ready"
	if want != 1 {
		marker += "-v" + strconv.Itoa(want)
	}
	require.Contains(t, run, `"`+marker+`"`)
	for _, name := range []string{"items", "records.read", "demo_demo_run_report"} {
		_, out := h.callTool(t, token, name, nil)
		require.NotContains(t, out, "ready")
	}
	_, out := h.callTool(t, token, "demo_run_report", map[string]any{"reportId": "items", "namespace": "another"})
	require.NotContains(t, out, "ready")
}

func verifyNamespaceReporting(ctx context.Context, t *testing.T, db *sql.DB, manager *namespacemcp.Manager, a, b namespacemcp.Endpoint, call func(namespacemcp.Endpoint, string, map[string]any) string, checkSkill func(namespacemcp.Endpoint) string) {
	list := func(e namespacemcp.Endpoint) string { return call(e, "tools/list", map[string]any{}) }
	invoke := func(e namespacemcp.Endpoint, name string, args map[string]any) string {
		return call(e, "tools/call", map[string]any{"name": name, "arguments": args})
	}
	require.NotContains(t, list(a), "list_reports")
	require.Contains(t, list(a), "alpha.read")
	set := func(version int64, config string) {
		require.NoError(t, settingstore.Write(ctx, db, "owner", "alpha", version, "owner", map[string]json.RawMessage{"reporting": json.RawMessage(config)}))
		require.NoError(t, manager.Reload(ctx, a.NamespaceID, 0))
	}
	uri := checkSkill(a)
	set(1, `{"enabled":true,"toolPrefix":"alpha.","tools":{"run":"alpha.fetch_report"}}`)
	require.Equal(t, uri, checkSkill(a))
	require.Contains(t, call(b, "skills/get", map[string]any{"uri": uri}), "error")
	first := list(a)
	for _, expected := range []string{"alpha.read", "alpha.list_reports", "alpha.describe_report", "alpha.fetch_report"} {
		require.Contains(t, first, expected)
	}
	require.NotContains(t, first, "alpha.alpha.")
	require.NotContains(t, first, "summary")
	require.NotContains(t, list(b), "list_reports")
	reports := invoke(a, "alpha.list_reports", map[string]any{})
	require.Contains(t, reports, "summary")
	require.NotContains(t, reports, "lookup")
	require.NotContains(t, reports, "alpha.read")
	for _, item := range []string{"lookup", "alpha.read", "beta.read"} {
		result := invoke(a, "alpha.fetch_report", map[string]any{"reportId": item})
		require.Contains(t, result, "error")
	}
	args := map[string]any{"reportId": "summary"}
	for range 2 {
		require.Contains(t, invoke(a, "alpha.fetch_report", args), `"id":17`)
	}
	require.Contains(t, invoke(b, "alpha.fetch_report", args), "error")
	set(2, `{"enabled":false,"toolPrefix":"alpha."}`)
	require.Equal(t, uri, checkSkill(a))
	require.Contains(t, list(a), "alpha.read")
	require.NotContains(t, list(a), "alpha.fetch_report")
	require.NotContains(t, invoke(a, "alpha.fetch_report", args), `"id":17`)
}
