package host

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly/exec"
	"github.com/viant/datly/spec"
)

func newPublishedLocalDefaults(t *testing.T) *Service {
	t.Helper()
	ctx := t.Context()
	reports := map[string]string{}
	policies := map[string]authz.Policy{}
	for _, id := range []string{"east", "west"} {
		reports[id] = strings.ReplaceAll(unscopedRecordsDQL, "records", id)
		policies[id] = authz.Policy{Mode: "public"}
	}
	f, err := newScopedHost(t, reports, policies)
	require.NoError(t, err)
	s := f.service
	for _, id := range []string{"east", "west"} {
		ns := namespaceaccess.ID("owner", id)
		key, err := connectorkey.Local(ns, "my_db")
		require.NoError(t, err)
		insertMarkerConnector(t, s.studio, key, id+"-marker")
		_, err = s.studio.ExecContext(ctx, "INSERT INTO namespaces(namespace_id,name,owner_id,title,status,created_at,updated_at) VALUES(?,?,'owner',?,'active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", ns, id, id)
		require.NoError(t, err)
		_, err = s.studio.ExecContext(ctx, "UPDATE components SET namespace_id=?,namespace=?,default_connector_name=? WHERE id=?", ns, id, key, id)
		require.NoError(t, err)
		dql := strings.Replace(reports[id], "#setting($_ = $connector('source'))", "", 1)
		_, err = s.studio.ExecContext(ctx, "UPDATE component_versions SET namespace_id=?,authored_dql=?,generated_dql=? WHERE report_id=?", ns, dql, dql, id)
		require.NoError(t, err)
		_, err = s.studio.ExecContext(ctx, "UPDATE component_publications SET namespace_id=? WHERE report_id=?", ns, id)
		require.NoError(t, err)
	}
	return s
}

func insertMarkerConnector(t *testing.T, studio *sql.DB, key, marker string) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "source.db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "CREATE TABLE tasks(id INTEGER PRIMARY KEY,name TEXT); INSERT INTO tasks VALUES(1,?)", marker)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	_, err = studio.ExecContext(ctx, "INSERT INTO connectors(name,driver,dsn_template,owner_id,status,created_at,updated_at) VALUES(?,'sqlite',?,'owner','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", key, path)
	require.NoError(t, err)
}

func TestPublishedLocalDefaultReload(t *testing.T) {
	ctx := t.Context()
	s := newPublishedLocalDefaults(t)
	invoke := func(id string) (string, error) {
		v, err := s.manager.InvokeComponent(ctx, exec.ComponentRequest{Target: exec.ComponentTarget{Component: spec.Key{Kind: spec.KindComponent, Scope: "example.com/runtime/" + id, Name: id}, Route: spec.RouteRef{Method: "GET", Path: "/" + id}}})
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(v)
		return string(data), err
	}
	for _, stage := range []string{"local only", "global added", "east disabled"} {
		t.Run(stage, func(t *testing.T) {
			switch stage {
			case "global added":
				insertMarkerConnector(t, s.studio, "my_db", "global-marker")
			case "east disabled":
				key, err := connectorkey.Local(namespaceaccess.ID("owner", "east"), "my_db")
				require.NoError(t, err)
				_, err = s.studio.ExecContext(ctx, "UPDATE connectors SET status='disabled',etag=etag+1 WHERE name=?", key)
				require.NoError(t, err)
			}
			require.NoError(t, s.Reload(ctx, 0))
			for _, id := range []string{"east", "west"} {
				rows, err := invoke(id)
				exact, lookupErr := s.exactDefinition(ctx, id, 1)
				if stage == "east disabled" && id == "east" {
					require.ErrorContains(t, err, "registered component not found")
					require.ErrorIs(t, lookupErr, sql.ErrNoRows)
					continue
				}
				require.NoError(t, err)
				require.Contains(t, rows, id+"-marker")
				require.NotContains(t, rows, "global-marker")
				require.NoError(t, lookupErr)
				require.Equal(t, "my_db", exact.connector)
			}
		})
	}
}
