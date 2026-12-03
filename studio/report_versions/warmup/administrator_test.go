package warmup_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	jwtv5 "github.com/golang-jwt/jwt/v5"
	"github.com/viant/authz"
	"github.com/viant/authz/oauth"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/runtime/accessprovider"
	studiocodecs "github.com/viant/datly-studio/runtime/codecs"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/studio/host"
)

// The host provider registration is deliberately process-owned and immutable.
// Isolate this real host configuration rather than resetting that authority.
func TestAdministratorConnectorExecution(t *testing.T) {
	if os.Getenv("STUDIO_TEST_ADMIN_CONNECTORS") != "1" {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestAdministratorConnectorExecution$", "-test.v")
		cmd.Env = append(os.Environ(), "STUDIO_TEST_ADMIN_CONNECTORS=1")
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("administrator host regression: %v\n%s", err, data)
		}
		return
	}
	testWarmupFixture(t, true)
}

func installAdministratorAuthority(ctx context.Context, t *testing.T) *atomic.Bool {
	t.Helper()
	t.Setenv("STUDIO_NAMESPACE_ADMIN_ROLE", "DATA_ADMIN")
	enabled := &atomic.Bool{}
	enabled.Store(true)
	verifier, err := accessprovider.NewClaimsVerifier(accessprovider.EnvironmentConfig())
	if err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, err := verifier.Verify(oauth.WithBearer(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
		if err != nil {
			http.Error(w, "invalid fixture credential", 401)
			return
		}
		subject, _ := claims.GetSubject()
		roles := []string{"MEMBER"}
		if enabled.Load() && (subject == "operator" || subject == sdk.SystemPrincipal().Subject) {
			roles = append(roles, "DATA_ADMIN")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"subject": subject, "account": "fixture", "roles": roles})
	}))
	t.Cleanup(endpoint.Close)
	if err = accessprovider.RegisterEnvironmentFactory(func(callCtx context.Context, cfg accessprovider.Config) (authz.Provider, error) {
		providers, err := accessprovider.HTTPProviders(callCtx, cfg, oauth.HTTPIdentityConfig{UserInfoURL: endpoint.URL, TenantForAllAccounts: "tenant", Mapping: oauth.HTTPIdentityMapping{Subject: "subject", AccountID: "account", Roles: "roles"}}, nil)
		if err != nil {
			return nil, err
		}
		return providers.Identity, nil
	}); err != nil {
		t.Fatal(err)
	}
	return enabled
}

func testAdministratorConnectors(ctx context.Context, t *testing.T, db *sql.DB, namespace string, authoring *host.Authoring, jwt *datatest.JWTFixture, call func(context.Context, string, string, map[string]any) (json.RawMessage, bool), authority *atomic.Bool, previewing *atomic.Bool, cleaned *atomic.Int32, cacheDirectory string) {
	t.Helper()
	token := func(subject string) string {
		return jwt.BearerWithClaims(t, jwtv5.MapClaims{"sub": subject, "user_id": 1, "iss": "warmup-test", "aud": "studio", "tenant": "tenant", "exp": time.Now().Add(time.Hour).Unix()})
	}
	owner, operator, ordinary, service := token("alice"), token("operator"), token("ordinary"), token(sdk.SystemPrincipal().Subject)
	args := func() map[string]any {
		return map[string]any{"namespaceId": namespace, "reportId": "admin-connectors", "versionNo": 1}
	}
	for _, subject := range []string{"operator", "ordinary", sdk.SystemPrincipal().Subject} {
		if _, err := db.ExecContext(ctx, "INSERT INTO component_acl(namespace_id,report_id,subject_type,subject_id,can_view,can_run,can_publish) VALUES(?,'admin-connectors','user',?,1,1,1)", namespace, subject); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE namespaces SET allowed_roles_json='{"view":["MEMBER"],"manage":[]}' WHERE namespace_id=?`, namespace); err != nil {
		t.Fatal(err)
	}
	// All three connectors stay foreign-owned. The ordinary caller's component
	// sharing permits its default connector but not child-only or batch storage.
	var foreign int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM connectors WHERE name IN ('main','child-only','batch') AND owner_id='alice' AND status='active'").Scan(&foreign); err != nil || foreign != 3 {
		t.Fatalf("foreign connector setup: %d %v", foreign, err)
	}
	t.Run("administrator catalog is redacted and read only", func(t *testing.T) {
		raw, ok := call(ctx, "studio.sdk.connectors.get", operator, map[string]any{"name": "child-only"})
		var dto map[string]json.RawMessage
		if !ok || json.Unmarshal(raw, &dto) != nil || dto["name"] == nil || dto["dsnTemplate"] != nil || dto["secretRef"] != nil {
			t.Fatalf("public connector projection: %s", raw)
		}
		raw, ok = call(ctx, "studio.sdk.connectors.list", operator, map[string]any{"status": "active", "limit": 100})
		if !ok || !bytes.Contains(raw, []byte("child-only")) || !bytes.Contains(raw, []byte("batch")) {
			t.Fatalf("administrator catalog: %s", raw)
		}
		raw, ok = call(ctx, "studio.sdk.connectors.update", operator, map[string]any{"name": "child-only", "input": map[string]any{"etag": 1, "description": "must not change"}})
		if ok {
			t.Fatalf("read grant elevated editing: %s", raw)
		}
		var etag int
		var description string
		if err := db.QueryRowContext(ctx, "SELECT etag,COALESCE(description,'') FROM connectors WHERE name='child-only'").Scan(&etag, &description); err != nil || etag != 1 || description != "" {
			t.Fatalf("mutation changed connector: %d %q %v", etag, description, err)
		}
	})
	t.Run("ordinary administrator previews foreign primary and child", func(t *testing.T) {
		previewing.Store(true)
		defer previewing.Store(false)
		request := args()
		request["input"] = map[string]any{"limit": 10}
		raw, ok := call(ctx, "studio.sdk.preview.execute", operator, request)
		if !ok || !bytes.Contains(raw, []byte("ChildOne")) || !bytes.Contains(raw, []byte(`"Name":"One"`)) {
			t.Fatalf("foreign preview: %s", raw)
		}
		scopedOperator := jwt.BearerWithClaims(t, jwtv5.MapClaims{"sub": "operator", "user_id": 2, "iss": "warmup-test", "aud": "studio", "tenant": "tenant", "exp": time.Now().Add(time.Hour).Unix()})
		raw, ok = call(ctx, "studio.sdk.preview.execute", scopedOperator, request)
		if !ok || !bytes.Contains(raw, []byte(`"Name":"Two"`)) || bytes.Contains(raw, []byte("ChildOne")) || bytes.Contains(raw, []byte(`"Name":"One"`)) {
			t.Fatalf("administrator bypassed native row authorization: %s", raw)
		}

	})
	awaitRun := func(t *testing.T, runID string, want string) sdk.WarmupRun {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			request := args()
			delete(request, "versionNo")
			request["runId"] = runID
			raw, ok := call(ctx, "studio.sdk.versions.warmup_get", owner, request)
			var run sdk.WarmupRun
			if ok && json.Unmarshal(raw, &run) == nil && run.CompletedAt != nil {
				if run.Status != want {
					t.Fatalf("warmup outcome: %s", raw)
				}
				return run
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("warmup did not persist a terminal result")
		return sdk.WarmupRun{}
	}
	warmup := func(t *testing.T, bearer string, request map[string]any, want string) sdk.WarmupRun {
		t.Helper()
		raw, ok := call(ctx, "studio.sdk.versions.warmup", bearer, request)
		var run sdk.WarmupRun
		if !ok || json.Unmarshal(raw, &run) != nil || run.RunID == "" {
			t.Fatalf("warmup was not admitted: %s", raw)
		}
		return awaitRun(t, run.RunID, want)
	}
	snapshot := func() map[string]string {
		files := map[string]string{}
		err := filepath.WalkDir(cacheDirectory, func(path string, entry fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			files[path] = fmt.Sprintf("%x:%d", sha256.Sum256(data), info.ModTime().UnixNano())
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	assertDenied := func(t *testing.T, run sdk.WarmupRun, before map[string]string, closed int32) {
		t.Helper()
		data, _ := json.Marshal(run.Diagnostics)
		if run.Entries != 0 || run.CompletedCases != 0 || !bytes.Contains(data, []byte("connector")) || (!bytes.Contains(data, []byte("child-only")) && !bytes.Contains(data, []byte("batch"))) {
			t.Fatalf("not a connector-loading rejection: %+v", run)
		}
		if !reflect.DeepEqual(before, snapshot()) || cleaned.Load() != closed {
			t.Fatal("rejected execution reached native initialization or changed cache storage")
		}
	}
	t.Run("ordinary caller cannot elevate with role arguments", func(t *testing.T) {
		before, closed := snapshot(), cleaned.Load()
		run := warmup(t, ordinary, args(), "failed")
		assertDenied(t, run, before, closed)
		forged := args()
		forged["roles"] = []string{"DATA_ADMIN"}
		forged["isAdministrator"] = true
		raw, ok := call(ctx, "studio.sdk.versions.warmup", ordinary, forged)
		if ok {
			var accepted sdk.WarmupRun
			if json.Unmarshal(raw, &accepted) != nil || accepted.RunID == "" {
				t.Fatalf("invalid warmup response: %s", raw)
			}
			assertDenied(t, awaitRun(t, accepted.RunID, "failed"), before, closed)
		}
		if raw, ok = call(ctx, "studio.sdk.connectors.get", ordinary, map[string]any{"name": "child-only", "roles": []string{"DATA_ADMIN"}, "isAdministrator": true}); ok {
			t.Fatalf("forged role elevated catalog: %s", raw)
		}
	})
	first := time.Now().UTC().Add(-time.Minute)
	save := func(revision int64, at time.Time) sdk.WarmupScheduleResult {
		request := args()
		request["input"] = sdk.SaveWarmupScheduleInput{ExpectedRevision: revision, IntervalSeconds: 3600, FirstRunAt: at, Enabled: true}
		raw, ok := call(ctx, "studio.sdk.versions.warmup_schedule_save", owner, request)
		var result sdk.WarmupScheduleResult
		if !ok || json.Unmarshal(raw, &result) != nil || result.Schedule == nil {
			t.Fatalf("schedule save: %s", raw)
		}
		return result
	}
	scheduled := save(0, first)
	config := host.AuthoringConfig{Config: host.Config{}, ModulePath: authoring.ModulePath(), ReaderCaches: authoring.ReaderCaches(), SourceValidator: authoring.SourceValidator(), Dependencies: authoring.Dependencies()}
	timeout := "10m"
	config.Config.WarmupOperationTimeout = &timeout
	credentials := func(context.Context) (sdk.VerifiedCredential, error) {
		return sdk.VerifiedCredential{Bearer: service, Claims: jwtv5.RegisteredClaims{Subject: sdk.SystemPrincipal().Subject, Issuer: "warmup-test", Audience: jwtv5.ClaimStrings{"studio"}, ExpiresAt: jwtv5.NewNumericDate(time.Now().Add(time.Hour))}}, nil
	}
	beforePreparation := snapshot()
	schedulerCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- host.RunWarmupScheduler(schedulerCtx, db, config, credentials, studiocodecs.New(jwt.Factory), nil)
	}()
	joined := false
	defer func() {
		stop()
		if !joined {
			<-done
		}
	}()
	scheduledRun := func(previous, want string) sdk.WarmupRun {
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			var id sql.NullString
			if err := db.QueryRowContext(ctx, "SELECT last_run_id FROM component_warmup_schedules WHERE schedule_id=?", scheduled.Schedule.ScheduleID).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if id.Valid && id.String != previous {
				return awaitRun(t, id.String, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("scheduler did not consume occurrence")
		return sdk.WarmupRun{}
	}
	run := scheduledRun("", "completed")
	prepared := snapshot()
	if run.Entries == 0 || run.CompletedCases == 0 || len(prepared) == 0 || reflect.DeepEqual(beforePreparation, prepared) {
		t.Fatalf("scheduled warmup did not prepare cache: %+v", run)
	}
	var localBatch, localChild bool
	for path, fingerprint := range prepared {
		if beforePreparation[path] == fingerprint {
			continue
		}
		payload, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		localBatch = localBatch || bytes.Contains(payload, []byte("BatchTwo"))
		localChild = localChild || bytes.Contains(payload, []byte("ChildTwo"))
	}
	if !localBatch || !localChild {
		t.Fatalf("scheduled warmup cache missing scoped data: batch=%t child=%t", localBatch, localChild)
	}
	// With zero native user-info caching, new admissions see changed provider
	// authority even though the signed service token and running host are unchanged.
	before, closed := snapshot(), cleaned.Load()
	authority.Store(false)
	save(2, first.Add(-time.Minute))
	rejected := scheduledRun(run.RunID, "failed")
	assertDenied(t, rejected, before, closed)
	stop()
	schedulerErr := <-done
	joined = true
	if schedulerErr != nil {
		t.Fatal(schedulerErr)
	}
	authority.Store(true)
	t.Run("administrator cannot execute inactive or deleted connectors", func(t *testing.T) {
		childKey, err := connectorkey.Local(namespace, "child-only")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE connectors SET status='disabled' WHERE name IN ('child-only',?)", childKey); err != nil {
			t.Fatal(err)
		}
		raw, ok := call(ctx, "studio.sdk.connectors.get", operator, map[string]any{"name": "child-only"})
		if !ok || !bytes.Contains(raw, []byte("disabled")) {
			t.Fatalf("catalog status visibility changed: %s", raw)
		}
		before, closed := snapshot(), cleaned.Load()
		assertDenied(t, warmup(t, operator, args(), "failed"), before, closed)
		if _, err := db.ExecContext(ctx, "UPDATE connectors SET status='active',deleted_at=CURRENT_TIMESTAMP WHERE name IN ('child-only',?)", childKey); err != nil {
			t.Fatal(err)
		}
		if raw, ok = call(ctx, "studio.sdk.connectors.get", operator, map[string]any{"name": "child-only"}); ok {
			t.Fatalf("deleted connector visible: %s", raw)
		}
		assertDenied(t, warmup(t, operator, args(), "failed"), before, closed)
	})
}
