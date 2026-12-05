package host

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/datatest/connectorfixture"
	"github.com/viant/datly-studio/internal/namespaceaccess"
)

func TestScopedPublishedDefinitionRouting(t *testing.T) {
	ctx := t.Context()
	db := connectorfixture.ConnectorDB(ctx, t, "STUDIO_PUBLISHED_ROUTING_MYSQL_DSN")
	seed := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	eastKey, err := connectorkey.Local(namespaceaccess.ID("owner", "east"), "analytics")
	require.NoError(t, err)
	for _, binding := range []struct{ name, dsn string }{{"analytics", "global-destination"}, {eastKey, "east-destination"}} {
		seed(`INSERT INTO connectors(name,driver,dsn_template,owner_id,status,created_at,updated_at)
            VALUES(?,'sqlite',?,'owner','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, binding.name, binding.dsn)
	}
	namespaces := []string{"east", "west"}
	for i, name := range namespaces {
		ns := namespaceaccess.ID("owner", name)
		active := int64(i*2 + 1)
		seed(`INSERT INTO namespaces(namespace_id,name,owner_id,title,status,created_at,updated_at)
            VALUES(?,?,'owner',?,'active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, ns, name, name)
		seed(`INSERT INTO components(id,namespace_id,namespace,slug,title,owner_id,status,default_connector_name,component_scope,component_name,created_at,updated_at)
            VALUES(?,?,?,?,?,'owner','active','analytics','readers',?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, name, ns, name, name, name, name)
		for i, status := range []string{"active", "building"} {
			version := i + 1
			seed(`INSERT INTO runtime_generations(namespace_id,generation_no,source_revision,status,report_count,build_manifest_json,requested_by,requested_at)
                VALUES(?,?,?,?,1,'{}','owner',CURRENT_TIMESTAMP)`, ns, active+int64(i), name+status, status)
			seed(`INSERT INTO component_versions(namespace_id,report_id,version_no,state,authoring_mode,authored_dql,component_spec_json,spec_format_version,spec_hash,type_manifest_json,compile_status,datly_version,compiler_version,created_by,created_at)
                VALUES(?,?,?,'published','dql','SELECT 1','{}','1',?,'{}','valid','fixture','fixture','owner',CURRENT_TIMESTAMP)`, ns, name, version, status)
		}
		seed(`INSERT INTO component_publications(namespace_id,report_id,active_version_no,desired_version_no,active_generation,desired_generation,publication_status,spec_hash,published_by,published_at)
            VALUES(?,?,1,2,?,?,'pending','fixture','owner',CURRENT_TIMESTAMP)`, ns, name, active, active+1)
	}
	store, err := newPublishedDefinitionStore(db)
	require.NoError(t, err)
	defer store.Close(ctx)
	exact, err := newExactDefinitionReader(db)
	require.NoError(t, err)
	defer exact.runtime.Shutdown(ctx)

	for _, tc := range []struct{ form, key, status string }{
		{"logical", "analytics", "active"},
		{"logical", "analytics", "disabled"},
		{"encoded", eastKey, "active"},
		{"encoded", eastKey, "disabled"},
	} {
		seed("UPDATE components SET default_connector_name=? WHERE id='east'", tc.key)
		seed("UPDATE connectors SET status=? WHERE name=?", tc.status, eastKey)
		for i, name := range namespaces {
			t.Run(tc.form+"/"+tc.status+"/"+name, func(t *testing.T) {
				ns := namespaceaccess.ID("owner", name)
				candidate := int64(i*2 + 2)
				blocked := tc.status == "disabled" && name == "east"
				check := func(row definition, version int) {
					t.Helper()
					require.Equal(t, name, row.reportID)
					require.Equal(t, ns, row.namespaceID)
					require.Equal(t, version, row.versionNo)
					require.Equal(t, "analytics", row.connector)
					destination := "global-destination"
					if name == "east" {
						destination = "east-destination"
					}
					require.Equal(t, destination, row.dsn)
				}
				for i, generation := range []*int64{nil, &candidate} {
					rows, err := store.Definitions(ctx, generation, ns)
					require.NoError(t, err)
					if blocked {
						require.Empty(t, rows)
						continue
					}
					require.Len(t, rows, 1)
					check(rows[0], i+1)
				}
				row, err := exact.read(ctx, name, 2, ns)
				if blocked {
					require.ErrorIs(t, err, sql.ErrNoRows)
					return
				}
				require.NoError(t, err)
				check(row, 2)
			})
		}
	}
}
