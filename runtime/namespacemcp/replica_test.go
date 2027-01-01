package namespacemcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/datatest"
	nschange "github.com/viant/datly-studio/studio/namespaces/change"
)

func TestReplicaNamespaceRefresh(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprint("shared=", shared), func(t *testing.T) { testReplicaRefresh(t, shared) })
	}
}

func testReplicaRefresh(t *testing.T, shared bool) {
	ctx := t.Context()
	db := datatest.OpenSQLite(t, "replica_changes", "studio")
	id := strings.Repeat("a", 64)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	exec("ALTER TABLE namespaces ADD COLUMN row_id INTEGER")
	insert := func(n int) {
		exec("INSERT INTO namespaces(namespace_id,owner_id,name,title,status,mcp_enabled,etag,created_at,updated_at,row_id) VALUES(?,'owner','one','One','active',true,1,'2026-01-01 00:00:00','2026-01-01 00:00:00',?)", id, n)
	}
	insert(1)
	var handlers []*generationHTTP
	factory := func(context.Context, Endpoint) (http.Handler, error) {
		h := &generationHTTP{}
		h.generation.Store(int64(len(handlers) + 1))
		handlers = append(handlers, h)
		return h, nil
	}
	var m *Manager
	var err error
	if shared {
		m, err = NewSharedHTTP(factory, "127.0.0.1:0")
	} else {
		m, err = NewHTTP(factory)
	}
	require.NoError(t, err)
	defer m.Close(ctx)
	idx := &DefinitionIndex{}
	r := &Reconciler{Definitions: SQLDefinitions{DB: db}, Manager: m, Index: idx}
	poll := func() {
		t.Helper()
		_, err := r.Apply(ctx)
		require.NoError(t, err)
	}
	poll()
	calls := 0
	failure := errors.New("refresh failed")
	ctx = nschange.WithObserver(ctx, nschange.ObserverFunc(func(ctx context.Context, ids []nschange.Identity) error {
		require.Len(t, ids, 1)
		require.Equal(t, id, ids[0].NamespaceID)
		calls++
		if calls == 1 {
			return failure
		}
		return nil
	}))
	exec("UPDATE namespaces SET etag=2,allowed_roles_json='[\"member\"]'")
	_, err = r.Apply(ctx)
	require.ErrorIs(t, err, failure)
	require.EqualValues(t, 1, handlers[0].closed.Load())
	_, running := m.Get(id)
	require.False(t, running)
	poll()
	poll()
	require.Equal(t, 2, calls)
	def, ok := idx.Lookup(id)
	require.True(t, ok)
	require.Equal(t, []string{"member"}, def.AllowedRoles)
	exec("UPDATE namespaces SET etag=1,allowed_roles_json='[]'")
	poll()
	require.Len(t, handlers, 2)
	require.Zero(t, handlers[1].closed.Load())
	exec("DELETE FROM namespaces")
	insert(2)
	// A local catalog refresh may have already installed a newer directory.
	// That cannot stand in for reconciling the actual running handlers.
	fresh, err := r.Definitions.Load(ctx)
	require.NoError(t, err)
	idx.Replace(fresh)
	poll()
	require.EqualValues(t, 1, handlers[1].closed.Load())
	require.Len(t, handlers, 3)
	endpoint, running := m.Get(id)
	require.True(t, running)
	require.Equal(t, "3", generationBody(t, endpoint))
	require.Equal(t, 4, calls)
	exec("DELETE FROM namespaces")
	poll()
	poll()
	require.EqualValues(t, 1, handlers[2].closed.Load())
	require.Equal(t, 5, calls)
	_, ok = idx.Lookup(id)
	require.False(t, ok)
}
