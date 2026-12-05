package host

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/runtime/codecs"
	"github.com/viant/datly-studio/runtime/preview"
	"github.com/viant/datly-studio/sdk"
	sqltransport "github.com/viant/datly-studio/sdk/transport/sql"
	"github.com/viant/datly-studio/studio/authorization"
	authoring "github.com/viant/datly-studio/studio/host"
	"github.com/viant/datly/spec"
)

func TestLocalDefaultWarmupRouting(t *testing.T) {
	ctx := t.Context()
	s := newPublishedLocalDefaults(t)
	insertMarkerConnector(t, s.studio, "my_db", "global-marker")
	tokens := datatest.NewJWTFixture(t)
	factory := codecs.New(tokens.Factory)
	credential := func(subject string) sdk.VerifiedCredential {
		claims := jwt.MapClaims{"sub": subject, "user_id": 1, "exp": time.Now().Add(time.Hour).Unix()}
		return sdk.VerifiedCredential{Claims: claims, Bearer: tokens.BearerWithClaims(t, claims)}
	}
	owner := sdk.WithVerifiedCredential(sdk.WithPrincipal(codecs.WithFactory(ctx, factory), sdk.Principal{Subject: "owner"}), credential("owner"))
	auth, err := authorization.NewSDKAuthorizer(s.studio)
	require.NoError(t, err)
	defer auth.Close(ctx)
	for _, tc := range []struct{ mode, report, actor string }{{"manual", "east", "owner"}, {"scheduled", "west", sdk.SystemPrincipal().Subject}} {
		t.Run(tc.mode, func(t *testing.T) {
			ns := namespaceaccess.ID("owner", tc.report)
			caller := sdk.WithNamespaceSelection(owner, ns)
			var dql string
			require.NoError(t, s.studio.QueryRowContext(ctx, "SELECT authored_dql FROM component_versions WHERE report_id=? AND version_no=1", tc.report).Scan(&dql))
			dql = strings.Replace(dql, "type("+tc.report+",'Record')", "type("+tc.report+",'Record'), use_cache("+tc.report+",'storage'), cache_warmup("+tc.report+",'policy')", 1)
			_, err := s.studio.ExecContext(ctx, "UPDATE component_versions SET authored_dql=?,generated_dql=?,source_revision=source_revision+1 WHERE report_id=? AND version_no=1", dql, dql, tc.report)
			require.NoError(t, err)
			dir := t.TempDir()
			config := authoring.AuthoringConfig{ModulePath: "example.com/runtime", ReaderCaches: map[string]*spec.CacheSettings{"storage": {Enabled: true, Location: dir, TTL: "10m"}, "policy": {Warmup: &spec.CacheWarmupSettings{IndexColumn: "id"}}}}
			engine := preview.Dynamic{StudioDB: s.studio, ModulePath: config.ModulePath, ReaderCaches: config.ReaderCaches}
			client, err := sdk.NewClient(&sqltransport.Transport{DB: s.studio, Authorizer: auth, Warmup: engine})
			require.NoError(t, err)
			var runID string
			if tc.mode == "manual" {
				run, err := client.Versions().Warmup(caller, tc.report, 1)
				require.NoError(t, err)
				runID = run.RunID
			} else {
				_, err = s.studio.ExecContext(ctx, "UPDATE namespaces SET visibility='public' WHERE namespace_id=?", ns)
				require.NoError(t, err)
				_, err = s.studio.ExecContext(ctx, "INSERT INTO component_acl(namespace_id,report_id,subject_type,subject_id,can_view,can_publish) VALUES(?,?,'user',?,1,1)", ns, tc.report, tc.actor)
				require.NoError(t, err)
				_, err = client.Versions().SaveWarmupSchedule(caller, tc.report, 1, sdk.SaveWarmupScheduleInput{Enabled: true, FirstRunAt: time.Now().UTC().Add(-time.Minute), IntervalSeconds: 3600})
				require.NoError(t, err)
				service := credential(tc.actor)
				service.Claims = jwt.RegisteredClaims{Subject: tc.actor, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}
				worker, stop := context.WithCancel(ctx)
				done := make(chan error, 1)
				go func() {
					done <- authoring.RunWarmupScheduler(worker, s.studio, config, func(context.Context) (sdk.VerifiedCredential, error) { return service, nil }, factory, nil)
				}()
				defer func() { stop(); require.NoError(t, <-done) }()
				require.Eventually(t, func() bool {
					schedule, err := client.Versions().GetWarmupSchedule(caller, tc.report, 1)
					if err != nil || schedule.Schedule == nil || schedule.Schedule.LastRunID == nil {
						return false
					}
					runID = *schedule.Schedule.LastRunID
					return runID != ""
				}, 10*time.Second, 100*time.Millisecond)
			}
			var result *sdk.WarmupRun
			require.Eventually(t, func() bool {
				run, err := client.Versions().WarmupRun(caller, tc.report, runID)
				if err != nil {
					return false
				}
				result = run
				return run.Status == "completed" || run.Status == "failed" || run.Status == "partial"
			}, 10*time.Second, 100*time.Millisecond)
			require.Equal(t, "completed", result.Status, "%+v", result.Diagnostics)
			require.Equal(t, tc.actor, result.RequestedBy)
			require.Positive(t, result.CompletedCases)
			require.Positive(t, result.Entries)
			found := false
			require.NoError(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				data, err := os.ReadFile(path)
				require.NotContains(t, string(data), "global-marker")
				found = found || strings.Contains(string(data), tc.report+"-marker")
				return err
			}))
			require.True(t, found, "expected cached rows from %s", tc.report)
		})
	}
}
