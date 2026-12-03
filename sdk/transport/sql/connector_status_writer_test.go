package sqltransport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/datatest/connectorfixture"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/schema"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/sdk/connectivity"
	stored "github.com/viant/datly-studio/studio/connectors/store_status"
	_ "modernc.org/sqlite"
)

func TestConnectorStatusWriterUsesMatchedEtagAndCurrentProbe(t *testing.T) {
	ctx := sdk.WithPrincipal(context.Background(), sdk.Principal{Subject: "owner"})
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := schema.ApplySQLite(ctx, db, "studio"); err != nil {
		t.Fatal(err)
	}
	transport := &Transport{DB: db, Authorizer: allowAuthorizer{}}
	client, err := sdk.NewClient(transport)
	if err != nil {
		t.Fatal(err)
	}
	created, err := client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: "source", Driver: "sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	now, expected := time.Now().UTC(), created.ETag
	err = transport.writeConnectorStatus(ctx, "activate", "", &stored.StoredConnector{Name: created.Name, Etag: &expected, UpdatedAt: &now,
		Has: &stored.StoredConnectorHas{Name: true, Etag: true, UpdatedAt: true}})
	if !errors.Is(err, stored.ErrProbeRequired) {
		t.Fatalf("transcribed hook allowed activation without probe: %v", err)
	}
	disabled, err := client.Connectors().Disable(ctx, created.Name, created.ETag)
	if err != nil || disabled.Status != "disabled" || disabled.ETag != created.ETag+1 {
		t.Fatalf("disabled=%+v err=%v", disabled, err)
	}
	_, err = client.Connectors().Disable(ctx, created.Name, created.ETag)
	var sdkErr *sdk.Error
	if !errors.As(err, &sdkErr) || sdkErr.Code != sdk.ErrorConflict {
		t.Fatalf("stale status error=%v, want conflict", err)
	}
	_, err = client.Connectors().Activate(ctx, created.Name, disabled.ETag)
	if !errors.As(err, &sdkErr) || sdkErr.Code != sdk.ErrorInvalidArgument {
		t.Fatalf("activation without probe error=%v, want invalid argument", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE connectors SET last_test_status='passed' WHERE name='source'`); err != nil {
		t.Fatal(err)
	}
	active, err := client.Connectors().Activate(ctx, created.Name, disabled.ETag)
	if err != nil || active.Status != "active" || active.ETag != disabled.ETag+1 {
		t.Fatalf("active=%+v err=%v", active, err)
	}
	if err := client.Connectors().Delete(ctx, active.Name, active.ETag); err != nil {
		t.Fatal(err)
	}
	_, err = client.Connectors().Disable(ctx, active.Name, active.ETag)
	if !errors.As(err, &sdkErr) || sdkErr.Code != sdk.ErrorConflict {
		t.Fatalf("deleted connector status error=%v, want conflict", err)
	}
}

func TestLookupListEditsPreserveActiveConnectorAndProbe(t *testing.T) {
	ctx := sdk.WithPrincipal(context.Background(), sdk.Principal{Subject: "owner"})
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = schema.ApplySQLite(ctx, db, "studio"); err != nil {
		t.Fatal(err)
	}
	transport := &Transport{DB: db, Authorizer: allowAuthorizer{}, Probe: sdk.ConnectorProbeFunc(func(context.Context, *sdk.Connector) (*sdk.ConnectorTestResult, error) {
		return &sdk.ConnectorTestResult{Status: "passed"}, nil
	})}
	client, err := sdk.NewClient(transport)
	if err != nil {
		t.Fatal(err)
	}
	created, err := client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: "lookup", Driver: "sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.Connectors().Test(ctx, created.Name); err != nil {
		t.Fatal(err)
	}
	active, err := client.Connectors().Activate(ctx, created.Name, created.ETag)
	if err != nil {
		t.Fatal(err)
	}
	options := json.RawMessage(`{"discovery":{"catalogs":["other-project"],"schemas":[{"catalog":"other-project","name":"analytics"}]}}`)
	updated, err := client.Connectors().Update(ctx, created.Name, sdk.UpdateConnectorInput{ETag: active.ETag, Options: &options})
	if err != nil || updated.Status != "active" || updated.LastTestStatus != "passed" {
		t.Fatalf("lookup edit reset connectivity: %+v %v", updated, err)
	}
	options = json.RawMessage(`{"sqliteAttachments":{"aux":"other.db"}}`)
	updated, err = client.Connectors().Update(ctx, created.Name, sdk.UpdateConnectorInput{ETag: updated.ETag, Options: &options})
	if err != nil || updated.Status != "draft" || updated.LastTestStatus != "" {
		t.Fatalf("connection edit did not reset probe: %+v %v", updated, err)
	}
}

func TestConnectorProbeRejectsStaleConfiguration(t *testing.T) {
	ctx := sdk.WithPrincipal(context.Background(), sdk.Principal{Subject: "owner"})
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := schema.ApplySQLite(ctx, db, "studio"); err != nil {
		t.Fatal(err)
	}
	transport := &Transport{DB: db, Authorizer: allowAuthorizer{}}
	client, err := sdk.NewClient(transport)
	if err != nil {
		t.Fatal(err)
	}
	created, err := client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: "source", Driver: "sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	transport.Probe = sdk.ConnectorProbeFunc(func(ctx context.Context, current *sdk.Connector) (*sdk.ConnectorTestResult, error) {
		dsn := "file:changed.db"
		if _, err := client.Connectors().Update(ctx, current.Name, sdk.UpdateConnectorInput{DSNTemplate: &dsn, ETag: current.ETag}); err != nil {
			return nil, err
		}
		return &sdk.ConnectorTestResult{Status: "passed"}, nil
	})
	_, err = client.Connectors().Test(ctx, created.Name)
	var sdkErr *sdk.Error
	if !errors.As(err, &sdkErr) || sdkErr.Code != sdk.ErrorConflict {
		t.Fatalf("probe of superseded configuration error=%v, want conflict", err)
	}
	current, err := client.Connectors().Get(ctx, created.Name)
	if err != nil || current.ETag != created.ETag+1 || current.LastTestStatus != "" || current.Status != "draft" {
		t.Fatalf("stale probe changed connector=%+v err=%v", current, err)
	}
	transport.Probe = sdk.ConnectorProbeFunc(func(context.Context, *sdk.Connector) (*sdk.ConnectorTestResult, error) {
		return &sdk.ConnectorTestResult{Status: "passed"}, nil
	})
	if result, err := client.Connectors().Test(ctx, created.Name); err != nil || result.Status != "passed" {
		t.Fatalf("current probe=%+v err=%v", result, err)
	}
	current, err = client.Connectors().Get(ctx, created.Name)
	if err != nil || current.LastTestStatus != "passed" || current.ETag != created.ETag+1 {
		t.Fatalf("current probe persistence=%+v err=%v", current, err)
	}
	if active, err := client.Connectors().Activate(ctx, created.Name, current.ETag); err != nil || active.Status != "active" {
		t.Fatalf("activation after current probe=%+v err=%v", active, err)
	}
	transport.Probe = sdk.ConnectorProbeFunc(func(context.Context, *sdk.Connector) (*sdk.ConnectorTestResult, error) {
		return nil, errors.New("secret-dsn-password")
	})
	failed, err := client.Connectors().Test(ctx, created.Name)
	if err != nil || failed.Status != "failed" || failed.ErrorCode != "connectivity_failed" || strings.Contains(failed.Message, "secret-dsn") {
		t.Fatalf("redacted failed probe=%+v err=%v", failed, err)
	}
}

func TestScopedProbeAndActivationUseExactBinding(t *testing.T) {
	ctx := sdk.WithPrincipal(t.Context(), sdk.Principal{Subject: "owner"})
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "studio.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, schema.ApplySQLite(ctx, db, "studio"))
	_, err = db.ExecContext(ctx, "INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,'owner','east','East','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", namespaceaccess.ID("owner", "east"))
	require.NoError(t, err)
	east := namespaceaccess.ID("owner", "east")
	probes := 0
	transport := &Transport{DB: db, Authorizer: allowAuthorizer{}, Probe: sdk.ConnectorProbeFunc(func(_ context.Context, c *sdk.Connector) (*sdk.ConnectorTestResult, error) {
		probes++
		require.Equal(t, east, c.ScopeID)
		require.Equal(t, "east.db", c.DSNTemplate)
		return &sdk.ConnectorTestResult{Status: "passed"}, nil
	})}
	client, err := sdk.NewClient(transport)
	require.NoError(t, err)
	api := client.Connectors()
	_, err = api.Create(ctx, sdk.CreateConnectorInput{Name: "analytics", Driver: "sqlite", DSNTemplate: "global.db"})
	require.NoError(t, err)
	local, err := api.Create(ctx, sdk.CreateConnectorInput{Name: "analytics", ScopeID: &east, Driver: "sqlite", DSNTemplate: "east.db"})
	require.NoError(t, err)
	other := sdk.WithPrincipal(ctx, sdk.Principal{Subject: "other"})
	for _, scope := range []string{east, "west"} {
		_, err = api.TestScoped(other, scope, local.Name)
		require.Error(t, err)
	}
	_, err = api.TestScoped(ctx, "west", local.Name)
	require.Error(t, err)
	require.Zero(t, probes)
	result, err := api.TestScoped(ctx, east, local.Name)
	require.NoError(t, err)
	require.Equal(t, "passed", result.Status)
	_, err = api.ActivateScoped(other, east, local.Name, local.ETag)
	require.Error(t, err)
	active, err := api.ActivateScoped(ctx, east, local.Name, local.ETag)
	require.NoError(t, err)
	require.Equal(t, east, active.ScopeID)
	require.Equal(t, "active", active.Status)
	global, err := api.Get(ctx, local.Name)
	require.NoError(t, err)
	require.Equal(t, "draft", global.Status)
	require.Empty(t, global.LastTestStatus)
	before := *global
	_, err = api.DisableScoped(other, east, local.Name, active.ETag)
	var denied *sdk.Error
	require.ErrorAs(t, err, &denied)
	require.Equal(t, sdk.ErrorForbidden, denied.Code)
	disabled, err := api.DisableScoped(ctx, east, local.Name, active.ETag)
	require.NoError(t, err)
	require.Equal(t, east, disabled.ScopeID)
	require.Equal(t, "disabled", disabled.Status)
	require.Equal(t, "passed", disabled.LastTestStatus)
	active, err = api.ActivateScoped(ctx, east, local.Name, disabled.ETag)
	require.NoError(t, err)
	seen, err := api.GetScoped(ctx, east, local.Name)
	require.NoError(t, err)
	require.Equal(t, active.ETag, seen.ETag)
	dsn := "replacement.db"
	patch := sdk.UpdateConnectorInput{ETag: seen.ETag, DSNTemplate: &dsn}
	_, err = api.GetScoped(other, east, local.Name)
	require.Error(t, err)
	_, err = api.UpdateScoped(other, east, local.Name, patch)
	require.Error(t, err)
	updated, err := api.UpdateScoped(ctx, east, local.Name, patch)
	require.NoError(t, err)
	require.Equal(t, "draft", updated.Status)
	require.Empty(t, updated.LastTestStatus)
	_, err = api.ActivateScoped(ctx, east, local.Name, updated.ETag)
	require.Error(t, err)
	_, err = api.UpdateScoped(ctx, east, local.Name, patch)
	require.Error(t, err)
	global, err = api.Get(ctx, local.Name)
	require.NoError(t, err)
	require.Equal(t, before, *global)

}

// The fixture is a disposable MySQL metadata database with the current schema.
// The global connector probes that database. East probes a distinct database
// created only after its first probe has failed.
func TestScopedConnectorLifecycleMySQL(t *testing.T) {
	dsn := os.Getenv("STUDIO_CONNECTOR_LIFECYCLE_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires a disposable MySQL database")
	}
	ctx := sdk.WithPrincipal(t.Context(), sdk.Principal{Subject: "owner"})
	db := connectorfixture.ConnectorDB(ctx, t, "STUDIO_CONNECTOR_LIFECYCLE_MYSQL_DSN")
	var err error
	east := namespaceaccess.ID("owner", "east")
	_, err = db.ExecContext(ctx, "INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,'owner','east','East','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", east)
	require.NoError(t, err)
	cfg, err := mysql.ParseDSN(dsn)
	require.NoError(t, err)
	cfg.DBName = "studio_east_probe_fixture"
	client, err := sdk.NewClient(&Transport{DB: db, Authorizer: allowAuthorizer{}, Probe: connectivity.SQLProbe{}})
	require.NoError(t, err)
	api := client.Connectors()
	global, err := api.Create(ctx, sdk.CreateConnectorInput{Name: "analytics", Driver: "mysql", DSNTemplate: dsn})
	require.NoError(t, err)
	local, err := api.Create(ctx, sdk.CreateConnectorInput{ScopeID: &east, Name: "analytics", Driver: "mysql", DSNTemplate: cfg.FormatDSN()})
	require.NoError(t, err)
	require.Equal(t, global.ETag, local.ETag)
	tested, err := api.Test(ctx, global.Name)
	require.NoError(t, err)
	require.Equal(t, "passed", tested.Status)

	type evidence struct {
		Status          string
		Revision        int64
		Probe, Code     sql.NullString
		Tested, Updated sql.NullTime
	}
	read := func(scope string) evidence {
		t.Helper()
		name := "analytics"
		if scope != "" {
			var err error
			name, err = connectorkey.Local(scope, name)
			require.NoError(t, err)
		}
		var e evidence
		require.NoError(t, db.QueryRowContext(ctx, "SELECT status,etag,last_test_status,last_test_error_code,last_tested_at,updated_at FROM connectors WHERE name=?", name).Scan(&e.Status, &e.Revision, &e.Probe, &e.Code, &e.Tested, &e.Updated))
		return e
	}
	before := read("")
	require.Equal(t, local.ETag, before.Revision)
	require.Equal(t, "draft", before.Status)
	require.Equal(t, "passed", before.Probe.String)
	require.True(t, before.Tested.Valid)

	tested, err = api.TestScoped(ctx, east, local.Name)
	require.NoError(t, err)
	require.Equal(t, "failed", tested.Status)
	require.Equal(t, "database_not_found", tested.ErrorCode)
	failed := read(east)
	require.Equal(t, "failed", failed.Probe.String)
	require.Equal(t, tested.ErrorCode, failed.Code.String)
	var sdkErr *sdk.Error
	_, err = api.ActivateScoped(ctx, east, local.Name, local.ETag)
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, sdk.ErrorInvalidArgument, sdkErr.Code)
	require.Equal(t, failed, read(east))
	require.Equal(t, before, read(""))

	_, err = db.ExecContext(ctx, "CREATE DATABASE studio_east_probe_fixture")
	require.NoError(t, err)
	tested, err = api.TestScoped(ctx, east, local.Name)
	require.NoError(t, err)
	require.Equal(t, "passed", tested.Status)
	passed := read(east)
	require.Equal(t, "passed", passed.Probe.String)
	require.False(t, passed.Code.Valid)
	require.Equal(t, local.ETag, passed.Revision)
	_, err = api.ActivateScoped(ctx, east, local.Name, local.ETag+1)
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, sdk.ErrorConflict, sdkErr.Code)
	require.Equal(t, passed, read(east))
	active, err := api.ActivateScoped(ctx, east, local.Name, local.ETag)
	require.NoError(t, err)
	require.Equal(t, east, active.ScopeID)
	final := read(east)
	require.Equal(t, "active", final.Status)
	require.Equal(t, local.ETag+1, final.Revision)
	require.Equal(t, passed.Tested, final.Tested)
	_, err = api.ActivateScoped(ctx, east, local.Name, local.ETag)
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, sdk.ErrorConflict, sdkErr.Code)
	require.Equal(t, final, read(east))
	require.Equal(t, before, read(""))
	// Both active bindings now have the same logical name and revision. An
	// update guarded by name and etag alone could match either one.
	_, err = api.Activate(ctx, global.Name, global.ETag)
	require.NoError(t, err)
	globalActive := read("")
	require.Equal(t, "active", globalActive.Status)
	require.Equal(t, final.Revision, globalActive.Revision)
	require.Equal(t, "passed", final.Probe.String)
	require.True(t, final.Tested.Valid)

	disabled, err := api.DisableScoped(ctx, east, local.Name, final.Revision)
	require.NoError(t, err)
	require.Equal(t, east, disabled.ScopeID)
	require.Equal(t, final.Revision+1, disabled.ETag)
	afterDisable := read(east)
	require.Equal(t, "disabled", afterDisable.Status)
	require.Equal(t, disabled.ETag, afterDisable.Revision)
	require.Equal(t, final.Probe, afterDisable.Probe)
	require.Equal(t, final.Code, afterDisable.Code)
	require.Equal(t, final.Tested, afterDisable.Tested)
	require.Equal(t, globalActive, read(""))

	reactivated, err := api.ActivateScoped(ctx, east, local.Name, disabled.ETag)
	require.NoError(t, err)
	afterActivation := read(east)
	require.Equal(t, "active", afterActivation.Status)
	require.Equal(t, disabled.ETag+1, afterActivation.Revision)
	require.Equal(t, afterActivation.Revision, reactivated.ETag)
	require.Equal(t, final.Probe, afterActivation.Probe)
	require.Equal(t, final.Code, afterActivation.Code)
	require.Equal(t, final.Tested, afterActivation.Tested)
	require.Equal(t, globalActive, read(""))
	current, err := api.GetScoped(ctx, east, local.Name)
	require.NoError(t, err)
	require.Equal(t, afterActivation.Revision, current.ETag)
	cfg.DBName = "studio_east_updated_fixture"
	_, err = db.ExecContext(ctx, "CREATE DATABASE studio_east_updated_fixture")
	require.NoError(t, err)
	destination := cfg.FormatDSN()
	patch := sdk.UpdateConnectorInput{ETag: current.ETag, DSNTemplate: &destination}
	updated, err := api.UpdateScoped(ctx, east, local.Name, patch)
	require.NoError(t, err)
	require.Equal(t, "draft", updated.Status)
	require.Empty(t, updated.LastTestStatus)
	require.Nil(t, updated.LastTestedAt)
	_, err = api.UpdateScoped(ctx, east, local.Name, patch)
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, sdk.ErrorConflict, sdkErr.Code)
	_, err = api.ActivateScoped(ctx, east, local.Name, updated.ETag)
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, sdk.ErrorInvalidArgument, sdkErr.Code)
	tested, err = api.TestScoped(ctx, east, local.Name)
	require.NoError(t, err)
	require.Equal(t, "passed", tested.Status)
	active, err = api.ActivateScoped(ctx, east, local.Name, updated.ETag)
	require.NoError(t, err)
	require.Equal(t, updated.ETag+1, active.ETag)
	require.Equal(t, globalActive, read(""))

}
