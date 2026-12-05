package preview

import (
	"context"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/runtime/accessprovider"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/internal/datatest/connectorfixture"
	"github.com/viant/datly-studio/internal/namespaceaccess"
)

func TestConnectorReaderKeepsPrincipalVisibilityAndPublicMode(t *testing.T) {
	ctx := context.Background()
	db := datatest.OpenSQLite(t, "preview_connectors", "studio")
	_, err := db.ExecContext(ctx, `
INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,etag,created_at,updated_at)
VALUES('owned','sqlite','file:owned.db','alice','active','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
INSERT INTO connectors(name,driver,secret_ref,owner_id,status,options_json,etag,created_at,updated_at)
VALUES('secret','sqlite','file:/server/secret.txt','alice','active','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,etag,created_at,updated_at)
VALUES('shared','sqlite','file:shared.db','bob','active','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,etag,created_at,updated_at)
VALUES('hidden','sqlite','file:hidden.db','bob','active','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,etag,created_at,updated_at)
VALUES('disabled','sqlite','file:disabled.db','alice','disabled','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,etag,created_at,updated_at,deleted_at)
VALUES('deleted','sqlite','file:deleted.db','alice','deleted','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
INSERT INTO namespaces(owner_id,name,title,status,etag,created_at,updated_at)
VALUES('bob','general','General','active',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
INSERT INTO components(id,namespace,slug,title,owner_id,status,default_connector_name,component_scope,component_name,etag,created_at,updated_at)
VALUES('shared-report','general','shared-report','Shared','bob','active','shared','example.com/shared','reader',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
INSERT INTO components(id,namespace,slug,title,owner_id,status,default_connector_name,component_scope,component_name,etag,created_at,updated_at)
VALUES('hidden-report','general','hidden-report','Hidden','bob','active','hidden','example.com/hidden','reader',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
INSERT INTO component_acl(report_id,subject_type,subject_id,can_view,can_run)
VALUES('shared-report','user','alice',TRUE,FALSE);
INSERT INTO component_acl(report_id,subject_type,subject_id,can_view,can_run)
VALUES('hidden-report','role','alice',TRUE,FALSE);`)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := NewConnectorReader(db)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(ctx)

	for _, test := range []struct {
		subject string
		want    []string
	}{
		{subject: "alice", want: []string{"owned", "secret", "shared"}},
		{subject: "bob", want: []string{"hidden", "shared"}},
		{subject: "unknown", want: nil},
	} {
		rows, readErr := reader.ListForPrincipal(ctx, test.subject)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if names := connectorNames(rows); !reflect.DeepEqual(names, test.want) {
			t.Fatalf("subject %s connectors=%v want %v", test.subject, names, test.want)
		}
	}
	all, err := reader.ListAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if names := connectorNames(all); !reflect.DeepEqual(names, []string{"hidden", "owned", "secret", "shared"}) {
		t.Fatalf("public connector set=%v", names)
	}
	if _, err := reader.ListForPrincipal(ctx, ""); err == nil {
		t.Fatal("empty subject selected connectors")
	}
	if _, err := db.ExecContext(ctx, `UPDATE components SET deleted_at=CURRENT_TIMESTAMP WHERE id='shared-report'`); err != nil {
		t.Fatal(err)
	}
	afterDelete, err := reader.ListForPrincipal(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if names := connectorNames(afterDelete); !reflect.DeepEqual(names, []string{"owned", "secret"}) {
		t.Fatalf("deleted report still granted a connector: %v", names)
	}
}

func connectorNames(rows []connectorDefinition) []string {
	if len(rows) == 0 {
		return nil
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	return names
}

func TestAdministratorRuntimeConnectorsRemainActiveAndLive(t *testing.T) {
	t.Setenv("STUDIO_NAMESPACE_ADMIN_ROLE", "DATA_ADMIN")
	db := datatest.OpenSQLite(t, "admin_runtime_connectors", "studio")
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `INSERT INTO connectors(name,driver,dsn_template,owner_id,status,options_json,etag,created_at,updated_at) VALUES
 ('foreign','sqlite','file:foreign.db','owner','active','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
 ('inactive','sqlite','file:inactive.db','owner','disabled','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
 ('deleted','sqlite','file:deleted.db','owner','active','{}',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP);
 UPDATE connectors SET deleted_at=CURRENT_TIMESTAMP WHERE name='deleted'`); err != nil {
		t.Fatal(err)
	}
	provider := &runtimeAdministratorFacts{facts: authz.Facts{Subject: "operator", Issuer: "fixture", Tenant: "fixture", Roles: []string{"DATA_ADMIN"}, ValidUntil: time.Now().Add(time.Minute)}}
	ctx = accessprovider.WithProvider(ctx, provider)
	reader, err := NewConnectorReader(db)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(ctx)
	rows, err := reader.ListForPrincipal(ctx, "operator")
	if err != nil || !reflect.DeepEqual(connectorNames(rows), []string{"foreign"}) {
		t.Fatalf("admin active connectors: %v %v", connectorNames(rows), err)
	}
	provider.facts.Roles = nil
	rows, err = reader.ListForPrincipal(ctx, "operator")
	if err != nil || len(rows) != 0 {
		t.Fatalf("removed authority retained: %+v %v", rows, err)
	}
}

type runtimeAdministratorFacts struct{ facts authz.Facts }

func (p *runtimeAdministratorFacts) Resolve(context.Context) (authz.Facts, error) {
	return p.facts, nil
}

func TestScopedPreviewConnectorRouting(t *testing.T) {
	ctx := t.Context()
	db := connectorfixture.ConnectorDB(ctx, t, "STUDIO_PREVIEW_ROUTING_MYSQL_DSN")
	eastID, westID := namespaceaccess.ID("owner", "east"), namespaceaccess.ID("owner", "west")
	key, err := connectorkey.Local(eastID, "analytics")
	require.NoError(t, err)
	for _, binding := range []struct{ name, owner, dsn string }{{"analytics", "global-owner", "global-db"}, {key, "east-owner", "east-db"}} {
		_, err = db.ExecContext(ctx, `INSERT INTO connectors(name,driver,dsn_template,owner_id,status,created_at,updated_at) VALUES(?,'sqlite',?,?,'active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, binding.name, binding.dsn, binding.owner)
		require.NoError(t, err)
	}
	reader, err := NewConnectorReader(db)
	require.NoError(t, err)
	defer reader.Close(ctx)
	for _, tc := range []struct{ namespace, owner, dsn string }{{eastID, "east-owner", "east-db"}, {eastID, "global-owner", ""}, {westID, "global-owner", "global-db"}, {westID, "east-owner", ""}} {
		rows, err := reader.listForPrincipal(ctx, tc.owner, tc.namespace)
		require.NoError(t, err)
		if tc.dsn == "" {
			require.Empty(t, rows)
			continue
		}
		require.Len(t, rows, 1)
		require.Equal(t, "analytics", rows[0].Name)
		require.Equal(t, tc.dsn, rows[0].DSN)
	}
	_, err = db.ExecContext(ctx, `UPDATE connectors SET status='disabled' WHERE name=?`, key)
	require.NoError(t, err)
	east, err := reader.listAll(ctx, eastID)
	require.NoError(t, err)
	require.Empty(t, east)
	west, err := reader.listAll(ctx, westID)
	require.NoError(t, err)
	require.Len(t, west, 1)
	require.Equal(t, "global-db", west[0].DSN)

	for _, ns := range []string{eastID, westID} {
		key, err := connectorkey.Local(ns, "my_db")
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, "INSERT INTO connectors(name,driver,dsn_template,owner_id,status,created_at,updated_at) VALUES(?,'sqlite',?,'local-owner','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", key, ns)
		require.NoError(t, err)
	}
	for _, ns := range []string{eastID, westID} {
		rows, err := reader.listForPrincipal(ctx, "local-owner", ns)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "my_db", rows[0].Name)
		require.Equal(t, ns, rows[0].DSN)
	}
}
