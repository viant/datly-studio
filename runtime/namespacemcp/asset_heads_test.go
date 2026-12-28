package namespacemcp

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/internal/namespaceaccess"
)

type indexedListener struct {
	generationHTTP
	active AssetHeads
	checks int
}

func (l *indexedListener) MatchesPublishedAssets(heads AssetHeads) bool {
	l.checks++
	return l.active.Matches(heads)
}

func TestAssetCheckUsesScopedRevisionsAndSkipsWarmTicks(t *testing.T) {
	ctx := t.Context()
	db := datatest.OpenSQLite(t, "namespace_changes", "studio")
	id := namespaceaccess.ID("owner", "docs")
	other := namespaceaccess.ID("owner", "unused")
	for _, row := range []struct {
		id, name string
		enabled  bool
	}{{id, "docs", true}, {other, "unused", false}} {
		_, err := db.ExecContext(ctx, `INSERT INTO namespaces(namespace_id,owner_id,name,title,status,mcp_enabled,etag,created_at,updated_at) VALUES(?,'owner',?,?,'active',?,1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, row.id, row.name, row.name, row.enabled)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO namespace_skills(namespace_id,skill_id,name,title,description,latest_revision,published_revision,status,etag,created_at,created_by,updated_at,updated_by) VALUES(?,'guide','guide','Title','Description',2,1,'active',2,CURRENT_TIMESTAMP,'owner',CURRENT_TIMESTAMP,'owner')`, row.id)
		require.NoError(t, err)
	}
	l := &indexedListener{}
	m, err := NewHTTP(func(context.Context, Endpoint) (http.Handler, error) { return l, nil })
	require.NoError(t, err)
	defer m.Close(ctx)
	r, err := NewReconciler(m, SQLDefinitions{DB: db}, nil, 0)
	require.NoError(t, err)
	defer r.Close(ctx)
	require.Equal(t, 5*time.Minute, r.assetInterval)
	_, err = r.Apply(ctx)
	require.NoError(t, err)
	heads, err := r.publishedAssetHeads(ctx, []string{id})
	require.NoError(t, err)
	require.Len(t, heads, 1)
	require.Equal(t, map[string]int{"guide": 1}, heads[id].Skills)
	l.active = heads[id]
	before := r.nextAssetCheck
	for i := 0; i < 3; i++ {
		_, err = r.Apply(ctx)
		require.NoError(t, err)
	}
	require.Zero(t, l.checks)
	require.Equal(t, before, r.nextAssetCheck)
	r.nextAssetCheck = time.Time{}
	_, err = r.Apply(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, l.checks)
	// Different selected revisions can have identical wall-clock timestamps.
	_, err = db.ExecContext(ctx, `UPDATE namespace_skills SET published_revision=2 WHERE namespace_id=?`, id)
	require.NoError(t, err)
	attempts := 0
	failed := fmt.Errorf("fixture build failed")
	l.reload = func(ctx context.Context, generation int64) error {
		attempts++
		if attempts == 1 {
			return failed
		}
		l.active.Skills = map[string]int{"guide": 2}
		return nil
	}
	r.nextAssetCheck = time.Time{}
	_, err = r.Apply(ctx)
	require.ErrorIs(t, err, failed)
	require.Equal(t, 1, l.active.Skills["guide"])
	r.nextAssetCheck = time.Time{}
	_, err = r.Apply(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, l.active.Skills["guide"])
	r.nextAssetCheck = time.Time{}
	_, err = r.Apply(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	// Drop the metadata source to prove other ticks never read it. A failed
	// refresh must not be treated as a successful empty publication.
	_, err = db.ExecContext(ctx, `ALTER TABLE namespace_skills RENAME TO unavailable_skills`)
	require.NoError(t, err)
	_, err = r.Apply(ctx)
	require.NoError(t, err)
	r.nextAssetCheck = time.Time{}
	_, err = r.Apply(ctx)
	require.Error(t, err)
	require.Equal(t, 2, attempts)
	require.Equal(t, 2, l.active.Skills["guide"])
}
