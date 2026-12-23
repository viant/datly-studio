package host

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	release "github.com/viant/datly-studio/sdk/artifactrelease"
	"github.com/viant/datly-studio/sdk/artifactrelease/nativeruntime"
	releasevalue "github.com/viant/datly-studio/sdk/artifactrelease/value"
	"github.com/viant/forge/backend/artifactcohort"
	"github.com/viant/sqlx/testutil/sqlfault"
)

type restartFixture struct {
	Root  string
	Heads []authz.Document
}

// The test identity provider and policy service are synthetic. Supply only
// policy heads to the child. Channels, component definitions, permissions and
// history must survive in SQLite without an inherited in-memory publisher.
func (m *releaseMatrix) verifyFreshProcess(t *testing.T, root string) {
	t.Helper()
	fixture := restartFixture{Root: root}
	m.heads.Range(func(_, doc any) bool { fixture.Heads = append(fixture.Heads, doc.(authz.Document)); return true })
	payload, err := json.Marshal(fixture)
	require.NoError(t, err)
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, exe, "-test.run=^TestRestoreDirectComponentInChild$", "-test.v")
	child.Env = append(os.Environ(), "STUDIO_TEST_RELEASE_CHILD=1")
	child.Stdin = bytes.NewReader(payload)
	output, err := child.CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "cold release recovery")
	for _, line := range strings.Split(string(output), "\n") {
		if strings.Contains(line, "path sample") || strings.Contains(line, "cold release recovery") {
			t.Log(line)
		}
	}
}

func TestRestoreDirectComponentInChild(t *testing.T) {
	if os.Getenv("STUDIO_TEST_RELEASE_CHILD") != "1" {
		t.Skip("invoked by TestDirectComponentReleaseScopedRows")
	}
	var fixture restartFixture
	require.NoError(t, json.NewDecoder(os.Stdin).Decode(&fixture))
	require.Len(t, fixture.Heads, 5)
	ctx := t.Context()
	start := time.Now()
	m := &releaseMatrix{}
	for _, doc := range fixture.Heads {
		m.heads.Store(doc.Resource, doc)
	}
	f := newStockOAuthFixture(t)
	dsn := "file:" + filepath.Join(fixture.Root, "studio.db") + "?mode=rw"
	meter := registerFixtureDriver(t)
	db, err := sql.Open(countedSQLite, dsn)
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	scope := releasevalue.Scope{Tenant: "team", Account: "21", Workspace: "workspace", Namespace: "demo"}
	store, err := datatest.NativeReleaseStore(t, db, scope, "verified-publisher")
	require.NoError(t, err)
	reader, err := nativeruntime.New(ctx, db)
	require.NoError(t, err)
	id := namespaceaccess.ID("owner", "demo")
	catalog := NewPublishedArtifactCatalog(artifactcohort.NewPublisher())
	_, err = catalog.Publisher.ReplaceCatalog(ctx, nil, nil, 0)
	require.NoError(t, err)
	cfg := release.ControllerConfig{Scope: scope, Store: store, Publisher: catalog.Publisher,
		VerifyScope: func(ctx context.Context) (releasevalue.Scope, error) {
			actor, e := f.provider.ResolvePrincipal(ctx)
			if e != nil {
				return releasevalue.Scope{}, e
			}
			if actor.AccountID != "21" || actor.Facts.Tenant != "team" {
				return releasevalue.Scope{}, authz.ErrDenied
			}
			return scope, nil
		},
		Authorize: func(_ context.Context, action string) error {
			if action == "use" {
				return nil
			}
			return authz.ErrDenied
		},
		AdmitAudience: release.AudienceEvaluator(catalog.Publisher, f.provider, nil),
		Notify:        func(ctx context.Context) { catalog.NotifyListChanged(ctx) },
	}
	m.configureHeads(&cfg)
	configureDirectSource(&cfg, release.ComponentSource{Invoker: reader, NamespaceID: id, Namespace: "demo"})
	controller, err := release.NewController(cfg)
	require.NoError(t, err)
	require.NoError(t, controller.Recover(ctx))
	config := Config{HTTP: Listener{Address: "127.0.0.1:0"}, MCP: Listener{Address: "127.0.0.1:0"}, Authentication: Authentication{DefaultMode: "public"}, Studio: Studio{Driver: countedSQLite, DSN: dsn}, Admin: Admin{Token: "test-token"}, RootDir: fixture.Root, Access: &ResourceAccessConfig{Tenant: "team", Provider: f.provider},
		ComponentReleases: func(_ context.Context, namespace string) (*ComponentReleases, error) {
			if namespace != id {
				return nil, authz.ErrDenied
			}
			return &ComponentReleases{Namespace: "demo", Catalog: catalog, SelectRoot: controller.SelectRoot}, nil
		}}
	configureReleaseRuntime(&config, id)
	host, err := New(ctx, config)
	require.NoError(t, err)
	defer host.Close(context.Background())
	require.NoError(t, host.Start(ctx))
	_, address := host.Addresses()
	t.Logf("cold release recovery %s metadata queries=%d", time.Since(start), meter.metadata.Load())
	viewer := f.token(t, f.private, "viewer", []string{"studio_viewer", "reader"}, time.Now().Add(time.Minute), authz.Entity{Type: "project", ID: "1"})
	released := meter.sample(t, address, viewer, "five releases")
	for _, tc := range []struct {
		subject, role string
		want          int
	}{{"viewer", "reader", 1}, {"a", "variant-a", 2}, {"b", "variant-b", 3}, {"test", "draft", 4}, {"owner", "reader", 5}, {"excluded", "none", 0}} {
		token := f.token(t, f.private, tc.subject, []string{"studio_viewer", tc.role}, time.Now().Add(time.Minute), authz.Entity{Type: "project", ID: "1"})
		verifyDirectTool(ctx, t, address, token, tc.want)
	}

	// Same database, scope, component revision, signature, host configuration
	// and request. The original direct tool is the control for added I/O.
	config.ComponentReleases = nil
	baseline, err := New(ctx, config)
	require.NoError(t, err)
	defer baseline.Close(context.Background())
	require.NoError(t, baseline.Start(ctx))
	_, baseAddress := baseline.Addresses()
	ordinary := meter.sample(t, baseAddress, viewer, "baseline")
	require.Equal(t, ordinary, released, "release selection introduced additional database reads")
}

const countedSQLite = "release-test-sqlite"

// Registration and counters only run in the isolated test fixture. SQLX
// supplies the existing driver instrumentation and delegates dialect discovery.
type releaseTestDriver struct {
	driver.Driver
	metadata, data atomic.Int64
}

var fixtureDriverOnce sync.Once
var fixtureDriver releaseTestDriver

func registerFixtureDriver(t *testing.T) *releaseTestDriver {
	fixtureDriverOnce.Do(func() {
		db, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		defer db.Close()
		fixtureDriver.Driver = db.Driver()
		sql.Register(countedSQLite, &fixtureDriver)
	})
	return &fixtureDriver
}

func (d *releaseTestDriver) OpenConnector(dsn string) (driver.Connector, error) {
	counter := &d.metadata
	if strings.Contains(dsn, "source.db") {
		counter = &d.data
	}
	return &sqlfault.Connector{Base: d.Driver, DSN: dsn, Before: func(_ context.Context, call sqlfault.Call) error {
		if call.Phase == "query" && !strings.Contains(call.SQL, "sqlite_version()") {
			counter.Add(1)
		}
		return nil
	}}, nil
}

func (d *releaseTestDriver) sample(t *testing.T, address, token, label string) [2]int64 {
	var elapsed []time.Duration
	var first time.Duration
	var warm [2]int64
	for i := 0; i <= 12; i++ {
		a, b := d.metadata.Load(), d.data.Load()
		start := time.Now()
		verifyDirectTool(t.Context(), t, address, token, 1)
		duration := time.Since(start)
		queryCounts := [2]int64{d.metadata.Load() - a, d.data.Load() - b}
		if i == 0 {
			first = duration
			continue
		}
		if i == 1 {
			warm = queryCounts
		}
		require.Equal(t, warm, queryCounts)
		elapsed = append(elapsed, duration)
	}
	slices.Sort(elapsed)
	t.Logf("path sample %s first=%s warm median=%s warm metadata=%d data=%d", label, first, elapsed[len(elapsed)/2], warm[0], warm[1])
	require.EqualValues(t, 1, warm[1])
	return warm
}
