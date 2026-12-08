package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	jwtv5 "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/internal/datatest/connectorfixture"
	_ "github.com/viant/datly-studio/internal/dependencylink"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/sdk"
	transport "github.com/viant/datly-studio/sdk/transport/sql"
	"github.com/viant/datly-studio/studio/authorization"
	"github.com/viant/datly/bootstrap/connector"
	"github.com/viant/datly/standalone"
	"github.com/viant/datly/standalone/config"
	mcpschema "github.com/viant/mcp-protocol/schema"
	"github.com/viant/scy"
	"github.com/viant/scy/auth/jwt/verifier"
)

func TestEffectiveConnectorListMySQL(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	driver, dsn := "mysql", os.Getenv("STUDIO_LIST_FIXTURE_DSN")
	if dsn == "" {
		t.Skip("requires an empty disposable STUDIO_LIST_FIXTURE_DSN")
	}
	t.Setenv("STUDIO_NAMESPACE_ADMIN_ROLE", "")
	db := connectorfixture.ConnectorDB(ctx, t, "STUDIO_LIST_FIXTURE_DSN")
	auth, err := authorization.NewSDKAuthorizer(db)
	require.NoError(t, err)
	defer auth.Close(ctx)
	sqlAPI := &transport.Transport{DB: db, Authorizer: auth}
	tokens := datatest.NewJWTFixture(t)
	cfg, err := (config.Loader{}).Load(ctx, "../../datly.yaml")
	require.NoError(t, err)
	cfg.BaseDir, err = filepath.Abs("../..")
	require.NoError(t, err)
	cfg.Endpoint.Address = "127.0.0.1:0"
	cfg.MCP.Address = "127.0.0.1:0"
	cfg.Connectors = []connector.Config{{Name: "studio", Driver: driver, DSN: dsn}, {Name: "authz", AliasOf: "studio"}}
	cfg.JWTValidator = &verifier.Config{RSA: []*scy.Resource{{URL: "fixture", Data: tokens.PublicKeyPEM(t)}}}
	cfg.JWTClaims.Issuer = "fixture"
	cfg.JWTClaims.Audience = "studio"
	server, err := standalone.New(ctx, standalone.Options{Config: cfg, RequireLinked: true})
	require.NoError(t, err)
	serve, stop := context.WithCancel(ctx)
	defer func() { stop(); _ = server.Shutdown(context.WithoutCancel(ctx)) }()
	go server.Serve(serve, io.Discard)
	addrs, err := server.WaitReady(ctx)
	require.NoError(t, err)
	exec := func(q string, args ...any) {
		t.Helper()
		_, e := db.ExecContext(ctx, q, args...)
		require.NoError(t, e)
	}
	east := namespaceaccess.ID("viewer", "east")
	west := namespaceaccess.ID("viewer", "west")
	for name, id := range map[string]string{"east": east, "west": west} {
		exec("INSERT INTO namespaces(namespace_id,name,title,owner_id,status,created_at,updated_at) VALUES(?,?,?,'viewer','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", id, name, name)
	}
	for _, b := range []struct{ scope, name, owner, status string }{
		{"", "analytics", "viewer", "active"}, {"", "inherited", "viewer", "active"}, {"", "disabled", "viewer", "active"}, {"", "hidden", "viewer", "active"},
		{east, "analytics", "viewer", "active"}, {east, "disabled", "viewer", "disabled"}, {east, "hidden", "other", "active"}, {west, "westonly", "viewer", "active"},
	} {
		key := b.name
		if b.scope != "" {
			key, err = connectorkey.Local(b.scope, b.name)
			require.NoError(t, err)
		}
		exec("INSERT INTO connectors(name,driver,owner_id,status,created_at,updated_at) VALUES(?,'mysql',?,?,'2026-01-01','2026-01-01')", key, b.owner, b.status)
	}
	client, err := sdk.NewClient(sqlAPI)
	require.NoError(t, err)
	caller := sdk.WithPrincipal(ctx, sdk.Principal{Subject: "viewer"})
	bearer := tokens.BearerWithClaims(t, jwtv5.MapClaims{"sub": "viewer", "iss": "fixture", "aud": "studio", "exp": time.Now().Add(time.Hour).Unix()})
	mcpList := func(t *testing.T, input sdk.ListConnectorsInput) *sdk.ConnectorPage {
		t.Helper()
		const tool = "studio.sdk.connectors.list"
		body, err := json.Marshal(map[string]any{"id": 1, "jsonrpc": "2.0", "method": "tools/call", "params": map[string]any{"name": tool, "arguments": input, "_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": mcpschema.LatestProtocolVersion, "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}})
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addrs[1]+"/mcp", bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", bearer)
		req.Header.Set("Mcp-Protocol-Version", mcpschema.LatestProtocolVersion)
		req.Header.Set("Mcp-Method", "tools/call")
		req.Header.Set("Mcp-Name", tool)
		response, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer response.Body.Close()
		var envelope struct {
			Result struct {
				IsError           bool
				StructuredContent *sdk.ConnectorPage
				Content           json.RawMessage
			}
			Error json.RawMessage
		}
		require.Equal(t, 200, response.StatusCode)
		require.NoError(t, json.NewDecoder(response.Body).Decode(&envelope))
		require.Empty(t, envelope.Error)
		require.False(t, envelope.Result.IsError, string(envelope.Result.Content))
		require.NotNil(t, envelope.Result.StructuredContent)
		return envelope.Result.StructuredContent
	}
	type binding struct{ scope, name string }
	global := []binding{{"", "analytics"}, {"", "disabled"}, {"", "hidden"}, {"", "inherited"}}
	management := append(append([]binding{}, global...), binding{east, "analytics"}, binding{east, "disabled"}, binding{east, "hidden"}, binding{west, "westonly"})
	sort.Slice(management, func(i, j int) bool {
		if management[i].scope == management[j].scope {
			return management[i].name < management[j].name
		}
		return management[i].scope < management[j].scope
	})
	for _, op := range []string{"MCP", "SDK"} {
		for _, mode := range []struct {
			name  string
			input sdk.ListConnectorsInput
			want  []binding
		}{
			{"global", sdk.ListConnectorsInput{}, global},
			{"management", sdk.ListConnectorsInput{IncludeScoped: true}, management},
			{"effective", sdk.ListConnectorsInput{IncludeScoped: true, EffectiveForNamespaceID: &east}, []binding{{"", "inherited"}, {east, "analytics"}, {east, "hidden"}}},
		} {
			t.Run(op+"/"+mode.name, func(t *testing.T) {
				input := mode.input
				input.Limit = 1
				for i := 0; i <= len(mode.want); i++ {
					input.Offset = i
					var page *sdk.ConnectorPage
					if op == "MCP" {
						page = mcpList(t, input)
					} else {
						var err error
						page, err = client.Connectors().List(caller, input)
						require.NoError(t, err)
					}
					require.Equal(t, i, page.Offset)
					require.Equal(t, 1, page.Limit)
					if i == len(mode.want) {
						require.Empty(t, page.Items)
						continue
					}
					require.Len(t, page.Items, 1)
					require.Equal(t, mode.want[i], binding{page.Items[0].ScopeID, page.Items[0].Name})
				}
			})
		}
	}
}
