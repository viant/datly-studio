package artifactrelease_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/schema"
	release "github.com/viant/datly-studio/sdk/artifactrelease"
	"github.com/viant/datly-studio/sdk/artifactrelease/nativeruntime"
	"github.com/viant/datly/exec"
	"github.com/viant/forge/backend/artifactcohort"
	contract "github.com/viant/forge/backend/artifactrelease"
	identity "github.com/viant/forge/backend/resource"
	_ "modernc.org/sqlite"
)

type countReleaseQueries struct {
	exec.ComponentInvoker
	calls int
}

func (c *countReleaseQueries) InvokeComponent(ctx context.Context, in exec.ComponentRequest) (any, error) {
	c.calls++
	return c.ComponentInvoker.InvokeComponent(ctx, in)
}

func TestComponentReleaseSource(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	require.NoError(t, schema.ApplySQLite(ctx, db, "studio"))
	datatest.SeedReleaseBindingReader(ctx, t, db, 1, 2, 3, 4, 5, 6)
	_, err = db.ExecContext(ctx, `UPDATE component_versions SET state='published',compile_status='valid',authored_dql='private source' WHERE version_no<=5`)
	require.NoError(t, err)
	runtime, err := nativeruntime.New(ctx, db)
	require.NoError(t, err)
	checks := &countReleaseQueries{ComponentInvoker: runtime}
	source := release.ComponentSource{Invoker: checks, Namespace: "general", NamespaceID: strings.Repeat("d", 64)}
	candidates, err := source.Candidates(ctx)
	require.NoError(t, err)
	require.Len(t, candidates, 5)
	refs := make([]artifactcohort.RootRef, 5)
	for _, c := range candidates {
		require.Equal(t, "component://general/reader", c.Root.URI)
		require.Equal(t, "component", c.Root.Kind)
		require.Equal(t, "Reader", c.Title)
		refs[c.Root.Version-1] = c.Root
	}
	got, err := source.Prepare(ctx, refs)
	require.NoError(t, err)
	require.Equal(t, 2, checks.calls)
	for j, a := range got {
		require.Equal(t, refs[j], a.Root)
		require.NotContains(t, string(a.Payload), "private source")
		require.NotContains(t, string(a.Payload), "actor")
	}
	uri, err := identity.ParseResourceURI(refs[3].URI)
	require.NoError(t, err)
	exact, err := source.ExactCandidate(ctx, uri, 4)
	require.NoError(t, err)
	require.Equal(t, 3, checks.calls, "a targeted revision needs one scoped invocation")
	require.Equal(t, refs[3], exact.Root)
	require.Equal(t, "actor", exact.RevisionAuthor)
	require.EqualValues(t, 1, exact.SourceRevision)
	_, err = source.ExactCandidate(ctx, uri, 6)
	require.ErrorIs(t, err, artifactcohort.ErrDenied, "an unvalidated revision must not be offered")
	before := checks.calls
	other := source
	other.Namespace = "elsewhere"
	_, err = other.Prepare(ctx, refs)
	require.ErrorIs(t, err, contract.ErrInvalid)
	require.Equal(t, before, checks.calls)
	other = source
	other.NamespaceID = strings.Repeat("e", 64)
	rows, err := other.Candidates(ctx)
	require.NoError(t, err)
	require.Empty(t, rows)
	_, err = db.ExecContext(ctx, `UPDATE component_versions SET source_revision=2 WHERE version_no=3`)
	require.NoError(t, err)
	_, err = source.Prepare(ctx, refs[2:3])
	require.ErrorIs(t, err, contract.ErrConflict)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = source.Candidates(canceled)
	require.ErrorIs(t, err, context.Canceled)
}
