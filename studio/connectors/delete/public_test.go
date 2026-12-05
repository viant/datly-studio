package delete_test

import (
	"bytes"
	"context"

	"encoding/json"
	"github.com/viant/datly-studio/internal/writercomponent"
	configwriter "github.com/viant/datly-studio/studio/reports/store_config"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
	"github.com/viant/scy"
	"github.com/viant/scy/auth/jwt/verifier"
)

func TestPublicScopedRemoval(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	driver, dsn := "sqlite", ""
	if mysql := os.Getenv("STUDIO_SCOPED_REMOVAL_MYSQL"); mysql != "" {
		driver, dsn = "mysql", mysql
	}
	db := connectorfixture.ConnectorDB(ctx, t, "STUDIO_SCOPED_REMOVAL_MYSQL")
	if driver == "sqlite" {
		var seq int
		require.NoError(t, db.QueryRowContext(ctx, "PRAGMA database_list").Scan(&seq, new(string), &dsn))
	}
	auth, err := authorization.NewSDKAuthorizer(db)
	require.NoError(t, err)
	defer auth.Close(ctx)
	client, err := sdk.NewClient(&transport.Transport{DB: db, Authorizer: auth})
	require.NoError(t, err)
	tokens := datatest.NewJWTFixture(t)
	cfg, err := (config.Loader{}).Load(ctx, "../../../datly.yaml")
	require.NoError(t, err)
	cfg.BaseDir, err = filepath.Abs("../../..")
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
	east := namespaceaccess.ID("owner", "east")
	west := namespaceaccess.ID("foreign", "west")
	for _, ns := range [][3]string{{east, "owner", "east"}, {west, "foreign", "west"}} {
		exec("INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,?,?,?,'active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", ns[0], ns[1], ns[2], ns[2])
	}
	for _, api := range []string{"HTTP", "MCP", "SDK"} {
		t.Run(api, func(t *testing.T) {
			name := "analytics" + strings.ToLower(api)
			binding := func(scope string) string {
				if scope == "" {
					return name
				}
				key, err := connectorkey.Local(scope, name)
				require.NoError(t, err)
				return key
			}
			for _, b := range [][2]string{{"", "foreign"}, {east, "owner"}, {west, "foreign"}} {
				exec("INSERT INTO connectors(name,driver,owner_id,status,etag,created_at,updated_at) VALUES(?,'sqlite',?,'active',7,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", binding(b[0]), b[1])
			}
			for _, component := range [][4]string{{east, "owner", "east", "dependent"}, {east, "owner", "east", "encoded"}, {east, "owner", "east", "contender"}, {west, "foreign", "west", "shadow"}, {namespaceaccess.ID("foreign", "other"), "foreign", "other", "grant"}} {
				if component[2] == "other" && api == "HTTP" {
					exec("INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,'foreign','other','Other','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", component[0])
				}
				exec("INSERT INTO components(id,namespace_id,namespace,slug,title,owner_id,status,default_connector_name,component_scope,component_name,created_at,updated_at) VALUES(?,?,?,?,?,?,'draft',?,?,'reader',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", name+component[3], component[0], component[2], name+component[3], name, component[1], name, name+component[3])
			}
			exec("UPDATE components SET default_connector_name=?,etag=3 WHERE id=?", binding(east), name+"encoded")
			exec("UPDATE components SET default_connector_name=?,etag=3 WHERE id=?", binding(west), name+"shadow")
			checkDefault := func(id, want string, rev int) {
				t.Helper()
				var actual string
				var etag int
				require.NoError(t, db.QueryRowContext(ctx, "SELECT default_connector_name,etag FROM components WHERE id=?", name+id).Scan(&actual, &etag))
				require.Equal(t, want, actual)
				require.Equal(t, rev, etag)
			}
			invoke := func(subject, scope string, etag int64) (int, string) {
				args := map[string]any{"name": name, "etag": etag}
				if scope != "" {
					args["scopeId"] = scope
				}
				if api == "SDK" {
					actor := sdk.WithPrincipal(ctx, sdk.Principal{Subject: subject})
					var e error
					if scope == "" {
						e = client.Connectors().Delete(actor, name, etag)
					} else {
						e = client.Connectors().DeleteScoped(actor, scope, name, etag)
					}
					if e == nil {
						return 204, ""
					}
					if se, ok := e.(*sdk.Error); ok {
						switch se.Code {
						case sdk.ErrorForbidden:
							return 403, se.Message
						case sdk.ErrorConflict:
							return 409, se.Message
						}
					}
					return 500, e.Error()
				}
				url := "http://" + addrs[0] + "/v1/studio/sdk/connectors.delete"
				var wire any = args
				if api == "MCP" {
					url = "http://" + addrs[1] + "/mcp"
					wire = map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "studio.sdk.connectors.delete", "arguments": args}}
				}
				raw, _ := json.Marshal(wire)
				req, e := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(raw))
				if e != nil {
					return 500, e.Error()
				}
				req.Header.Set("Authorization", tokens.BearerWithClaims(t, jwtv5.MapClaims{"sub": subject, "iss": "fixture", "aud": "studio", "exp": time.Now().Add(time.Hour).Unix()}))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				resp, e := http.DefaultClient.Do(req)
				if e != nil {
					return 500, e.Error()
				}
				defer resp.Body.Close()
				body, _ := io.ReadAll(resp.Body)
				if api == "MCP" && resp.StatusCode == 200 {
					var out struct {
						Error  json.RawMessage
						Result *struct {
							IsError bool
							Meta    map[string]int `json:"_meta"`
						}
					}
					if e = json.Unmarshal(body, &out); e != nil || out.Result == nil || len(out.Error) > 0 {
						return 500, string(body)
					}
					if out.Result.IsError {
						return out.Result.Meta["io.viant/http-status"], string(body)
					}
					return 204, string(body)
				}
				return resp.StatusCode, string(body)
			}
			expect := func(subject, scope string, etag int64, want int) {
				t.Helper()
				code, body := invoke(subject, scope, etag)
				require.Equal(t, want, code, "%s", body)
			}
			state := func(scope, status string, etag int) {
				t.Helper()
				var s string
				var rev int
				require.NoError(t, db.QueryRowContext(ctx, "SELECT status,etag FROM connectors WHERE name=?", binding(scope)).Scan(&s, &rev))
				require.Equal(t, status, s)
				require.Equal(t, etag, rev)
			}
			expect("foreign", east, 6, 403)
			expect("foreign", east, 7, 403)
			expect("owner", west, 7, 403)
			exec("UPDATE connectors SET owner_id='foreign' WHERE name=?", binding(east))
			expect("foreign", east, 7, 403)
			expect("owner", east, 7, 403)
			state(east, "active", 7)
			exec("UPDATE connectors SET owner_id='owner' WHERE name=?", binding(east))
			expect("owner", east, 7, 409)
			checkDefault("encoded", binding(east), 3)
			state(east, "active", 7)
			exec("INSERT INTO component_acl(report_id,subject_type,subject_id,can_view) VALUES(?,'user','owner',true)", name+"grant")
			expect("owner", east, 6, 409)
			state(east, "active", 7)
			if driver == "mysql" {
				tx, e := db.BeginTx(ctx, nil)
				require.NoError(t, e)
				defer tx.Rollback()
				var rev int
				require.NoError(t, tx.QueryRowContext(ctx, "SELECT etag FROM connectors WHERE name=? FOR UPDATE", binding(east)).Scan(&rev))
				_, e = tx.ExecContext(ctx, "DELETE FROM component_acl WHERE report_id=? AND subject_id='owner'", name+"grant")
				require.NoError(t, e)
				type result struct {
					code int
					body string
				}
				done := make(chan result, 1)
				go func() { c, b := invoke("owner", east, 7); done <- result{c, b} }()
				select {
				case r := <-done:
					t.Fatalf("removal returned before grant revocation committed: %+v", r)
				case <-time.After(350 * time.Millisecond):
				}
				require.NoError(t, tx.Commit())
				r := <-done
				require.Equal(t, 409, r.code, "%s", r.body)
				state(east, "active", 7)
				exec("INSERT INTO component_acl(report_id,subject_type,subject_id,can_view) VALUES(?,'user','owner',true)", name+"grant")
			}
			assignLocal := func(etag int64) error {
				now := time.Now().UTC()
				id := name + "contender"
				row := &configwriter.StoredReport{Id: id, Namespace: "east", Slug: id, Title: name, OwnerId: "owner", Status: "draft", DefaultConnectorName: binding(east), ComponentScope: id, ComponentName: "reader", UpdatedAt: &now, Etag: &etag,
					Has: &configwriter.StoredReportHas{Id: true, Namespace: true, Slug: true, Title: true, Description: true, OwnerId: true, Status: true, DefaultConnectorName: true, ComponentScope: true, ComponentName: true, CurrentDraftVersion: true, Etag: true, UpdatedAt: true}}
				input := &configwriter.Input{}
				input.SetScopedDefault(binding(east))
				input.SetReports([]*configwriter.StoredReport{row})
				_, e := writercomponent.Invoke(ctx, db, reflect.TypeFor[configwriter.ReportComponent](), reflect.TypeFor[configwriter.Input](), reflect.TypeFor[configwriter.Output](), configwriter.ReportDatlyResourceNamespace, configwriter.ReportDatlyResources, input)
				return e
			}
			publicDefault := func() {
				t.Helper()
				actor := sdk.WithNamespaceSelection(sdk.WithPrincipal(ctx, sdk.Principal{Subject: "owner"}), east)
				got, e := client.Components().Get(actor, name+"encoded")
				require.NoError(t, e)
				require.Equal(t, name, got.DefaultConnectorName)
			}
			publicDefault()
			exec("UPDATE connectors SET status='disabled' WHERE name=?", name)
			expect("owner", east, 7, 409)
			checkDefault("encoded", binding(east), 3)
			checkDefault("dependent", name, 1)
			state(east, "active", 7)
			exec("UPDATE connectors SET status='active' WHERE name=?", name)
			if driver == "mysql" {
				// Hold the exact connector while both independent operations start.
				tx, e := db.BeginTx(ctx, nil)
				require.NoError(t, e)
				defer tx.Rollback()
				var locked int
				require.NoError(t, tx.QueryRowContext(ctx, "SELECT etag FROM connectors WHERE name=? FOR UPDATE", binding(east)).Scan(&locked))
				assigned := make(chan error, 1)
				removed := make(chan int, 1)
				go func() { assigned <- assignLocal(1) }()
				go func() { code, _ := invoke("owner", east, 7); removed <- code }()
				select {
				case <-assigned:
					t.Fatal("assignment bypassed held binding lock")
				case <-removed:
					t.Fatal("removal bypassed held binding lock")
				case <-time.After(200 * time.Millisecond):
				}
				require.NoError(t, tx.Commit())
				e = <-assigned
				code := <-removed
				if code != 204 {
					require.NoError(t, e, "both operations failed, deletion returned %d", code)
					checkDefault("contender", binding(east), 2)
					expect("owner", east, 7, 204)
				}
				if e == nil {
					checkDefault("contender", name, 3)
				} else {
					checkDefault("contender", name, 1)
				}
			} else {
				require.NoError(t, assignLocal(1))
				checkDefault("contender", binding(east), 2)
				expect("owner", east, 7, 204)
				checkDefault("contender", name, 3)
			}
			publicDefault()
			var currentRevision int64
			require.NoError(t, db.QueryRowContext(ctx, "SELECT etag FROM components WHERE id=?", name+"contender").Scan(&currentRevision))
			require.ErrorContains(t, assignLocal(currentRevision), "default connector unavailable")
			state(east, "deleted", 8)
			checkDefault("encoded", name, 4)
			actor := sdk.WithNamespaceSelection(sdk.WithPrincipal(ctx, sdk.Principal{Subject: "owner"}), east)
			staleTitle := "stale edit"
			_, updateErr := client.Components().Update(actor, name+"encoded", sdk.UpdateComponentInput{ETag: 3, Title: &staleTitle})
			var stale *sdk.Error
			require.ErrorAs(t, updateErr, &stale)
			require.Equal(t, sdk.ErrorConflict, stale.Code)
			checkDefault("encoded", name, 4)
			checkDefault("dependent", name, 1)
			checkDefault("shadow", binding(west), 3)
			state("", "active", 7)
			state(west, "active", 7)
			expect("foreign", "", 7, 409)
			state("", "active", 7)
		})
	}
}
