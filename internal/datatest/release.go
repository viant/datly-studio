package datatest

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"

	"github.com/viant/datly-studio/sdk/artifactrelease/nativeruntime"
	"github.com/viant/datly-studio/sdk/artifactrelease/nativestore"
	releasevalue "github.com/viant/datly-studio/sdk/artifactrelease/value"
)

// NativeReleaseStore uses the actual generated release components against the
// fixture-owned connector. It is test setup, not a compatibility store.
func NativeReleaseStore(t testing.TB, db *sql.DB, scope releasevalue.Scope, actor string) (*nativestore.Store, error) {
	return NativeReleaseStoreWithActor(t, db, scope, func(context.Context) (string, error) { return actor, nil })
}
func NativeReleaseStoreWithActor(t testing.TB, db *sql.DB, scope releasevalue.Scope, actor func(context.Context) (string, error)) (*nativestore.Store, error) {
	t.Helper()
	runtime, err := nativeruntime.New(t.Context(), db)
	if err != nil {
		return nil, err
	}
	return nativestore.New(runtime, scope, actor)
}

// Real managed source rows are required by native binding persistence. The
// fingerprints remain producer proof; this fixture supplies the referenced
// catalog identity so the persistence contract can enforce deletion integrity.
func SeedReleaseBindingReader(ctx context.Context, t testing.TB, db *sql.DB, versions ...int) {
	t.Helper()
	ns := strings.Repeat("d", 64)
	statements := []string{
		`INSERT INTO connectors(name,driver,owner_id,status,etag,created_at,updated_at) VALUES('binding','sqlite','actor','active',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`,
		`INSERT INTO namespaces(namespace_id,owner_id,name,title,status,etag,created_at,updated_at) VALUES('` + ns + `','actor','general','General','active',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`,
		`INSERT INTO components(id,namespace_id,namespace,slug,title,owner_id,status,default_connector_name,component_scope,component_name,last_version_no,etag,created_at,updated_at) VALUES('reader','` + ns + `','general','reader','Reader','actor','active','binding','fixture','reader',7,1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`,
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}

	for _, version := range versions {
		if _, err := db.ExecContext(ctx, `INSERT INTO component_versions(report_id,namespace_id,version_no,state,authoring_mode,component_spec_json,spec_format_version,spec_hash,type_manifest_json,compile_status,datly_version,compiler_version,source_revision,created_by,created_at) VALUES('reader','`+ns+`',?,'draft','dql','{}','studio.v1',?,'{}','pending','v1','studio.v1',1,'actor',CURRENT_TIMESTAMP)`, version, "fixture-"+strconv.Itoa(version)); err != nil {
			t.Fatal(err)
		}
	}
}
