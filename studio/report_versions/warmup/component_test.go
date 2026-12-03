package warmup_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	jwtv5 "github.com/golang-jwt/jwt/v5"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/datatest"
	_ "github.com/viant/datly-studio/internal/dependencylink"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	studiocodecs "github.com/viant/datly-studio/runtime/codecs"
	"github.com/viant/datly-studio/runtime/preview"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/studio/host"
	"github.com/viant/datly-studio/studio/sourcevalidation"
	"github.com/viant/datly/bootstrap"
	"github.com/viant/datly/bootstrap/connector"
	"github.com/viant/datly/runtime/handler/custom"
	"github.com/viant/datly/runtime/registry"
	"github.com/viant/datly/spec"
	"github.com/viant/datly/standalone"
	"github.com/viant/datly/standalone/config"
	"github.com/viant/scy"
	"github.com/viant/scy/auth/jwt"
	"github.com/viant/scy/auth/jwt/verifier"
	xhandler "github.com/viant/xdatly/handler"
)

type privateRequestValue struct{}
type identityInput struct {
	JWT *jwt.Claims `parameter:"JWT,kind=header,in=Authorization,dataType=string,required,errorCode=401" codec:"JwtClaim"`
}
type identityHandler struct{ additionalSubject string }

func (h identityHandler) Exec(_ context.Context, _ xhandler.Session, input *identityInput, output *jwt.Claims) error {
	if input.JWT == nil || input.JWT.Subject != "alice" && input.JWT.Subject != sdk.SystemPrincipal().Subject && (h.additionalSubject == "" || input.JWT.Subject != h.additionalSubject) {
		return fmt.Errorf("identity rejected")
	}
	*output = *input.JWT
	return nil
}

func TestMCPWarmupRetainsAuthorizedContextAfterClientDisconnect(t *testing.T) {
	testWarmupFixture(t, false)
}

func testWarmupFixture(t *testing.T, administrator bool) {
	ctx := t.Context()
	directory := t.TempDir()
	dbPath := filepath.Join(directory, "studio.db")
	db := datatest.OpenSQLite(t, "warmup_mcp_worker", "studio")
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dbPath); err != nil {
		t.Fatal(err)
	}
	studioDSN := "file:" + dbPath + "?cache=shared"
	connections, err := connector.Open(ctx, []connector.Config{{Name: "studio", Driver: "sqlite", DSN: studioDSN}}, "studio")
	if err != nil {
		t.Fatal(err)
	}
	defer connections.Close()
	db = connections.SQL.DB
	sourcePath := filepath.Join(directory, "source.db")
	sourceDSN := "file:" + sourcePath + "?cache=shared"
	source, err := sql.Open("sqlite", sourceDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if _, err = source.ExecContext(ctx, "CREATE TABLE RECORDS(ID INTEGER PRIMARY KEY, OWNER INTEGER, NAME TEXT); INSERT INTO RECORDS VALUES(1,1,'One'),(2,2,'Two')"); err != nil {
		t.Fatal(err)
	}
	batchDSN := "file:" + filepath.Join(directory, "batch.db") + "?cache=shared"
	batch, err := sql.Open("sqlite", batchDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer batch.Close()
	if _, err = batch.ExecContext(ctx, "CREATE TABLE RECORDS(ID INTEGER PRIMARY KEY, OWNER INTEGER, NAME TEXT); INSERT INTO RECORDS VALUES(1,1,'BatchOne'),(2,1,'BatchTwo'),(3,2,'BatchThree')"); err != nil {
		t.Fatal(err)
	}
	namespace := namespaceaccess.ID("alice", "alpha")
	other := namespaceaccess.ID("alice", "beta")
	now := "2026-09-29 00:00:00"
	globalBatchDSN := batchDSN
	if administrator {
		globalBatchDSN = sourceDSN
	}
	if err = datatest.Hydrate(ctx, db,
		datatest.Table{Name: "connectors", Rows: []datatest.Row{{"name": "main", "driver": "sqlite", "dsn_template": sourceDSN, "owner_id": "alice", "status": "active", "options_json": "{}", "created_at": now, "updated_at": now}, {"name": "batch", "driver": "sqlite", "dsn_template": globalBatchDSN, "owner_id": "alice", "status": "active", "options_json": "{}", "created_at": now, "updated_at": now}}},
		datatest.Table{Name: "namespaces", Rows: []datatest.Row{{"namespace_id": namespace, "owner_id": "alice", "name": "alpha", "title": "Alpha", "status": "active", "created_at": now, "updated_at": now}, {"namespace_id": other, "owner_id": "alice", "name": "beta", "title": "Beta", "status": "active", "created_at": now, "updated_at": now}}},
	); err != nil {
		t.Fatal(err)
	}
	ids := []string{"accepted", "rejected", "missing", "named-root", "named-child", "named-multiple", "named-plural", "named-shared", "named-indexmeta", "named-rejected", "no-policy", "unresolved", "cache-unavailable"}
	if administrator {
		ids = append(ids, "admin-connectors")
	}
	readerCaches := map[string]*spec.CacheSettings{
		"shared-storage":   {Name: "not-the-key", Enabled: true, Provider: "aerospike://unreachable.invalid:3000/test", Location: "PRIVATE_HOST_STORAGE", TTL: "1m"},
		"combined-storage": {Enabled: true, Location: "PRIVATE_HOST_COMBINED", TTL: "1m", Warmup: &spec.CacheWarmupSettings{IndexColumn: "ID"}},
		"policy-only":      {Warmup: &spec.CacheWarmupSettings{IndexColumn: "ID"}},
		"disabled-storage": {Enabled: false, Location: "PRIVATE_HOST_DISABLED", TTL: "1m"}, "nil-storage": nil,
	}

	if administrator {
		childDSN := "file:" + filepath.Join(directory, "child.db") + "?cache=shared"
		childDB, e := sql.Open("sqlite", childDSN)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = childDB.ExecContext(ctx, "CREATE TABLE RECORDS(ID INTEGER PRIMARY KEY, OWNER INTEGER, NAME TEXT); INSERT INTO RECORDS VALUES(1,1,'ChildOne'),(2,1,'ChildTwo')"); e != nil {
			t.Fatal(e)
		}
		_ = childDB.Close()
		if _, e = db.ExecContext(ctx, "INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,etag,created_at,updated_at) VALUES('child-only','sqlite',?,'alice','active','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", sourceDSN); e != nil {
			t.Fatal(e)
		}
		// Both global bindings work, but only the scoped databases contain the markers.
		for name, destination := range map[string]string{"batch": batchDSN, "child-only": childDSN} {
			key, err := connectorkey.Local(namespace, name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, "INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,etag,created_at,updated_at) VALUES(?,'sqlite',?,'alice','active','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", key, destination); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, id := range ids {
		scope := "example.com/fixture/" + strings.ReplaceAll(id, "-", "_")
		warmupConnector := "batch"
		if id == "missing" {
			warmupConnector = "unavailable"
		}
		dql := fmt.Sprintf(`#package('%s')
#import('jwt','github.com/viant/scy/auth/jwt')
#setting($_ = $connector('main'))
#setting($_ = $route('/records/%s','GET'))
#setting($_ = $cache('records','1m').WithLocation('%s'))
#setting($_ = $cache_warmup('ID','Connector=%s','Limit=0'))
#define($_ = $Caller<string,*jwt.Claims>(header/Authorization).WithCodec('JwtClaim').Required())
#define($_ = $Identity<*jwt.Claims>(component/GET:/identity))
#define($_ = $Tenant<int>(param/Identity.UserID).WithPredicate(0,'expr','OWNER = ?'))
#define($_ = $Records<[]*Record>(output/view))
SELECT records.*, type(records,'Record') FROM (SELECT ID, NAME FROM RECORDS ${predicate.Builder().CombineAnd($predicate.FilterGroup(0,"AND")).Build("WHERE")}) records`, scope, id, filepath.Join(directory, id, "cache"), warmupConnector)

		if id != "accepted" && id != "rejected" && id != "missing" {
			dql = strings.Replace(dql, fmt.Sprintf("#setting($_ = $cache('records','1m').WithLocation('%s'))\n#setting($_ = $cache_warmup('ID','Connector=%s','Limit=0'))\n", filepath.Join(directory, id, "cache"), warmupConnector), "", 1)
			rootCache, childCache, rootPolicy, childPolicy := id+"-root-cache", id+"-child-cache", id+"-root-policy", id+"-child-policy"
			one, zero := 1, 0
			readerCaches[rootCache] = &spec.CacheSettings{Enabled: true, Location: filepath.Join(directory, id, "cache", "root"), TTL: "1m"}
			readerCaches[childCache] = &spec.CacheSettings{Enabled: true, Location: filepath.Join(directory, id, "cache", "child"), TTL: "1m"}
			readerCaches[rootPolicy] = &spec.CacheSettings{Warmup: &spec.CacheWarmupSettings{Name: rootPolicy, IndexColumn: "ID", Connector: "batch", MaxCases: &one, Limit: &zero}}
			readerCaches[childPolicy] = &spec.CacheSettings{Warmup: &spec.CacheWarmupSettings{Name: childPolicy, IndexColumn: "ID", Connector: "batch", MaxCases: &one, Limit: &zero}}
			projection := "SELECT records.*, type(records,'Record')"
			if id == "admin-connectors" || id == "named-root" || id == "named-rejected" || id == "named-multiple" || id == "named-plural" || id == "named-shared" || id == "named-indexmeta" || id == "unresolved" || id == "cache-unavailable" {
				if id == "unresolved" {
					rootPolicy = "undefined-policy"
				}
				projection += fmt.Sprintf(", use_cache(records,'%s'), cache_warmup(records,'%s')", rootCache, rootPolicy)
			}
			if id == "cache-unavailable" {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				address := listener.Addr().String()
				if err = listener.Close(); err != nil {
					t.Fatal(err)
				}
				readerCaches[rootCache].Provider = "aerospike://" + address + "/test"
				readerCaches[rootCache].Location = "fixture"
			}
			if id == "named-plural" {
				settings := readerCaches[rootPolicy]
				settings.Warmups = []*spec.CacheWarmupSettings{settings.Warmup, {Name: rootPolicy + "-second", IndexColumn: "NAME", Connector: "batch", MaxCases: &one, Limit: &zero}}
				settings.Warmup = nil
			}
			dql = strings.Replace(dql, "SELECT records.*, type(records,'Record')", projection, 1)
			if id == "named-indexmeta" {
				two := 2
				readerCaches[rootPolicy].Warmup.IndexMeta = true
				readerCaches[rootPolicy].Warmup.MaxCases = &two
				summary := fmt.Sprintf("#define($_ = $Summary<?>(output/summary) /* SELECT COUNT(*) AS ID, use_cache(parent,'%s') FROM ($View.NonWindowSQL) parent */)\n", childCache)
				dql = strings.Replace(dql, "#define($_ = $Records", summary+"#define($_ = $Records", 1)
			}
			if id == "admin-connectors" || id == "named-child" || id == "named-multiple" || id == "named-shared" {
				if id == "named-shared" {
					childPolicy = rootPolicy
				}
				dql = strings.Replace(dql, projection, projection+fmt.Sprintf(", child.*, type(child,'Child'), use_cache(child,'%s'), cache_warmup(child,'%s')", childCache, childPolicy), 1)
				if id == "admin-connectors" {
					readerCaches[childPolicy].Warmup.Connector = "child-only"
					dql = strings.Replace(dql, "child.*, type(child,'Child')", "child.*, type(child,'Child'), use_connector(child,'child-only')", 1)
				}
				dql += `
LEFT JOIN (SELECT ID, NAME FROM RECORDS ${predicate.Builder().CombineAnd($predicate.FilterGroup(0,"AND")).Build("WHERE")}) child ON child.ID=records.ID`
			}
		}
		if err = datatest.Hydrate(ctx, db,
			datatest.Table{Name: "components", Rows: []datatest.Row{{"id": id, "namespace_id": namespace, "namespace": "alpha", "slug": id, "title": id, "owner_id": "alice", "status": "draft", "default_connector_name": "main", "component_scope": scope, "component_name": "reader", "created_at": now, "updated_at": now}}},
			datatest.Table{Name: "component_versions", Rows: []datatest.Row{{"namespace_id": namespace, "report_id": id, "version_no": 1, "state": "draft", "authoring_mode": "dql", "authored_dql": dql, "generated_dql": dql, "component_spec_json": "{}", "type_manifest_json": "{}", "spec_format_version": "1", "spec_hash": id, "compile_status": "valid", "datly_version": "v1", "compiler_version": "v1", "source_revision": 1, "created_by": "alice", "created_at": now}}},
		); err != nil {
			t.Fatal(err)
		}
	}
	jwtFixture := datatest.NewJWTFixture(t)
	deniedFixture := datatest.NewJWTFixture(t)
	publicPath := filepath.Join(directory, "public.pem")
	if err = os.WriteFile(publicPath, jwtFixture.PublicKeyPEM(t), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUDIO_ACCESS_ISSUER", "warmup-test")
	t.Setenv("STUDIO_ACCESS_AUDIENCE", "studio")
	t.Setenv("STUDIO_ACCESS_PUBLIC_KEY_FILE", publicPath)
	t.Setenv("STUDIO_ACCESS_USER_INFO_URL", "")
	var adminAuthority *atomic.Bool
	if administrator {
		adminAuthority = installAdministratorAuthority(ctx, t)
	}
	reached, release := make(chan struct{}, 1), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var cleaned atomic.Int32
	var previewing atomic.Bool
	var metadataLoads atomic.Int32
	configuredTimeout := "10m"
	authoring, err := host.NewAuthoring(host.AuthoringConfig{Config: host.Config{WarmupOperationTimeout: &configuredTimeout}, ModulePath: "example.com/fixture", ReaderCaches: readerCaches, SourceValidator: func(ctx context.Context, input sourcevalidation.Input) error {
		metadataLoads.Add(1)
		credential, ok := sdk.VerifiedCredentialFromContext(ctx)
		if !ok || credential.Bearer == "" {
			return fmt.Errorf("source validation lost the verified credential")
		}
		return nil
	}, Dependencies: func(ctx context.Context, component *spec.Component) (*preview.DependencyRuntime, error) {
		selected, ok := sdk.NamespaceSelectionFromContext(ctx)
		if !ok || selected != namespace {
			return nil, fmt.Errorf("authorized namespace lost")
		}
		principal, ok := sdk.PrincipalFromContext(ctx)
		if !ok || (principal.Subject != "alice" && principal.Subject != sdk.SystemPrincipal().Subject && !(administrator && (principal.Subject == "operator" || principal.Subject == "ordinary"))) {
			return nil, fmt.Errorf("verified principal lost")
		}
		credential, ok := sdk.VerifiedCredentialFromContext(ctx)
		if !ok || credential.Bearer == "" {
			return nil, fmt.Errorf("verified credential lost")
		}
		if ctx.Value(privateRequestValue{}) != nil && !previewing.Load() {
			return nil, fmt.Errorf("unrelated request state retained")
		}
		deadline, hasDeadline := ctx.Deadline()
		if !hasDeadline {
			return nil, fmt.Errorf("server-owned timeout lost")
		}
		if !previewing.Load() {
			if time.Until(deadline) < 9*time.Minute {
				return nil, fmt.Errorf("configured warmup budget lost")
			}
			id := strings.ReplaceAll(component.Key.Scope[strings.LastIndex(component.Key.Scope, "/")+1:], "_", "-")
			var persisted time.Time
			if err := db.QueryRowContext(ctx, "SELECT deadline_at FROM component_warmup_runs WHERE report_id=? AND status='running' ORDER BY requested_at DESC LIMIT 1", id).Scan(&persisted); err != nil || !persisted.Equal(deadline) {
				return nil, fmt.Errorf("worker deadline differs from durable acceptance: %v", err)
			}
		}
		selectedFactory := jwtFixture.Factory
		if strings.HasSuffix(component.Key.Scope, "/accepted") {
			select {
			case reached <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		} else if strings.HasSuffix(component.Key.Scope, "/rejected") || strings.HasSuffix(component.Key.Scope, "/named_rejected") {
			selectedFactory = deniedFixture.Factory
		}
		artifact, e := bootstrap.BuildArtifact(bootstrap.ArtifactInput{Component: &spec.Component{Key: spec.Key{Kind: spec.KindComponent, Scope: "fixture/identity", Name: "Identity"}, Routes: []*spec.Route{{Method: "GET", Path: "/identity", Internal: true}}}, InputType: reflect.TypeFor[identityInput](), OutputType: reflect.TypeFor[jwt.Claims](), CodecFactory: selectedFactory})
		if e != nil {
			return nil, e
		}
		identity := identityHandler{}
		if administrator {
			identity.additionalSubject = "operator"
		}
		entry, e := artifact.Registration(registry.RegisteredComponent{Handler: custom.New[identityInput, jwt.Claims](identity)})
		if e != nil {
			return nil, e
		}
		return &preview.DependencyRuntime{Components: []*registry.RegisteredComponent{entry}, Shutdown: func(context.Context) error { cleaned.Add(1); return nil }}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := (config.Loader{}).Load(ctx, filepath.Join(root, "datly.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.BaseDir = root
	cfg.Endpoint.Address = "127.0.0.1:0"
	cfg.MCP.Address = "127.0.0.1:0"
	cfg.Connectors = []connector.Config{{Name: "studio", Driver: "sqlite", DSN: studioDSN}, {Name: "authz", AliasOf: "studio"}}
	cfg.JWTValidator = &verifier.Config{RSA: []*scy.Resource{{URL: "fixture-public-key", Data: jwtFixture.PublicKeyPEM(t)}}}
	cfg.JWTClaims.Issuer = "warmup-test"
	cfg.JWTClaims.Audience = "studio"
	server, err := standalone.New(ctx, standalone.Options{Config: cfg, RequireLinked: true, HTTPMiddleware: func(next http.Handler) http.Handler {
		next = authoring.Middleware(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := context.WithValue(r.Context(), privateRequestValue{}, true)
			c = studiocodecs.WithFactory(c, studiocodecs.New(jwtFixture.Factory))
			next.ServeHTTP(w, r.WithContext(c))
		})
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown(context.Background())
	serveCtx, stop := context.WithCancel(ctx)
	defer stop()
	served := make(chan error, 1)
	go func() { served <- server.Serve(serveCtx, io.Discard) }()
	readyCtx, cancelReady := context.WithTimeout(ctx, 10*time.Second)
	defer cancelReady()
	addresses, err := server.WaitReady(readyCtx)
	if err != nil {
		t.Fatal(err)
	}
	bearer := jwtFixture.BearerWithClaims(t, jwtv5.MapClaims{"sub": "alice", "user_id": 1, "iss": "warmup-test", "aud": "studio", "tenant": "tenant", "exp": time.Now().Add(time.Hour).Unix()})
	callRaw := func(callCtx context.Context, tool, token string, arguments map[string]any) (json.RawMessage, bool) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": arguments}})
		request, e := http.NewRequestWithContext(callCtx, http.MethodPost, "http://"+addresses[1]+"/mcp", bytes.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("Authorization", token)
		response, e := http.DefaultClient.Do(request)
		if e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(response.Body)
		response.Body.Close()
		if e != nil {
			t.Fatal(e)
		}
		var wire struct {
			Error  json.RawMessage `json:"error"`
			Result struct {
				IsError bool            `json:"isError"`
				Data    json.RawMessage `json:"structuredContent"`
			} `json:"result"`
		}
		if e = json.Unmarshal(data, &wire); e != nil {
			t.Fatalf("MCP response %d: %s", response.StatusCode, data)
		}
		return wire.Result.Data, response.StatusCode == 200 && len(wire.Error) == 0 && !wire.Result.IsError
	}
	call := func(callCtx context.Context, tool, token string, arguments map[string]any) (sdk.WarmupRun, bool) {
		raw, ok := callRaw(callCtx, tool, token, arguments)
		var run sdk.WarmupRun
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &run); err != nil {
				t.Fatalf("warmup response: %v: %s", err, raw)
			}
		}
		return run, ok
	}

	if administrator {
		testAdministratorConnectors(ctx, t, db, namespace, authoring, jwtFixture, callRaw, adminAuthority, &previewing, &cleaned, filepath.Join(directory, "admin-connectors", "cache"))
		return
	}
	args := func(id, selected string) map[string]any {
		return map[string]any{"namespaceId": selected, "reportId": id, "versionNo": 1}
	}
	for _, tc := range []struct{ name, token, selection string }{{"invalid JWT", "Bearer invalid.token.signature", namespace}, {"wrong namespace", bearer, other}} {
		t.Run(tc.name, func(t *testing.T) {
			if run, ok := call(ctx, "studio.sdk.versions.warmup", tc.token, args("accepted", tc.selection)); ok || run.RunID != "" {
				t.Fatalf("unauthorized warmup accepted: %+v", run)
			}
		})
	}
	var jobs int
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM component_warmup_runs").Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatal("rejection created a job")
	}
	// Delegated component grants also require visibility of the namespace.
	if _, err = db.ExecContext(ctx, "UPDATE namespaces SET visibility='public' WHERE namespace_id=?", namespace); err != nil {
		t.Fatal(err)
	}
	t.Run("host cache selection", func(t *testing.T) {
		runner := jwtFixture.BearerWithClaims(t, jwtv5.MapClaims{"sub": "cache-runner", "iss": "warmup-test", "aud": "studio", "tenant": "tenant", "exp": time.Now().Add(time.Hour).Unix()})
		testHostCacheSelection(ctx, t, db, namespace, bearer, runner, addresses[0], authoring, callRaw)
	})
	t.Run("contributor inspection", func(t *testing.T) {
		runner := jwtFixture.BearerWithClaims(t, jwtv5.MapClaims{"sub": "contributor-runner", "iss": "warmup-test", "aud": "studio", "tenant": "tenant", "exp": time.Now().Add(time.Hour).Unix()})
		testContributorInspection(ctx, t, db, namespace, bearer, runner, addresses[0], callRaw)
	})
	for _, subject := range []string{"publisher", "viewer"} {
		canPublish := subject == "publisher"
		if _, err = db.ExecContext(ctx, "INSERT INTO component_acl(namespace_id,report_id,subject_type,subject_id,can_view,can_publish) VALUES(?,?,'user',?,1,?)", namespace, "named-root", subject, canPublish); err != nil {
			t.Fatal(err)
		}
		token := jwtFixture.BearerWithClaims(t, jwtv5.MapClaims{"sub": subject, "iss": "warmup-test", "aud": "studio", "tenant": "tenant", "exp": time.Now().Add(time.Hour).Unix()})
		raw, ok := callRaw(ctx, "studio.sdk.versions.inspect", token, map[string]any{"namespaceId": namespace, "reportId": "named-root", "versionNo": 1, "discoverColumns": false})
		var inspected sdk.ReaderInspection
		if !ok || json.Unmarshal(raw, &inspected) != nil {
			t.Fatalf("delegated inspection: %s", raw)
		}
		if inspected.DQL != "" || inspected.Capabilities.CanUseDQL {
			t.Fatalf("DQL grant leaked: %s", raw)
		}
		if canPublish {
			if inspected.EffectiveWarmup == nil || inspected.EffectiveWarmup.Status != "resolved" {
				t.Fatalf("publisher without DQL cannot inspect warmup: %s", raw)
			}
		} else {
			if inspected.EffectiveWarmup != nil {
				t.Fatalf("viewer acquired warmup metadata: %s", raw)
			}
		}
	}
	t.Run("metadata selection", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			input, warmup bool
		}{{"graph", false, false}, {"preview", true, false}, {"warmup", false, true}, {"both", true, true}} {
			for _, surface := range []string{"mcp", "http"} {
				t.Run(tc.name+"/"+surface, func(t *testing.T) {
					before := metadataLoads.Load()
					request := map[string]any{"namespaceId": namespace, "reportId": "named-root", "versionNo": 1, "discoverColumns": false, "includePreviewInput": tc.input, "includeEffectiveWarmup": tc.warmup}
					var raw json.RawMessage
					ok := false
					if surface == "mcp" {
						raw, ok = callRaw(ctx, "studio.sdk.versions.inspect", bearer, request)
					} else {
						delete(request, "namespaceId")
						body, err := json.Marshal(request)
						if err != nil {
							t.Fatal(err)
						}
						req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addresses[0]+"/v1/studio/sdk/versions.inspect", bytes.NewReader(body))
						if err != nil {
							t.Fatal(err)
						}
						req.Header.Set("Content-Type", "application/json")
						req.Header.Set("Authorization", bearer)
						req.Header.Set("X-Studio-Namespace", namespace)
						response, err := http.DefaultClient.Do(req)
						if err != nil {
							t.Fatal(err)
						}
						raw, err = io.ReadAll(response.Body)
						response.Body.Close()
						if err != nil {
							t.Fatal(err)
						}
						ok = response.StatusCode == 200
					}
					var got sdk.ReaderInspection
					if !ok || json.Unmarshal(raw, &got) != nil {
						t.Fatalf("inspect: %s", raw)
					}
					if (got.PreviewInput != nil) != tc.input || (got.EffectiveWarmup != nil) != tc.warmup {
						t.Fatalf("selection: %s", raw)
					}
					for _, diagnostic := range got.Diagnostics {
						if diagnostic.Code == "preview_input_unavailable" || diagnostic.Code == "warmup_inspection_unavailable" {
							t.Fatalf("unrequested/unavailable diagnostic: %s", raw)
						}
					}
					// The warmup definition hook runs once for the shared request.
					wantLoads := int32(0)
					if tc.warmup {
						wantLoads = 1
					}
					if actual := metadataLoads.Load() - before; actual != wantLoads {
						t.Fatalf("definition loads=%d want=%d", actual, wantLoads)
					}
				})
			}
		}
	})
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			// Inspection resolves the same saved native policies without creating
			// a job, preparing cache entries, or invoking runtime dependencies.
			cleanedBefore := cleaned.Load()
			inspectedRaw, inspectedOK := callRaw(ctx, "studio.sdk.versions.inspect", bearer, map[string]any{"namespaceId": namespace, "reportId": id, "versionNo": 1, "discoverColumns": false})
			var inspected sdk.ReaderInspection
			if !inspectedOK || json.Unmarshal(inspectedRaw, &inspected) != nil || inspected.EffectiveWarmup == nil {
				t.Fatalf("native warmup inspection: %s", inspectedRaw)
			}
			metadata := inspected.EffectiveWarmup
			if inspected.PreviewInput == nil {
				t.Fatalf("warmup failure discarded preview metadata: %s", inspectedRaw)
			}
			if metadata.ReportID != id || metadata.VersionNo != 1 || metadata.SourceRevision != 1 {
				t.Fatalf("wrong metadata snapshot: %+v", metadata)
			}
			if id == "unresolved" || id == "cache-unavailable" {
				if metadata.Status != "unavailable" || metadata.Targets != nil {
					t.Fatalf("failed resolution became empty: %+v", metadata)
				}
			} else {
				if metadata.Status != "resolved" || metadata.Targets == nil {
					t.Fatalf("unavailable native metadata: %s", inspectedRaw)
				}
				expectedTargets := 1
				if id == "named-multiple" || id == "named-plural" || id == "named-shared" {
					expectedTargets = 2
				}
				if id == "no-policy" {
					expectedTargets = 0
				}
				if len(*metadata.Targets) != expectedTargets {
					t.Fatalf("native target count: %+v", metadata)
				}
				for i, target := range *metadata.Targets {
					origin, ref := "inline", ""
					if strings.HasPrefix(id, "named-") {
						origin = "host"
						ref = id + "-root-policy"
						if id == "named-child" || id == "named-multiple" && i == 1 {
							ref = id + "-child-policy"
						}
					}
					if target.Origin != origin || target.PolicyRef != ref {
						t.Fatalf("native policy origin lost: %+v", target)
					}
					for _, work := range target.Work {
						if work.Origin != origin || work.PolicyRef != ref {
							t.Fatalf("native work origin lost: %+v", work)
						}
					}
				}

			}
			if id == "named-root" || id == "no-policy" || id == "unresolved" {
				body, _ := json.Marshal(map[string]any{"reportId": id, "versionNo": 1, "discoverColumns": false})
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addresses[0]+"/v1/studio/sdk/versions.inspect", bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", bearer)
				req.Header.Set("X-Studio-Namespace", namespace)
				response, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(response.Body)
				response.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
				var inspectedHTTP sdk.ReaderInspection
				if response.StatusCode != 200 || json.Unmarshal(data, &inspectedHTTP) != nil || !reflect.DeepEqual(metadata, inspectedHTTP.EffectiveWarmup) {
					t.Fatalf("HTTP/MCP inspection differs: %d %s", response.StatusCode, data)
				}
			}
			if cleaned.Load() != cleanedBefore {
				t.Fatal("inspection invoked runtime dependencies")
			}
			inspectionFiles := 0
			inspectErr := filepath.WalkDir(filepath.Join(directory, id, "cache"), func(_ string, e fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !e.IsDir() {
					inspectionFiles++
				}
				return nil
			})
			if inspectErr != nil && !os.IsNotExist(inspectErr) {
				t.Fatal(inspectErr)
			}
			if inspectionFiles != 0 {
				t.Fatalf("inspection wrote cache: %d files", inspectionFiles)
			}
			clientCtx, disconnect := context.WithCancel(ctx)
			accepted, ok := call(clientCtx, "studio.sdk.versions.warmup", bearer, args(id, namespace))
			if !ok || accepted.Status != "accepted" {
				disconnect()
				t.Fatalf("warmup not accepted: %+v", accepted)
			}
			var savedDeadline time.Time
			if err := db.QueryRowContext(ctx, "SELECT deadline_at FROM component_warmup_runs WHERE run_id=?", accepted.RunID).Scan(&savedDeadline); err != nil || savedDeadline.Sub(accepted.RequestedAt) != 10*time.Minute {
				t.Fatalf("native deadline not persisted: %v", err)
			}
			if id == "accepted" {
				select {
				case <-reached:
				case <-time.After(10 * time.Second):
					t.Fatal("worker did not reach dependency resolver")
				}
			}
			disconnect()
			http.DefaultClient.CloseIdleConnections()
			if id == "accepted" {
				close(release)
			}
			var run sdk.WarmupRun
			deadline := time.Now().Add(15 * time.Second)
			for time.Now().Before(deadline) {
				var found bool
				run, found = call(ctx, "studio.sdk.versions.warmup_get", bearer, map[string]any{"namespaceId": namespace, "reportId": id, "runId": accepted.RunID})
				if !found {
					t.Fatal("durable result unavailable")
				}
				if run.Status != "accepted" && run.Status != "running" {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			expected := "completed"
			successful := id == "accepted" || id == "named-root" || id == "named-child" || id == "named-multiple" || id == "named-plural" || id == "named-shared" || id == "named-indexmeta"
			if !successful {
				expected = "failed"
			}
			if run.Status != expected {
				t.Fatalf("terminal run=%+v", run)
			}
			if (id == "rejected" || id == "named-rejected") && (len(run.Diagnostics) != 1 || !strings.Contains(run.Diagnostics[0].Message, "prepare dynamic cache warmup")) {
				t.Fatalf("rejection did not come from native JWT preparation: %+v", run.Diagnostics)
			}
			if id == "missing" && (len(run.Diagnostics) != 1 || !strings.Contains(run.Diagnostics[0].Message, `requires active Studio connector "unavailable"`)) {
				t.Fatalf("missing warmup connector did not fail explicitly: %+v", run.Diagnostics)
			}
			if id == "no-policy" && (len(run.Diagnostics) != 1 || run.Diagnostics[0].Code != "invalid_argument" || !strings.Contains(run.Diagnostics[0].Message, "no effective cache warmup policy")) {
				t.Fatalf("no-policy diagnostic: %+v", run)
			}
			if id == "unresolved" && (len(run.Diagnostics) != 1 || run.Diagnostics[0].Code != "internal" || run.Diagnostics[0].Message != "initialize dynamic reader") {
				t.Fatalf("native resolution failure: %+v", run)
			}
			if strings.HasPrefix(id, "named-") && successful {
				count := 1
				if id == "named-multiple" || id == "named-plural" || id == "named-shared" {
					count = 2
				}
				expectedEntries := 2 * count
				expectedBudget := 1
				if id == "named-indexmeta" {
					expectedEntries = 3
					expectedBudget = 2
					if len(run.Target.ScheduledTargets[0].Work) != 2 {
						t.Fatalf("IndexMeta population: %+v", run)
					}
				}
				if run.PlannedCases != count || run.CompletedCases != count || run.Entries != expectedEntries || len(run.Target.ScheduledTargets) != count {
					t.Fatalf("named execution counts/evidence: %+v", run)
				}
				if count == 1 && (run.MaxCases == nil || *run.MaxCases != expectedBudget || run.RowLimit == nil || *run.RowLimit != 0) {
					t.Fatalf("singular native limits: %+v", run)
				}
				if count > 1 && (run.MaxCases != nil || run.RowLimit != nil) {
					t.Fatalf("ambiguous singular limits: %+v", run)
				}
				for _, target := range run.Target.ScheduledTargets {
					if target.PolicyName == "" || target.CacheProvider != "afs" || target.ConnectorName != "batch" {
						t.Fatalf("named metadata: %+v", target)
					}
				}
				if id == "named-child" && run.Target.ScheduledTargets[0].View == "" {
					t.Fatalf("child warmup attributed to root: %+v", run.Target)
				}
			}
			if id == "accepted" && (run.Entries != 2 || run.CompletedCases != 1) {
				t.Fatalf("successful run=%+v", run)
			}
			if id == "accepted" && (run.MaxCases != nil || run.RowLimit == nil || *run.RowLimit != 0) {
				t.Fatalf("inline native limits changed: %+v", run)
			}
			if successful {
				if len(*metadata.Targets) != len(run.Target.ScheduledTargets) {
					t.Fatalf("inspection/execution target mismatch: %+v %+v", metadata, run.Target)
				}
				for i, target := range *metadata.Targets {
					actual := run.Target.ScheduledTargets[i]
					if target.Origin != actual.Origin || target.PolicyRef != actual.PolicyRef || target.View != actual.View || target.CacheName != actual.CacheName || target.CacheProvider != actual.CacheProvider || target.ConnectorName != actual.ConnectorName || target.IndexColumn != actual.IndexColumn || !reflect.DeepEqual(target.Work, actual.Work) {
						t.Fatalf("inspection/execution metadata mismatch: %+v %+v", target, actual)
					}
				}
			}
			if successful {
				if id == "accepted" && (run.Target.CacheProvider != "afs" || len(run.Target.ScheduledTargets) != 1 || len(run.Target.ScheduledTargets[0].Work) != 1 || run.Target.ScheduledTargets[0].Work[0].CacheProvider != "afs") {
					t.Fatalf("native evidence not persisted: %+v", run.Target)
				}
				body, _ := json.Marshal(map[string]any{"reportId": id, "runId": run.RunID})
				req, e := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addresses[0]+"/v1/studio/sdk/versions.warmup_get", bytes.NewReader(body))
				if e != nil {
					t.Fatal(e)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", bearer)
				req.Header.Set("X-Studio-Namespace", namespace)
				response, e := http.DefaultClient.Do(req)
				if e != nil {
					t.Fatal(e)
				}
				data, e := io.ReadAll(response.Body)
				response.Body.Close()
				if e != nil {
					t.Fatal(e)
				}
				var viaHTTP sdk.WarmupRun
				if response.StatusCode != 200 || json.Unmarshal(data, &viaHTTP) != nil || !reflect.DeepEqual(viaHTTP.Target, run.Target) {
					t.Fatalf("native HTTP evidence differs: status=%d body=%s", response.StatusCode, data)
				}
			}
			files := 0
			e := filepath.WalkDir(filepath.Join(directory, id, "cache"), func(_ string, entry fs.DirEntry, e error) error {
				if e != nil {
					return e
				}
				if !entry.IsDir() {
					files++
				}
				return nil
			})
			if e != nil && !os.IsNotExist(e) {
				t.Fatal(e)
			}
			if successful && files == 0 {
				t.Fatal("cache preparation produced no files")
			}
			if !successful && (files != 0 || run.Entries != 0 || run.CompletedCases != 0) {
				t.Fatalf("rejected warmup wrote cache: files=%d run=%+v", files, run)
			}
		})
	}
	t.Run("configured timeout records a durable failure", func(t *testing.T) {
		setting := "1s"
		reached := make(chan time.Time, 1)
		shortAuthoring, err := host.NewAuthoring(host.AuthoringConfig{Config: host.Config{WarmupOperationTimeout: &setting}, ModulePath: "example.com/fixture", ReaderCaches: readerCaches, Dependencies: func(ctx context.Context, component *spec.Component) (*preview.DependencyRuntime, error) {
			deadline, _ := ctx.Deadline()
			reached <- deadline
			<-ctx.Done()
			return nil, ctx.Err()
		}})
		if err != nil {
			t.Fatal(err)
		}
		defer shortAuthoring.Close()
		shortConfig := *cfg
		shortServer, err := standalone.New(ctx, standalone.Options{Config: &shortConfig, RequireLinked: true, HTTPMiddleware: func(next http.Handler) http.Handler {
			next = shortAuthoring.Middleware(next)
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r.WithContext(studiocodecs.WithFactory(r.Context(), studiocodecs.New(jwtFixture.Factory))))
			})
		}})
		if err != nil {
			t.Fatal(err)
		}
		defer shortServer.Shutdown(context.WithoutCancel(ctx))
		shortCtx, stopShort := context.WithCancel(ctx)
		defer stopShort()
		go shortServer.Serve(shortCtx, io.Discard)
		ready, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		shortAddresses, err := shortServer.WaitReady(ready)
		if err != nil {
			t.Fatal(err)
		}
		original := addresses
		addresses = shortAddresses
		defer func() { addresses = original }()
		requestCtx, disconnect := context.WithCancel(ctx)
		accepted, ok := call(requestCtx, "studio.sdk.versions.warmup", bearer, args("named-root", namespace))
		disconnect()
		if !ok || accepted.Status != "accepted" {
			t.Fatalf("short warmup not accepted: %+v", accepted)
		}
		var persisted time.Time
		if err = db.QueryRowContext(ctx, "SELECT deadline_at FROM component_warmup_runs WHERE run_id=?", accepted.RunID).Scan(&persisted); err != nil || persisted.Sub(accepted.RequestedAt) != time.Second {
			t.Fatalf("short acceptance deadline: %v", err)
		}
		select {
		case actual := <-reached:
			if !actual.Equal(persisted) {
				t.Fatal("worker restarted timeout budget")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("short worker did not reach native dependency initialization")
		}
		var run sdk.WarmupRun
		until := time.Now().Add(4 * time.Second)
		for time.Now().Before(until) {
			run, ok = call(ctx, "studio.sdk.versions.warmup_get", bearer, map[string]any{"namespaceId": namespace, "reportId": "named-root", "runId": accepted.RunID})
			if ok && run.CompletedAt != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !ok || run.Status != "failed" || run.CompletedAt == nil || len(run.Diagnostics) != 1 || run.Diagnostics[0].Code != "warmup_timeout" {
			t.Fatalf("timeout result: %+v", run)
		}
		var active sql.NullString
		if err = db.QueryRowContext(ctx, "SELECT active_key FROM component_warmup_runs WHERE run_id=?", accepted.RunID).Scan(&active); err != nil || active.Valid {
			t.Fatal("timed out job retained its active key")
		}
	})
	t.Run("schedule timestamp validation", func(t *testing.T) {
		testWarmupScheduleTimestamps(ctx, t, db, namespace, bearer, addresses[0], addresses[1])
	})
	t.Run("recurring warmup management and service authorization", func(t *testing.T) {
		testWarmupSchedules(ctx, t, db, namespace, bearer, addresses[0], authoring, jwtFixture, callRaw)
	})
	// Two indexed entries prove warmup used batch: main has only one authorized
	// row. Ordinary preview must still use main without requiring batch.
	if _, err = db.ExecContext(ctx, "UPDATE connectors SET status='disabled' WHERE name='batch'"); err != nil {
		t.Fatal(err)
	}
	previewing.Store(true)
	raw, ok := callRaw(ctx, "studio.sdk.preview.execute", bearer, map[string]any{"namespaceId": namespace, "reportId": "accepted", "versionNo": 1, "input": map[string]any{"limit": 10}})
	if !ok || !bytes.Contains(raw, []byte(`"Name":"One"`)) || bytes.Contains(raw, []byte("Batch")) {
		t.Fatalf("ordinary preview required a warmup-only source or changed its native identity scope: %s", raw)
	}

	if cleaned.Load() != int32(len(ids)+2) {
		t.Fatalf("dependency cleanup count=%d", cleaned.Load())
	}
}
