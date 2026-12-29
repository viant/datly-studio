package sqltransport

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/runtime/accessprovider"
	"github.com/viant/datly-studio/schema"
	"github.com/viant/datly-studio/sdk"
	_ "modernc.org/sqlite"
)

func TestConnectorCatalogReaderPaginatesBeyondDefaultViewLimit(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := schema.ApplySQLite(ctx, db, "studio"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const count = 137
	for i := count - 1; i >= 0; i-- {
		name := fmt.Sprintf("connector-%03d", i)
		var dsn, secret any
		if i == 0 {
			dsn, secret = "file:primary.db", "secret://primary"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO connectors
			(name,driver,dsn_template,secret_ref,description,owner_id,status,options_json,etag,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, name, "sqlite", dsn, secret, nil, "owner", "draft", `{}`, 1, now, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	transport := &Transport{DB: db}
	owner := sdk.WithPrincipal(ctx, sdk.Principal{Subject: "owner"})
	items, err := transport.readConnectorCatalog(owner, connectorCatalogRequest{Query: "SQLITE", Limit: 150})
	if err != nil || len(items) != count {
		t.Fatalf("catalog count=%d err=%v", len(items), err)
	}
	if items[0].Name != "connector-000" || items[count-1].Name != "connector-136" ||
		!items[0].DSNConfigured || !items[0].SecretConfigured || string(items[0].Options) != `{}` ||
		items[1].DSNConfigured || items[1].SecretConfigured {
		t.Fatalf("catalog ordering/nullable fields: first=%+v second=%+v last=%+v", items[0], items[1], items[count-1])
	}
	page, err := transport.readConnectorCatalog(owner, connectorCatalogRequest{Limit: 1, Offset: 136})
	if err != nil || len(page) != 1 || page[0].Name != "connector-136" {
		t.Fatalf("tail page=%+v err=%v", page, err)
	}
	other := sdk.WithPrincipal(ctx, sdk.Principal{Subject: "other"})
	visible, err := transport.readConnectorCatalog(other, connectorCatalogRequest{Permission: "view", Limit: 150})
	if err != nil || len(visible) != count {
		t.Fatalf("other principal global catalog=%d err=%v", len(visible), err)
	}
}

func TestAvailableConnectorNamesPaginatesGeneratedCatalog(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := schema.ApplySQLite(ctx, db, "studio"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const count = 503
	for i := count - 1; i >= 0; i-- {
		name := fmt.Sprintf("connector-%03d", i)
		if _, err := tx.ExecContext(ctx, `INSERT INTO connectors
			(name,driver,owner_id,status,options_json,etag,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?)`, name, "sqlite", "owner", "active", `{}`, 1, now, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, extra := range []struct{ name, owner, status string }{
		{"outside", "other", "active"}, {"inactive", "owner", "draft"},
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO connectors
			(name,driver,owner_id,status,options_json,etag,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?)`, extra.name, "sqlite", extra.owner, extra.status, `{}`, 1, now, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	transport := &Transport{DB: db}
	owner := sdk.WithPrincipal(ctx, sdk.Principal{Subject: "owner"})
	names, err := transport.availableConnectorNames(owner, "")
	if err != nil || len(names) != count {
		t.Fatalf("owner active connector names: count=%d err=%v", len(names), err)
	}
	if names[0] != "connector-000" || names[count-1] != "connector-502" {
		t.Fatalf("owner active connector ordering: first=%s last=%s", names[0], names[count-1])
	}
	other := sdk.WithPrincipal(ctx, sdk.Principal{Subject: "other"})
	names, err = transport.availableConnectorNames(other, "")
	if err != nil || len(names) != 1 || names[0] != "outside" {
		t.Fatalf("other active connector names=%v err=%v", names, err)
	}
}

func TestAdministratorCatalogDoesNotExtendConnectorMutation(t *testing.T) {
	t.Setenv("STUDIO_NAMESPACE_ADMIN_ROLE", "DATA_ADMIN")
	f := newImportFixture(t)
	provider := &catalogAdministratorFacts{facts: authz.Facts{Subject: "operator", Issuer: "fixture", Tenant: "fixture", Roles: []string{"DATA_ADMIN"}, ValidUntil: time.Now().Add(time.Minute)}}
	ctx := accessprovider.WithProvider(sdk.WithPrincipal(f.ctx, sdk.Principal{Subject: "operator"}), provider)
	page, err := f.client.Connectors().List(ctx, sdk.ListConnectorsInput{Limit: 100})
	if err != nil || len(page.Items) == 0 {
		t.Fatalf("administrator catalog: %+v %v", page, err)
	}
	connector := page.Items[0]
	description := "must not be saved"
	_, err = f.client.Connectors().Update(ctx, connector.Name, sdk.UpdateConnectorInput{ETag: connector.ETag, Description: &description})
	if err == nil {
		t.Fatal("administrator read grant became an edit grant")
	}
	var stored string
	if err = f.db.QueryRowContext(f.ctx, "SELECT COALESCE(description,'') FROM connectors WHERE name=?", connector.Name).Scan(&stored); err != nil || stored == description {
		t.Fatalf("mutation changed connector: %q %v", stored, err)
	}
	t.Setenv("STUDIO_CONNECTOR_ADMIN_ROLE", "CONNECTOR_MANAGER")
	provider.facts.Roles = []string{"CONNECTOR_MANAGER"}
	description = "managed"
	updated, err := f.client.Connectors().Update(ctx, connector.Name, sdk.UpdateConnectorInput{ETag: connector.ETag, Description: &description})
	if err != nil || updated.OwnerID != connector.OwnerID || updated.ETag != connector.ETag+1 {
		t.Fatalf("global edit: %+v %v", updated, err)
	}
	provider.facts.Roles = nil
	if _, err = f.client.Connectors().Update(ctx, connector.Name, sdk.UpdateConnectorInput{ETag: updated.ETag, Description: &description}); err == nil {
		t.Fatal("removed role retained edit access")
	}
	page, err = f.client.Connectors().List(ctx, sdk.ListConnectorsInput{Limit: 100})
	if err != nil || len(page.Items) == 0 {
		t.Fatalf("global catalog after administrator role removal: %+v %v", page, err)
	}
	for _, item := range page.Items {
		if item.ScopeID != "" {
			t.Fatalf("scoped connector remained available after administrator role removal: %+v", item)
		}
	}
}

func TestScopedConnectorListVisibilityAndEditAuthority(t *testing.T) {
	f := newImportFixture(t)
	connectors := f.client.Connectors()
	eastID := namespaceaccess.ID("owner", "east")
	for _, scope := range []string{"east", "central"} {
		scopeID := namespaceaccess.ID("owner", scope)
		key, keyErr := connectorkey.Local(scopeID, "source")
		if keyErr != nil {
			t.Fatal(keyErr)
		}

		_, err := f.db.ExecContext(f.ctx, "INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,'owner',?,?,'active',?,?)", scopeID, scope, scope, f.now, f.now)
		require.NoError(t, err)
		_, err = f.db.ExecContext(f.ctx, "INSERT INTO connectors(name,driver,owner_id,status,etag,created_at,updated_at) VALUES(?,'sqlite','owner','active',1,?,?)", key, f.now, f.now)
		require.NoError(t, err)
	}
	_, err := f.db.ExecContext(f.ctx, "UPDATE components SET namespace_id=? WHERE id=?", eastID, f.report.ID)
	require.NoError(t, err)
	_, err = f.db.ExecContext(f.ctx, "INSERT INTO component_acl(report_id,subject_type,subject_id,can_view) VALUES(?,'user','viewer',TRUE)", f.report.ID)
	require.NoError(t, err)
	viewer := sdk.WithPrincipal(f.ctx, sdk.Principal{Subject: "viewer"})
	page, err := connectors.List(viewer, sdk.ListConnectorsInput{})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Empty(t, page.Items[0].ScopeID)
	page, err = connectors.List(viewer, sdk.ListConnectorsInput{IncludeScoped: true})
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	east, err := connectors.GetScoped(viewer, eastID, "source")
	require.NoError(t, err)
	global, err := connectors.Get(viewer, "source")
	require.NoError(t, err)
	for i, row := range page.Items {
		require.Equal(t, "source", row.Name)
		require.Equal(t, []string{"", eastID}[i], row.ScopeID)
		one, err := connectors.List(viewer, sdk.ListConnectorsInput{IncludeScoped: true, Limit: 1, Offset: i})
		require.NoError(t, err)
		require.Len(t, one.Items, 1)
		require.Equal(t, row.ScopeID, one.Items[0].ScopeID)
	}
	end, err := connectors.List(viewer, sdk.ListConnectorsInput{IncludeScoped: true, Limit: 1, Offset: 2})
	require.NoError(t, err)
	require.Empty(t, end.Items)
	_, err = connectors.GetScoped(viewer, namespaceaccess.ID("owner", "central"), "source")
	require.Error(t, err)
	change := "unauthorized edit"
	t.Setenv("STUDIO_CONNECTOR_ADMIN_ROLE", "CONNECTOR_MANAGER")
	provider := &catalogAdministratorFacts{facts: authz.Facts{Subject: "viewer", Issuer: "fixture", Tenant: "fixture", Roles: []string{"CONNECTOR_MANAGER"}, ValidUntil: time.Now().Add(time.Minute)}}
	_, err = connectors.UpdateScoped(accessprovider.WithProvider(viewer, provider), eastID, "source", sdk.UpdateConnectorInput{ETag: east.ETag, Description: &change})
	require.Error(t, err)
	_, err = connectors.UpdateScoped(viewer, eastID, "source", sdk.UpdateConnectorInput{ETag: east.ETag, Description: &change})
	var denied *sdk.Error
	require.ErrorAs(t, err, &denied)
	require.Equal(t, sdk.ErrorForbidden, denied.Code)
	afterEast, err := connectors.GetScoped(viewer, eastID, "source")
	require.NoError(t, err)
	require.Equal(t, east, afterEast)
	afterGlobal, err := connectors.Get(viewer, "source")
	require.NoError(t, err)
	require.Equal(t, global, afterGlobal)
}

type catalogAdministratorFacts struct{ facts authz.Facts }

func (p *catalogAdministratorFacts) Resolve(context.Context) (authz.Facts, error) {
	return p.facts, nil
}

func TestEffectiveDefaultConnectorPages(t *testing.T) {
	f := newImportFixture(t)
	caller := sdk.WithPrincipal(f.ctx, sdk.Principal{Subject: "owner"})
	east := namespaceaccess.ID("owner", "east")
	west := namespaceaccess.ID("other", "west")
	for _, ns := range []struct{ id, name, owner string }{{east, "east", "owner"}, {west, "west", "other"}} {
		_, err := f.db.ExecContext(caller, "INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,?,?,?,'active',?,?)", ns.id, ns.owner, ns.name, ns.name, f.now, f.now)
		require.NoError(t, err)
	}
	for _, r := range []struct{ scope, name, owner, status string }{
		{"", "pick-hidden", "owner", "active"}, {"", "pick-disabled", "owner", "active"}, {"", "pick-global", "owner", "active"}, {"", "pick-override", "owner", "active"},
		{east, "pick-hidden", "other", "active"}, {east, "pick-disabled", "owner", "disabled"}, {east, "pick-local", "owner", "active"}, {east, "pick-override", "owner", "active"}, {west, "pick-west", "owner", "active"},
	} {
		name := r.name
		if r.scope != "" {
			var err error
			name, err = connectorkey.Local(r.scope, name)
			require.NoError(t, err)
		}
		_, err := f.db.ExecContext(caller, "INSERT INTO connectors(name,driver,owner_id,status,created_at,updated_at) VALUES(?,'sqlite',?,?,?,?)", name, r.owner, r.status, f.now, f.now)
		require.NoError(t, err)
	}
	input := sdk.ListConnectorsInput{EffectiveForNamespaceID: &east, IncludeScoped: true, Query: "pick-", Limit: 1}
	for i, want := range []string{"pick-global", "pick-hidden", "pick-local", "pick-override", ""} {
		input.Offset = i
		page, err := f.client.Connectors().List(caller, input)
		require.NoError(t, err)
		if want == "" {
			require.Empty(t, page.Items)
			break
		}
		require.Len(t, page.Items, 1)
		require.Equal(t, want, page.Items[0].Name)
		if i > 0 {
			require.Equal(t, east, page.Items[0].ScopeID)
			require.Equal(t, "east", page.Items[0].NamespaceName)
		}
	}
	input.EffectiveForNamespaceID = &west
	_, err := f.client.Connectors().List(caller, input)
	require.ErrorContains(t, err, "Selected namespace is unavailable")
}
