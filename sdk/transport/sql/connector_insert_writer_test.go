package sqltransport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/stretchr/testify/require"
	"github.com/viant/authz/oauth"
	"github.com/viant/datly-studio/runtime/accessprovider"
	"os"
	"path/filepath"
	"testing"

	"github.com/viant/datly-studio/schema"
	"github.com/viant/datly-studio/sdk"
	_ "modernc.org/sqlite"
)

func TestConnectorInsertWriterPreservesDefaultsAndRejectsDuplicate(t *testing.T) {
	ctx := sdk.WithPrincipal(context.Background(), sdk.Principal{Subject: "owner"})
	driver, dsn := "sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db")+"?_pragma=foreign_keys(1)"
	if fixture := os.Getenv("STUDIO_CONNECTOR_CREATE_MYSQL_DSN"); fixture != "" {
		driver, dsn = "mysql", fixture
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if driver == "sqlite" {
		if err := schema.ApplySQLite(ctx, db, "studio"); err != nil {
			t.Fatal(err)
		}
	}
	client, err := sdk.NewClient(&Transport{DB: db, Authorizer: allowAuthorizer{}})
	if err != nil {
		t.Fatal(err)
	}
	created, err := client.Connectors().Create(ctx, sdk.CreateConnectorInput{
		Name: "source", Driver: "sqlite", DSNTemplate: "file:source.db",
		Options: json.RawMessage(`{"busy_timeout_ms":1000}`),
	})
	if err != nil || created.OwnerID != "owner" || created.Status != "draft" ||
		created.ETag != 1 || !created.DSNConfigured ||
		string(created.Options) != `{"busy_timeout_ms":1000}` {
		t.Fatalf("created=%+v err=%v", created, err)
	}
	var status, options string
	var etag int64
	if err := db.QueryRowContext(ctx, `SELECT status,options_json,etag FROM connectors WHERE name=?`, created.Name).
		Scan(&status, &options, &etag); err != nil {
		t.Fatal(err)
	}
	require.JSONEq(t, string(created.Options), options)
	if status != "draft" || etag != 1 {
		t.Fatalf("stored status=%q options=%q etag=%d", status, options, etag)
	}
	_, err = client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: created.Name, Driver: "sqlite"})
	var sdkErr *sdk.Error
	if !errors.As(err, &sdkErr) || sdkErr.Code != sdk.ErrorConflict {
		t.Fatalf("duplicate insert error=%v, want conflict", err)
	}
	east := "east"
	_, err = db.ExecContext(ctx, "INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES('east','east-owner','east','East','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)")
	require.NoError(t, err)
	local := sdk.CreateConnectorInput{ScopeID: &east, Name: "local-only", Driver: "sqlite"}
	_, err = client.Connectors().Create(ctx, local)
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, sdk.ErrorForbidden, sdkErr.Code)
	value, err := client.Connectors().Create(sdk.WithPrincipal(ctx, sdk.Principal{Subject: "east-owner"}), local)
	require.NoError(t, err)
	require.Equal(t, east, value.ScopeID)
	_, err = client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: "local-only", Driver: "sqlite"})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "UPDATE namespaces SET allowed_roles_json=? WHERE namespace_id=?", `{"manage":["READER"]}`, east)
	require.NoError(t, err)
	manager := accessprovider.WithProvider(oauth.WithBearer(ctx, "verified-credential"), cubeScopeIdentity{})
	managed, err := client.Connectors().Create(manager, sdk.CreateConnectorInput{ScopeID: &east, Name: "delegated", Driver: "sqlite"})
	require.NoError(t, err)
	require.Equal(t, east, managed.ScopeID)
	require.Equal(t, "owner", managed.OwnerID)
	var retained string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT owner_id FROM connectors WHERE scope_id='east' AND name='local-only'").Scan(&retained))
	require.Equal(t, "east-owner", retained)
	reject := `CREATE TRIGGER reject_child BEFORE INSERT ON connectors WHEN NEW.name='rollback' BEGIN SELECT RAISE(ABORT,'fixture rejection'); END`
	undo := "DROP TRIGGER IF EXISTS reject_child"
	if driver == "mysql" {
		reject = `ALTER TABLE connectors ADD CONSTRAINT reject_child CHECK (name <> 'rollback')`
		undo = "ALTER TABLE connectors DROP CHECK reject_child"
	}
	_, err = db.ExecContext(ctx, reject)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.ExecContext(context.WithoutCancel(ctx), undo) })
	_, err = client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: "rollback", Driver: "sqlite"})
	require.Error(t, err)
	var count int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM connector_names WHERE name='rollback'").Scan(&count))
	require.Zero(t, count)

}
