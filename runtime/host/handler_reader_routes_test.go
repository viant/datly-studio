package host

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/e2e/handlers/reader"
	"github.com/viant/datly-studio/internal/handlercontrol"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/studio/predicatecatalog"
	"github.com/viant/datly/application"
	"github.com/viant/datly/exec"
	"github.com/viant/datly/runtime/handler/provider"
	"github.com/viant/datly/runtime/registry"
	"github.com/viant/datly/spec"
	"github.com/viant/mcp-protocol/schema"
	"github.com/viant/x"
)

func TestHandlerFollowsNamespaceReaderPublication(t *testing.T) {
	ctx := t.Context()
	f, err := newScopedHost(t, map[string]string{"records": unscopedRecordsDQL}, map[string]authz.Policy{"records": {Mode: "public"}})
	require.NoError(t, err)
	s := f.service
	id := namespaceaccess.ID("owner", "general")
	_, err = s.studio.ExecContext(ctx, `INSERT INTO namespaces(namespace_id,owner_id,name,title,status,visibility,mcp_enabled,etag,created_at,updated_at) VALUES(?,'owner','general','General','active','public',TRUE,1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, id)
	require.NoError(t, err)
	s.config.NamespaceID = id
	typ := reflect.TypeFor[reader.RecordsOutput]()
	s.config.PredicatePackages = append(s.config.PredicatePackages, predicatecatalog.Package{Path: typ.PkgPath(), Types: []reflect.Type{typ}, AuthorizationTypes: []string{}})
	var child exec.ComponentTarget
	pkg := HandlerPackage{OwnerID: "owner", Namespace: "general", Package: reader.Package, Revision: 1, Fingerprint: "reader-route-v1",
		Policy:       authz.NamedReference{Resource: authz.Resource{Tenant: scopeTestTenant, Kind: "policy", ID: "fixture-viewers", Version: "logical"}, Revision: 1},
		ReaderRoutes: map[string][]HandlerReaderRoute{"fixture.read": {{Path: "/records", OutputType: x.NewType(typ).Key()}}},
		Authorize:    func(ctx context.Context, _ authz.NamedReference, _, _ string) error { return ctx.Err() },
		Verify: func(ctx context.Context, _ string, rs []*registry.RegisteredComponent) error {
			require.Len(t, rs, 1)
			require.Equal(t, typ, rs[0].OutputType)
			child = exec.ComponentTarget{Component: rs[0].Component.Key, Route: spec.RouteRef{Method: "GET", Path: "/records"}}
			return ctx.Err()
		}}
	s.config.NamespaceBuildExtensions = map[string]NamespaceBuildExtension{id: func(ctx context.Context, build *application.Build) error {
		var parent *registry.RegisteredComponent
		for _, c := range build.Components {
			if c.Component.Key.Scope == reader.Package {
				parent = c
			}
			for _, route := range c.Component.Routes {
				if route.Method == "GET" && route.Path == "/records" {
					child = exec.ComponentTarget{Component: c.Component.Key, Route: spec.RouteRef{Method: "GET", Path: "/records"}}
				}
			}
		}
		if parent != nil {
			parent.Providers = append(parent.Providers, provider.Static(reader.ReaderTarget, child))
		}
		return ctx.Err()
	}}
	s.config.CustomHandlers = map[string][]HandlerPackage{id: {pkg}}
	require.NoError(t, s.initComponentTools(ctx))
	require.NoError(t, s.Reload(ctx, 0))
	source := &namespaceRuntimeSource{runtime: s}
	req := handlercontrol.Request{NamespaceID: id, OwnerID: "owner", Namespace: "general", Actor: "admin", Action: "activate", Name: "fixture.read", Revision: 1}
	rows, err := source.ManageHandlers(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 1, rows[0].ServingRevision)
	require.Equal(t, 1, rows[0].ServingReaders[0].Version)
	before := s.componentTools.active.handlers[req.Name]
	read := func(host *Service) int {
		t.Helper()
		entry, found := host.componentTools.active.Registry().ToolRegistry.Get(req.Name)
		require.True(t, found)
		result, rpc := entry.Handler(ctx, &schema.CallToolRequest{Params: schema.CallToolRequestParams{Name: req.Name, Arguments: map[string]any{}}})
		require.Nil(t, rpc)
		require.NotNil(t, result)
		require.True(t, result.IsError == nil || !*result.IsError, "%v", result.Content)
		wire, err := json.Marshal(result.StructuredContent)
		require.NoError(t, err)
		var response reader.Output
		require.NoError(t, json.Unmarshal(wire, &response))
		return response.Count
	}
	require.Equal(t, 4, read(s))
	require.NoError(t, s.Reload(ctx, 0))
	require.Same(t, before, s.componentTools.active.handlers[req.Name], "unchanged dependency must retain its generation")
	stage := func(v int, dql string) {
		t.Helper()
		_, err := s.studio.ExecContext(ctx, `INSERT INTO component_versions(report_id,version_no,state,authoring_mode,authored_dql,generated_dql,component_spec_json,spec_format_version,spec_hash,type_manifest_json,compile_status,datly_version,compiler_version,source_revision,created_by,created_at)
SELECT report_id,?,'published',authoring_mode,?,?,component_spec_json,spec_format_version,?,type_manifest_json,compile_status,datly_version,compiler_version,?,created_by,created_at FROM component_versions WHERE report_id='records' AND version_no=1`, v, dql, dql, "fixture-hash-"+strconv.Itoa(v), v)
		require.NoError(t, err)
		_, err = s.studio.ExecContext(ctx, `INSERT INTO runtime_generations(namespace_id,generation_no,source_revision,status,report_count,build_manifest_json,requested_by,requested_at) VALUES(?,?,?,'building',1,'{}','owner',CURRENT_TIMESTAMP)`, id, v, "test-generation-"+strconv.Itoa(v))
		require.NoError(t, err)
		_, err = s.studio.ExecContext(ctx, `UPDATE component_publications SET desired_version_no=?,desired_generation=?,publication_status='pending' WHERE report_id='records'`, v, v)
		require.NoError(t, err)
	}
	v2 := strings.Replace(unscopedRecordsDQL, "ORDER BY t.id", "WHERE t.id=1 ORDER BY t.id", 1)
	stage(2, v2)
	require.Equal(t, 4, read(s), "draft must not change calls")
	require.NoError(t, s.Reload(ctx, 2))
	require.Equal(t, 1, read(s))
	second := s.componentTools.active.handlers[req.Name]
	require.NotSame(t, before, second)
	_, err = s.studio.ExecContext(ctx, `UPDATE component_publications SET active_version_no=2,active_generation=2,publication_status='active' WHERE report_id='records'`)
	require.NoError(t, err)
	req.Action = "list"
	rows, err = source.ManageHandlers(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 1, rows[0].ServingRevision)
	require.Equal(t, 2, rows[0].ServingReaders[0].Version)
	require.Equal(t, "fixture-hash-2", rows[0].ServingReaders[0].SpecHash)
	stage(3, strings.Replace(v2, "t.name FROM", "t.name AS caption FROM", 1))
	require.ErrorContains(t, s.Reload(ctx, 3), "response schema")
	require.Same(t, second, s.componentTools.active.handlers[req.Name])
	require.Equal(t, 1, read(s))
	peer, err := New(ctx, s.config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, peer.Close(context.Background())) })
	require.NoError(t, peer.Reload(ctx, 0))
	require.Equal(t, 1, read(peer))

	// An explicit unpublication revokes the reader and its dependent tool.
	_, err = s.studio.ExecContext(ctx, `UPDATE component_publications SET desired_version_no=NULL,desired_generation=3,publication_status='unpublishing' WHERE report_id='records'`)
	require.NoError(t, err)
	require.NoError(t, s.Reload(ctx, 3))
	_, visible := s.componentTools.active.Registry().ToolRegistry.Get(req.Name)
	require.False(t, visible)
	rows, err = source.ManageHandlers(ctx, req)
	require.NoError(t, err)
	require.Zero(t, rows[0].ServingRevision)
	require.EqualValues(t, 1, rows[0].ActiveRevision)
}
