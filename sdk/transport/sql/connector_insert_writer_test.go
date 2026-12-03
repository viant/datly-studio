package sqltransport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/stretchr/testify/require"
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
	_, err = db.ExecContext(ctx, "INSERT INTO connector_names(name) VALUES ('local-only')")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO connectors(scope_id,name,driver,owner_id,status,created_at,updated_at) VALUES('east','local-only','sqlite','east-owner','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)")
	require.NoError(t, err)
	_, err = client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: "local-only", Driver: "sqlite"})
	require.NoError(t, err)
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
