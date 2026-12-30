package host

import (
	"context"
	"errors"
	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/e2e/handlers"
	"github.com/viant/datly-studio/internal/handlercontrol"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly/application"
	"github.com/viant/datly/mcp/server"
	"github.com/viant/datly/runtime/registry"
	release "github.com/viant/forge/backend/artifactrelease"
	"github.com/viant/mcp-protocol/schema"
	"sync/atomic"
	"testing"
	"time"
)

func TestLinkedHandlerPublications(t *testing.T) {
	ctx := t.Context()
	f, err := newScopedHost(t, map[string]string{"records": unscopedRecordsDQL}, map[string]authz.Policy{"records": {Mode: "public"}})
	require.NoError(t, err)
	s := f.service
	id := namespaceaccess.ID("owner", "general")
	_, err = s.studio.ExecContext(ctx, `INSERT INTO namespaces(namespace_id,owner_id,name,title,status,visibility,mcp_enabled,etag,created_at,updated_at) VALUES(?,'owner','general','General','active','public',TRUE,1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, id)
	require.NoError(t, err)
	s.config.NamespaceID = id
	var allowed atomic.Bool
	allowed.Store(true)
	pkg := HandlerPackage{
		Policy:  authz.NamedReference{Resource: authz.Resource{Tenant: scopeTestTenant, Kind: "policy", ID: "fixture-viewers", Version: "logical"}, Revision: 1},
		OwnerID: "owner", Namespace: "general", Package: handlers.Package, Revision: 1, Fingerprint: "fixture-v1",
		Authorize: func(ctx context.Context, policy authz.NamedReference, name, action string) error {
			if !allowed.Load() {
				return authz.ErrDenied
			}
			return ctx.Err()
		},
	}
	def, err := s.exactDefinition(ctx, "records", 1)
	require.NoError(t, err)
	pkg.Readers = map[string][]HandlerReader{"fixture.first": {{ComponentID: "records", Version: 1, SourceRevision: def.sourceRevision, SpecHash: def.specHash}}}
	pkg.Verify = func(ctx context.Context, name string, rs []*registry.RegisteredComponent) error {
		if name == "fixture.first" && (len(rs) != 1 || rs[0].OutputType == nil) {
			return errors.New("missing typed reader")
		}
		return ctx.Err()
	}
	bad := pkg
	bad.Revision = 2
	bad.Verify = func(context.Context, string, []*registry.RegisteredComponent) error {
		return errors.New("bad candidate")
	}
	wrongPin := pkg
	wrongPin.Revision = 3
	wrongPin.Readers = map[string][]HandlerReader{"fixture.first": {{ComponentID: "records", Version: 1, SourceRevision: def.sourceRevision + 1, SpecHash: def.specHash}}}
	_, err = s.discoverHandlers(ctx, []HandlerPackage{pkg, pkg})
	require.ErrorIs(t, err, release.ErrConflict)
	other := pkg
	other.Namespace = "another"
	_, err = s.discoverHandlers(ctx, []HandlerPackage{other})
	require.ErrorIs(t, err, release.ErrInvalid)
	var opened, closed atomic.Int32
	s.config.NamespaceBuildExtensions = map[string]NamespaceBuildExtension{id: func(ctx context.Context, build *application.Build) error {
		for _, component := range build.Components {
			if component.Handler == nil || component.Component.Key.Scope != handlers.Package {
				continue
			}
			opened.Add(1)
			previous := build.Shutdown
			build.Shutdown = func(ctx context.Context) error {
				closed.Add(1)
				if previous != nil {
					return previous(ctx)
				}
				return nil
			}
		}
		return nil
	}}
	s.config.CustomHandlers = map[string][]HandlerPackage{id: {pkg, bad, wrongPin}}
	require.NoError(t, s.initComponentTools(ctx))
	require.NoError(t, s.Reload(ctx, 0))
	source := &namespaceRuntimeSource{runtime: s}
	req := handlercontrol.Request{NamespaceID: id, OwnerID: "owner", Namespace: "general", Actor: "admin", Action: "list"}
	rows, err := source.ManageHandlers(ctx, req)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Len(t, rows[0].Revisions[0].Readers, 1)
	req.Name = "fixture.first"
	req.Action = "activate"
	req.Revision = 1
	rows, err = source.ManageHandlers(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 1, rows[0].ServingRevision)
	first := s.componentTools.active.handlers[req.Name]
	require.NotNil(t, first)
	require.EqualValues(t, 1, opened.Load())
	require.Zero(t, closed.Load())
	require.NoError(t, s.componentTools.active.AuthorizeCatalogTool(ctx, req.Name, "discover"))
	allowed.Store(false)
	require.ErrorIs(t, s.componentTools.active.AuthorizeCatalogTool(ctx, req.Name, "discover"), authz.ErrDenied)
	entry, found := s.componentTools.active.Registry().ToolRegistry.Get(req.Name)
	require.True(t, found)
	call := &schema.CallToolRequest{Params: schema.CallToolRequestParams{Name: req.Name, Arguments: map[string]any{}}}
	denied, rpcErr := entry.Handler(ctx, call)
	require.True(t, rpcErr != nil || denied != nil && denied.IsError != nil && *denied.IsError, "direct access honored a revoked policy")
	allowed.Store(true)
	accepted, rpcErr := entry.Handler(ctx, call)
	require.Nil(t, rpcErr)
	require.NotNil(t, accepted)
	require.True(t, accepted.IsError == nil || !*accepted.IsError)
	// The second process reads the exact active bundle on cold start, then
	// receives changes via the namespace background reconciliation path.
	second, err := New(ctx, s.config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, second.Close(context.Background())) })
	require.NoError(t, second.Reload(ctx, 0))
	peer := &namespaceRuntimeSource{runtime: second}
	syncRequest := req
	syncRequest.Actor = ""
	syncRequest.Action = "sync"
	syncPeer := func() {
		t.Helper()
		_, e := peer.ManageHandlers(ctx, syncRequest)
		require.NoError(t, e)
	}
	remote := second.componentTools.active.handlers[req.Name]
	require.NotNil(t, remote)
	syncPeer()
	require.Same(t, remote, second.componentTools.active.handlers[req.Name])
	_, err = source.ManageHandlers(ctx, req)
	require.ErrorIs(t, err, release.ErrConflict)
	req.Expected = 1
	req.Revision = 2
	_, err = source.ManageHandlers(ctx, req)
	require.ErrorContains(t, err, "bad candidate")
	require.EqualValues(t, 1, closed.Load(), "failed candidate released exactly once")
	req.Revision = 3
	_, err = source.ManageHandlers(ctx, req)
	require.ErrorIs(t, err, release.ErrConflict)
	require.Same(t, first, s.componentTools.active.handlers[req.Name])
	req.Action = "list"
	rows, err = source.ManageHandlers(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 1, rows[0].ServingRevision)
	require.EqualValues(t, 1, rows[0].ActiveRevision)
	req.Action = "deactivate"
	req.Revision = 0
	pinned, _, err := first.manager.PinOwned(ctx)
	require.NoError(t, err)
	defer server.Release(pinned)
	finished := make(chan error, 1)
	go func(r handlercontrol.Request) { _, e := source.ManageHandlers(ctx, r); finished <- e }(req)
	require.Eventually(t, func() bool {
		s.componentTools.mu.RLock()
		defer s.componentTools.mu.RUnlock()
		return s.componentTools.active.handlers[req.Name] == nil
	}, 3*time.Second, 10*time.Millisecond)
	// The admitted call can finish and a new one cannot pin the retired handler.
	_, _, e := first.manager.PinOwned(pinned)
	require.NoError(t, e)
	require.EqualValues(t, 1, closed.Load(), "admitted call still owns the retiring generation")
	server.Release(pinned)
	require.NoError(t, <-finished)
	require.EqualValues(t, 2, closed.Load())
	syncPeer()
	require.Empty(t, second.componentTools.active.handlers)
	require.Equal(t, opened.Load(), closed.Load(), "both peers retired their connections")
	_, found = s.componentTools.active.Registry().ToolRegistry.Get(req.Name)
	require.False(t, found)

	req.Action = "rollback"
	req.Revision = 1
	req.Expected = 2
	rows, err = source.ManageHandlers(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 1, rows[0].ServingRevision)
	syncPeer()
	require.NotNil(t, second.componentTools.active.handlers[req.Name])
}
