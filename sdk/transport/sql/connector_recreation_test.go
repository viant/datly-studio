package sqltransport

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/datatest/connectorfixture"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/sdk/connectivity"
)

func TestConcurrentScopedConnectorRecreation(t *testing.T) {
	ctx, cancel := context.WithTimeout(sdk.WithPrincipal(t.Context(), sdk.Principal{Subject: "owner"}), 30*time.Second)
	defer cancel()
	var db *sql.DB
	const mysqlFixture = "STUDIO_CONNECTOR_RECREATION_MYSQL_DSN"
	mysql := os.Getenv(mysqlFixture) != ""
	if mysql {
		db = connectorfixture.ConnectorDB(ctx, t, mysqlFixture)
	} else {
		db = newImportFixtureDSN(t, "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)").db
	}
	east := namespaceaccess.ID("owner", "east")
	key, err := connectorkey.Local(east, "analytics")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,'owner','east','East','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", east)
	require.NoError(t, err)
	client := func() sdk.ConnectorService {
		c, err := sdk.NewClient(&Transport{DB: db, Authorizer: allowAuthorizer{}, Probe: connectivity.SQLProbe{}})
		require.NoError(t, err)
		return c.Connectors()
	}
	a, b := client(), client()
	path := filepath.Join(t.TempDir(), "data.db")
	data, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	require.NoError(t, data.PingContext(ctx))
	require.NoError(t, data.Close())
	input := sdk.CreateConnectorInput{Name: "analytics", Driver: "sqlite", DSNTemplate: path, Description: "original"}
	_, err = a.Create(ctx, input)
	require.NoError(t, err)
	global, err := a.Get(ctx, input.Name)
	require.NoError(t, err)
	input.ScopeID = &east
	draft, err := a.Create(ctx, input)
	require.NoError(t, err)
	probe, err := a.TestScoped(ctx, east, input.Name)
	require.NoError(t, err)
	require.Equal(t, "passed", probe.Status)
	original, err := a.ActivateScoped(ctx, east, input.Name, draft.ETag)
	require.NoError(t, err)
	require.NoError(t, a.DeleteScoped(ctx, east, input.Name, original.ETag))
	var archived int64
	require.NoError(t, db.QueryRowContext(ctx, "SELECT etag FROM connectors WHERE name=? AND deleted_at IS NOT NULL", key).Scan(&archived))
	var lock *sql.Tx
	if mysql {
		lock, err = db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer lock.Rollback()
		var id string
		require.NoError(t, lock.QueryRowContext(ctx, "SELECT name FROM connectors WHERE name=? FOR UPDATE", key).Scan(&id))
	}
	type result struct {
		c           *sdk.Connector
		err         error
		description string
	}
	out := make(chan result, 2)
	start := make(chan struct{})
	for i, api := range []sdk.ConnectorService{a, b} {
		in := input
		in.Description = fmt.Sprintf("candidate-%d", i)
		go func() {
			<-start
			c, err := api.Create(ctx, in)
			out <- result{c, err, in.Description}
		}()
	}
	close(start)
	if mysql {
		require.Eventually(t, func() bool {
			var count int
			err := db.QueryRowContext(ctx, "SELECT COUNT(DISTINCT w.REQUESTING_ENGINE_TRANSACTION_ID) FROM performance_schema.data_lock_waits w JOIN performance_schema.data_locks l ON l.ENGINE_LOCK_ID=w.REQUESTING_ENGINE_LOCK_ID WHERE l.OBJECT_SCHEMA=DATABASE() AND l.OBJECT_NAME='connectors'").Scan(&count)
			return err == nil && count == 2
		}, 5*time.Second, 10*time.Millisecond)
		require.NoError(t, lock.Commit())
	}
	var winner result
	conflicts := 0
	for range 2 {
		r := <-out
		if r.err != nil {
			var e *sdk.Error
			require.ErrorAs(t, r.err, &e)
			require.Equal(t, sdk.ErrorConflict, e.Code, "%+v underlying %v", e, e.Cause)
			conflicts++
		} else {
			winner = r
		}
	}
	require.Equal(t, 1, conflicts)
	require.NotNil(t, winner.c)
	require.Equal(t, archived+1, winner.c.ETag)
	fresh, err := a.GetScoped(ctx, east, input.Name)
	require.NoError(t, err)
	require.Equal(t, "draft", fresh.Status)
	require.Equal(t, winner.description, fresh.Description)
	require.Equal(t, winner.c.ETag, fresh.ETag)
	require.Empty(t, fresh.LastTestStatus)
	require.Nil(t, fresh.LastTestedAt)
	var e *sdk.Error
	for _, etag := range []int64{original.ETag, archived} {
		desc := "stale"
		_, err = a.UpdateScoped(ctx, east, input.Name, sdk.UpdateConnectorInput{ETag: etag, Description: &desc})
		require.ErrorAs(t, err, &e)
		require.Equal(t, sdk.ErrorConflict, e.Code)
		err = a.DeleteScoped(ctx, east, input.Name, etag)
		require.ErrorAs(t, err, &e)
		require.Equal(t, sdk.ErrorConflict, e.Code)
	}
	after, err := a.GetScoped(ctx, east, input.Name)
	require.NoError(t, err)
	require.Equal(t, fresh, after)
	_, err = a.ActivateScoped(ctx, east, input.Name, fresh.ETag)
	require.ErrorAs(t, err, &e)
	require.Equal(t, sdk.ErrorInvalidArgument, e.Code)
	probe, err = a.TestScoped(ctx, east, input.Name)
	require.NoError(t, err)
	require.Equal(t, "passed", probe.Status)
	active, err := a.ActivateScoped(ctx, east, input.Name, fresh.ETag)
	require.NoError(t, err)
	require.Equal(t, "active", active.Status)
	again, err := a.Get(ctx, input.Name)
	require.NoError(t, err)
	require.Equal(t, global, again)
}
