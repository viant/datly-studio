package sqltransport

import (
	"database/sql"
	"errors"
	cf "github.com/viant/datly-studio/studio/connectors/store_config"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/runtime/preview"
	"github.com/viant/datly-studio/schema"
	"github.com/viant/datly-studio/sdk"
	st "github.com/viant/datly-studio/studio/connectors/store_status"
	report "github.com/viant/datly-studio/studio/reports/store_insert"
	xhandler "github.com/viant/xdatly/handler"
)

func TestScopedBindingProof(t *testing.T) {
	ctx := sdk.WithPrincipal(t.Context(), sdk.Principal{Subject: "owner"})
	driver, dsn := "sqlite", filepath.Join(t.TempDir(), "meta.db")+"?_pragma=foreign_keys(1)"
	if mysql := os.Getenv("PROOF_MYSQL"); mysql != "" {
		driver, dsn = "mysql", mysql
	}
	db, err := sql.Open(driver, dsn)
	require.NoError(t, err)
	defer db.Close()
	if driver == "sqlite" {
		require.NoError(t, schema.ApplySQLite(ctx, db, "studio"))
	}
	run := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	transport := &Transport{DB: db}
	now := time.Now().UTC()
	east := namespaceaccess.ID("owner", "east")
	run("insert into connector_names values ('analytics')")
	bind := func(scope, dsn, owner string) {
		run("insert into connectors(scope_id,name,driver,dsn_template,owner_id,status,etag,created_at,updated_at) values (?,'analytics','sqlite',?,?,'active',7,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", scope, dsn, owner)
	}
	bind(east, "east.db", "owner")
	create := func(ns string) {
		run("insert into namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) values (?,'owner',?,?,'active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", namespaceaccess.ID("owner", ns), ns, ns)
		row := &report.StoredReport{Id: ns, Namespace: ns, Slug: ns, Title: ns, OwnerId: "owner", Status: "draft", DefaultConnectorName: "analytics", ComponentScope: "fixture/" + ns, ComponentName: "reader", Etag: 1, CreatedAt: now, UpdatedAt: now, Has: &report.StoredReportHas{Id: true, Namespace: true, Slug: true, Title: true, OwnerId: true, Status: true, DefaultConnectorName: true, ComponentScope: true, ComponentName: true, Etag: true, CreatedAt: true, UpdatedAt: true}}
		require.NoError(t, transport.writeReportInsert(ctx, row))
		run("insert into component_versions(report_id,version_no,state,authoring_mode,authored_dql,generated_dql,component_spec_json,spec_format_version,spec_hash,type_manifest_json,compile_status,datly_version,compiler_version,source_revision,created_by,created_at) values (?,1,'draft','dql','SELECT 1','SELECT 1','{}','studio.v1','one','{}','valid','v1','v1',1,'owner',CURRENT_TIMESTAMP)", ns)
	}
	create("east")
	reader, err := preview.NewDefinitionReader(db)
	require.NoError(t, err)
	defer reader.Close(ctx)
	selected := func(ns, want string) {
		t.Helper()
		row, err := reader.Get(ctx, ns, 1)
		require.NoError(t, err)
		require.Equal(t, want, *row.DsnTemplate)
	}
	change := func(op string, rev int64) error {
		row := &st.StoredConnector{ScopeId: east, Name: "analytics", Etag: &rev, UpdatedAt: &now, Has: &st.StoredConnectorHas{ScopeId: true, Name: true, Etag: true, UpdatedAt: true}}
		if op == "delete" {
			row.SetDeletedAt(&now)
		}
		return transport.writeConnectorStatus(ctx, op, row)
	}
	state := func(scope, status string, rev int64) {
		t.Helper()
		var got string
		var etag int64
		require.NoError(t, db.QueryRowContext(ctx, "select status,etag from connectors where scope_id=? and name='analytics'", scope).Scan(&got, &etag))
		require.Equal(t, status, got)
		require.Equal(t, rev, etag)
	}
	selected("east", "east.db")
	var conflict *xhandler.Conflict
	err = change("delete", 7)
	require.True(t, errors.As(err, &conflict), "unexpected removal result: %v", err)
	state(east, "active", 7)
	bind("", "global.db", "foreign")
	create("west")
	err = change("delete", 7)
	require.True(t, errors.As(err, &conflict), "unauthorized global removal: %v", err)
	state(east, "active", 7)
	run("insert into component_acl(report_id,subject_type,subject_id,can_view) values ('east','user','owner',true)")
	err = change("delete", 7)
	require.True(t, errors.As(err, &conflict), "local grant incorrectly shared global: %v", err)
	state(east, "active", 7)
	run("insert into component_acl(report_id,subject_type,subject_id,can_view) values ('west','user','owner',true)")
	run("UPDATE connectors SET status='disabled' WHERE scope_id=''")
	err = change("delete", 7)
	require.ErrorAs(t, err, &conflict)
	state(east, "active", 7)
	run("UPDATE connectors SET status='active' WHERE scope_id=''")
	err = change("delete", 6)
	require.ErrorAs(t, err, &conflict)
	state(east, "active", 7)
	selected("east", "east.db")
	selected("west", "global.db")
	require.NoError(t, change("disable", 7))
	state(east, "disabled", 8)
	state("", "active", 7)
	_, err = reader.Get(ctx, "east", 1)
	require.ErrorContains(t, err, "Required reader connector is unavailable")
	_, err = (preview.Dynamic{StudioDB: db}).Execute(ctx, "east", 1, sdk.PreviewInput{})
	require.ErrorContains(t, err, "Required reader connector is unavailable")
	selected("west", "global.db")
	if os.Getenv("PROOF_RACE") == "1" {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer tx.Rollback()
		var status string
		require.NoError(t, tx.QueryRowContext(ctx, "SELECT status FROM connectors WHERE scope_id=? AND name='analytics' FOR UPDATE", east).Scan(&status))
		require.Equal(t, "disabled", status)
		_, err = tx.ExecContext(ctx, "DELETE FROM component_acl WHERE report_id='west' AND subject_id='owner'")
		require.NoError(t, err)
		done := make(chan error, 1)
		go func() { done <- change("delete", 8) }()
		select {
		case err := <-done:
			t.Fatalf("removal finished before competing transaction committed: %v", err)
		case <-time.After(750 * time.Millisecond):
		}
		require.NoError(t, tx.Commit())
		err = <-done
		if err == nil {
			state(east, "deleted", 9)
			t.Fatal("removal committed after the only global share was revoked; local revision advanced to 9")
		}
		state(east, "disabled", 8)
		run("insert into component_acl(report_id,subject_type,subject_id,can_view) values ('west','user','owner',true)")
	}
	require.NoError(t, change("delete", 8))
	state(east, "deleted", 9)
	selected("east", "global.db")
	config := func(rev int64, dsn string) *cf.StoredConnector {
		row := &cf.StoredConnector{}
		row.SetScopeId(east)
		row.SetName("analytics")
		row.SetDriver("sqlite")
		row.SetDsnTemplate(&dsn)
		row.SetSecretRef(nil)
		row.SetDescription(nil)
		row.SetOptionsJson(nil)
		row.SetEtag(&rev)
		row.SetUpdatedAt(&now)
		return row
	}
	require.NoError(t, transport.writeBindingConfig(ctx, config(9, "recreated.db"), true))
	state(east, "draft", 10)
	err = transport.writeConnectorConfig(ctx, config(7, "stale.db"))
	require.True(t, errors.As(err, &conflict), "stale edit: %v", err)
	state(east, "draft", 10)
	var dsnAfter string
	require.NoError(t, db.QueryRowContext(ctx, "select dsn_template from connectors where scope_id=? and name='analytics'", east).Scan(&dsnAfter))
	require.Equal(t, "recreated.db", dsnAfter)
}
