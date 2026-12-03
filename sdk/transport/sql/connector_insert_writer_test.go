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

	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/datatest/connectorfixture"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/schema"
	"github.com/viant/datly-studio/sdk"
	_ "modernc.org/sqlite"
)

func TestConnectorInsertWriterPreservesDefaultsAndRejectsDuplicate(t *testing.T) {
	ctx := sdk.WithPrincipal(context.Background(), sdk.Principal{Subject: "owner"})
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := schema.ApplySQLite(ctx, db, "studio"); err != nil {
		t.Fatal(err)
	}
	client, err := sdk.NewClient(&Transport{DB: db, Authorizer: allowAuthorizer{}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: "scoped:analytics", Driver: "sqlite"})
	var reserved *sdk.Error
	if !errors.As(err, &reserved) || reserved.Code != sdk.ErrorInvalidArgument {
		t.Fatalf("reserved name error=%v", err)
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
	if status != "draft" || options != string(created.Options) || etag != 1 {
		t.Fatalf("stored status=%q options=%q etag=%d", status, options, etag)
	}
	_, err = client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: created.Name, Driver: "sqlite"})
	var sdkErr *sdk.Error
	if !errors.As(err, &sdkErr) || sdkErr.Code != sdk.ErrorConflict {
		t.Fatalf("duplicate insert error=%v, want conflict", err)
	}
}

func TestPublicScopedConnectorCreationLayout30(t *testing.T) {
	ctx := sdk.WithPrincipal(context.Background(), sdk.Principal{Subject: "owner"})
	db := connectorfixture.ConnectorDB(ctx, t, "STUDIO_CREATE_SDK_MYSQL_DSN")
	east := namespaceaccess.ID("owner", "east")
	if _, err := db.ExecContext(ctx, "INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,'owner','east','East','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", east); err != nil {
		t.Fatal(err)
	}
	client, err := sdk.NewClient(&Transport{DB: db, Authorizer: allowAuthorizer{}})
	if err != nil {
		t.Fatal(err)
	}
	connectors := client.Connectors()
	global, err := connectors.Create(ctx, sdk.CreateConnectorInput{Name: "analytics", Driver: "sqlite", Description: "global"})
	if err != nil {
		t.Fatal(err)
	}
	local := sdk.CreateConnectorInput{ScopeID: &east, Name: "analytics", Driver: "sqlite", Description: "east"}
	denied := sdk.WithPrincipal(ctx, sdk.Principal{Subject: "other"})
	_, err = connectors.Create(denied, local)
	var failure *sdk.Error
	if !errors.As(err, &failure) || failure.Code != sdk.ErrorForbidden {
		t.Fatalf("namespace denial: %v", err)
	}
	missing := local
	missing.Name = "absent"
	if _, err = connectors.Create(ctx, missing); !errors.As(err, &failure) || failure.Code != sdk.ErrorInvalidArgument {
		t.Fatalf("missing global: %v", err)
	}
	created, err := connectors.Create(ctx, local)
	if err != nil || created.Name != "analytics" || created.ScopeID != east || created.Status != "draft" || created.ETag != 1 {
		t.Fatalf("created=%+v err=%v", created, err)
	}
	local.Description = "collision"
	if _, err = connectors.Create(ctx, local); !errors.As(err, &failure) || failure.Code != sdk.ErrorConflict {
		t.Fatalf("duplicate: %v", err)
	}
	key, err := connectorkey.Local(east, "analytics")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = connectors.Get(ctx, key); !errors.As(err, &failure) || failure.Code != sdk.ErrorNotFound {
		t.Fatalf("physical Get: %v", err)
	}
	page, err := connectors.List(ctx, sdk.ListConnectorsInput{})
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != global.Name {
		t.Fatalf("list=%+v err=%v", page, err)
	}
	got, err := connectors.Get(ctx, "analytics")
	if err != nil || got.ETag != global.ETag || got.Description != "global" {
		t.Fatalf("global=%+v err=%v", got, err)
	}
	var desc string
	var etag, count int
	if err = db.QueryRowContext(ctx, "SELECT description,etag FROM connectors WHERE name=?", key).Scan(&desc, &etag); err != nil || desc != "east" || etag != 1 {
		t.Fatalf("local %q revision %d err=%v", desc, etag, err)
	}
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM connectors").Scan(&count); err != nil || count != 2 {
		t.Fatalf("stored rows=%d err=%v", count, err)
	}

	// Rehearse a pre-existing binding occupying the physical key. MySQL's default
	// collation also matches the accented prefix; SQLite requires identical bytes.
	collision := sdk.CreateConnectorInput{Name: "occupied", Driver: "sqlite", Description: "global original"}
	if _, err = connectors.Create(ctx, collision); err != nil {
		t.Fatal(err)
	}
	occupied, err := connectorkey.Local(east, collision.Name)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("STUDIO_CREATE_SDK_MYSQL_DSN") != "" {
		occupied = strings.Replace(occupied, "scoped:", "scóped:", 1)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO connectors(name,driver,description,owner_id,status,etag,created_at,updated_at) VALUES(?,'sqlite','legacy original','other','disabled',7,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", occupied); err != nil {
		t.Fatal(err)
	}
	collision.ScopeID = &east
	if _, err = connectors.Create(ctx, collision); !errors.As(err, &failure) || failure.Code != sdk.ErrorConflict {
		t.Fatalf("legacy collision: %v", err)
	}
	if err = db.QueryRowContext(ctx, "SELECT description,etag FROM connectors WHERE name=?", occupied).Scan(&desc, &etag); err != nil || etag != 7 || desc != "legacy original" {
		t.Fatalf("legacy row changed: %s %d %v", desc, etag, err)
	}
	got, err = connectors.Get(ctx, "occupied")
	if err != nil || got.ETag != 1 || got.Description != "global original" {
		t.Fatalf("collision affected global: %+v %v", got, err)
	}
}
