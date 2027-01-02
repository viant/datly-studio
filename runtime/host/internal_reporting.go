package host

import (
	"context"
	"errors"
	"fmt"
	"github.com/viant/datly-studio/runtime/namespacemcp"
	"sort"
	"strconv"
	"strings"

	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/predicatepolicy"
	"github.com/viant/datly-studio/internal/settingstore"
	"github.com/viant/datly-studio/runtime/reporting"
	studiors "github.com/viant/datly-studio/runtime/resources"
	release "github.com/viant/datly-studio/sdk/artifactrelease"
	"github.com/viant/datly-studio/studio/settings"
	"github.com/viant/datly/application"
	"github.com/viant/datly/mcp"
	server "github.com/viant/datly/mcp/server"
	"github.com/viant/datly/runtime/registry"
	"github.com/viant/datly/spec"
	"github.com/viant/forge/backend/artifactcohort"
	contract "github.com/viant/forge/backend/artifactrelease"
	"github.com/viant/jsonrpc"
	"github.com/viant/mcp-protocol/schema"
	protocol "github.com/viant/mcp-protocol/server"
)

// Only an explicitly marked, source-owned native reader can enter the private
// catalog. Generated companions and host extensions are never considered.
type reportBuild struct {
	publishedReaders map[string]definition
	componentHeads   map[string]namespacemcp.ComponentHead
	namespaceETag    int64
	stagedHandlers   map[string]*activeHandler
	namespace        string
	config           settings.Reporting
	sources          map[string]string
	readers          []*registry.RegisteredComponent
	private          *mcp.Service
}

func (b *reportBuild) capture(d definition, r *registry.RegisteredComponent, _ *studiors.Loaded) error {
	if r == nil || r.Component == nil || r.Component.Settings == nil || r.Reader == nil || r.Handler != nil {
		return nil
	}
	c := r.Component
	id, marked := c.Settings.Const["StudioReportID"]
	if !marked {
		return nil
	}
	if id == "" || len(id) > 128 || strings.TrimSpace(id) != id || strings.ContainsAny(id, " /?#\\") || c.RootView == nil || requireReaderOnlyContract(c) != nil || len(c.Routes) != 1 {
		return fmt.Errorf("StudioReportID requires a single internal reader and a valid report ID")
	}
	route := c.Routes[0]
	if route == nil || !route.Internal || len(route.MCP) != 0 || (route.Method != "GET" && route.Method != "POST") {
		return fmt.Errorf("report %q requires an internal reader without direct exposure", id)
	}
	if err := predicatepolicy.ValidateInternalComponents(c, &settings.Namespace{Security: &settings.Security{RequireInternalComponents: true}}); err != nil {
		return err
	}
	if b.sources == nil {
		b.sources = map[string]string{}
	}
	if _, ok := b.sources[id]; ok {
		return fmt.Errorf("duplicate report ID %q: %w", id, contract.ErrConflict)
	}
	b.sources[id] = d.reportID
	// Prepare a detached MCP plan using Datly's own schema, input binding,
	// output projections and error transport. Never change a published route.
	clone := *r
	clone.Component = c.Clone()
	clone.Component.Settings.MCPFolders = nil
	clone.Component.Routes[0].MCP = []*spec.MCPExposure{{Kind: spec.MCPExposureTool, Name: "report_" + id, Description: c.Description}}
	b.readers = append(b.readers, &clone)
	return nil
}
func (b *reportBuild) prepare(ctx context.Context, manager *application.Manager, build *application.Build) error {
	if len(b.readers) == 0 || !b.config.Enabled || (b.config.Handler != "" && b.config.Handler != reporting.TypeName(reporting.DefaultHandler{})) {
		b.readers = nil
		return nil
	}
	// The native compiler resolves dependency contracts against this generation.
	// Retain dependencies, stripping their transport declarations from the copy.
	keys := make(map[spec.Key]bool, len(b.readers))
	for _, reader := range b.readers {
		keys[reader.Component.Key] = true
	}
	for _, source := range build.Components {
		if keys[source.Component.Key] {
			continue
		}
		c := *source
		c.Component = source.Component.Clone()
		if c.Component.Settings != nil {
			c.Component.Settings.MCPFolders = nil
		}
		for _, route := range c.Component.Routes {
			route.MCP = nil
			route.Internal = true
		}
		b.readers = append(b.readers, &c)
	}
	cfg := mcp.Config{Components: b.readers, Invoker: manager, Resources: build.Resources, AuthorizeTool: build.MCP.AuthorizeTool, AuthorizeCatalogTool: build.MCP.AuthorizeCatalogTool, StrictArguments: build.MCP.StrictArguments}
	var err error
	b.private, err = cfg.Compile(ctx)
	b.readers = nil
	return err
}

// Read settings at most once per namespace in a compilation, including the
// case where the only readers are versioned release roots.
func (s *Service) reportingSettings(ctx context.Context, defs []definition, b *reportBuild) error {
	var owner, name string
	if len(defs) > 0 {
		owner, name = defs[0].owner, defs[0].namespace
	} else if s.config.namespaceDefinitions != nil {
		if row, ok := s.config.namespaceDefinitions.Lookup(s.config.NamespaceID); ok {
			owner, name = row.OwnerID, row.Name
		}
	}
	if name == "" || owner == "" {
		return nil
	}
	// The native reader and namespace definition index already resolve the
	// persisted namespace ID. Older deployments may use opaque IDs.
	if len(defs) > 0 && defs[0].namespaceID != "" && defs[0].namespaceID != s.config.NamespaceID {
		return fmt.Errorf("namespace reporting identity mismatch")
	}
	b.namespace = name
	policy, err := settingstore.Read(ctx, s.studio, owner, name)
	if err != nil {
		return err
	}
	for i := range defs {
		if defs[i].owner != owner || defs[i].namespace != name || defs[i].namespaceID != defs[0].namespaceID {
			return fmt.Errorf("ambiguous reader namespace")
		}
		defs[i].policy = policy
	}
	if fixed, ok := s.config.Reporting.Managed[name]; ok {
		b.config = fixed
	} else if policy.Reporting != nil {
		b.config = *policy.Reporting
	}
	return nil
}

type reportFamily struct {
	source    string
	current   *reportBuild
	revisions map[artifactcohort.RootRef]*reportBuild
}
type reportIndex struct {
	revision string
	byID     map[string]*reportFamily
	ids      []string
	tools    map[string]bool
}
type nativeEntries struct{ base *protocol.Registry }

func (n nativeEntries) Lookup(name string) *protocol.ToolEntry {
	e, _ := n.base.ToolRegistry.Get(name)
	return e
}

func (g *componentToolGeneration) composeReporting() error {
	config := g.baseReports.config
	if !config.Enabled {
		return nil
	}
	names := config.Names()
	generic := reporting.DefaultHandler{List: g.listReports, Describe: g.describeReport, Run: g.runReport}
	provider, err := g.host.config.Reporting.Resolve(g.baseReports.namespace, config, generic)
	if err != nil {
		return err
	}
	if _, ok := provider.(reporting.DefaultHandler); ok && len(g.reports.ids) == 0 {
		return nil
	}
	native := nativeEntries{g.Service.Registry()}
	entries := []*protocol.ToolEntry{provider.ListReports(native), provider.DescribeReport(native), provider.RunReport(native)}
	for i, e := range entries {
		if e == nil || e.Handler == nil {
			return fmt.Errorf("incomplete linked reporting handler for %q", names[i])
		}
		if prior, exists := g.registry.ToolRegistry.Get(names[i]); exists {
			if e == prior {
				continue
			}
			return fmt.Errorf("duplicate report tool %q: %w", names[i], contract.ErrConflict)
		}
		if e.Metadata.Name != "" && e.Metadata.Name != names[i] {
			return fmt.Errorf("linked report tool name mismatch: %w", contract.ErrConflict)
		}
		copy := *e
		copy.Metadata.Name = names[i]
		run := e.Handler
		copy.Handler = func(ctx context.Context, r *schema.CallToolRequest) (*schema.CallToolResult, *jsonrpc.Error) {
			if err := g.reportAccess(ctx); err != nil {
				return nil, reportFailure(err)
			}
			out, callErr := run(ctx, r)
			if callErr == nil {
				if err := g.ensureCurrent(ctx); err != nil {
					return nil, reportFailure(err)
				}
			}
			return out, callErr
		}
		g.registry.RegisterTool(&copy)
		g.reports.tools[names[i]] = true
	}
	return nil
}

func (g *componentToolGeneration) reportAccess(ctx context.Context) error {
	if err := g.ensureCurrent(ctx); err != nil {
		return err
	}
	return g.host.authorizeNamespace(ctx)
}
func (g *componentToolGeneration) ensureCurrent(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p := g.host.componentTools
	p.mu.RLock()
	valid := p.active == g && !p.closed && p.failure == nil && !p.reportsBlocked
	p.mu.RUnlock()
	if !valid {
		return contract.ErrConflict
	}
	return nil
}
func (g *componentToolGeneration) indexReports(families map[string]bool) error {
	g.reports = reportIndex{byID: map[string]*reportFamily{}, tools: map[string]bool{}}
	add := func(id, source string, ref artifactcohort.RootRef, b *reportBuild) error {
		family := g.reports.byID[id]
		if family == nil {
			family = &reportFamily{source: source, revisions: map[artifactcohort.RootRef]*reportBuild{}}
			g.reports.byID[id] = family
			g.reports.ids = append(g.reports.ids, id)
		}
		if family.source != source {
			return fmt.Errorf("duplicate report %q: %w", id, contract.ErrConflict)
		}
		if ref.URI == "" {
			family.current = b
		} else {
			family.revisions[ref] = b
		}
		return nil
	}
	for id, source := range g.baseReports.sources {
		uri, err := release.ComponentURI(g.baseReports.namespace, source)
		if err != nil {
			return err
		}
		if !families[uri] {
			if err = add(id, uri, artifactcohort.RootRef{}, g.baseReports); err != nil {
				return err
			}
		}
	}
	for ref, b := range g.releaseReports {
		for id, source := range b.sources {
			uri, err := release.ComponentURI(g.owner.Namespace, source)
			if err != nil || uri != ref.URI {
				return contract.ErrConflict
			}
			if err = add(id, uri, ref, b); err != nil {
				return err
			}
		}
	}
	sort.Strings(g.reports.ids)
	g.reports.revision = strconv.FormatUint(g.host.manager.Revision(), 10) + "-" + strconv.FormatUint(g.publisherGeneration, 10)
	return nil
}
func reportFailure(err error) *jsonrpc.Error {
	if errors.Is(err, authz.ErrDenied) || errors.Is(err, artifactcohort.ErrDenied) {
		return jsonrpc.NewInvalidParamsError("Report unavailable", nil)
	}
	if errors.Is(err, contract.ErrConflict) {
		return jsonrpc.NewInvalidRequest("Report release changed", nil).WithCause(err)
	}
	return jsonrpc.NewInternalError("Report service unavailable", nil).WithCause(err)
}

func (g *componentToolGeneration) report(ctx context.Context, id string, action func(context.Context, *protocol.ToolEntry) (*schema.CallToolResult, *jsonrpc.Error)) (*schema.CallToolResult, *jsonrpc.Error, error) {
	f := g.reports.byID[id]
	if f == nil {
		return nil, nil, authz.ErrDenied
	}
	b := f.current
	var ref artifactcohort.RootRef
	if b == nil {
		var hash string
		var err error
		ref, hash, err = g.selection(ctx, f.source)
		if err != nil {
			return nil, nil, err
		}
		if hash != g.hash {
			return nil, nil, contract.ErrConflict
		}
		b = f.revisions[ref]
		if b == nil {
			return nil, nil, authz.ErrDenied
		}
		pinned, _, err := g.versions[ref].PinOwned(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer server.Release(pinned)
		ctx = pinned
	}
	ctx = context.WithValue(ctx, trustedNativeInvocationKey{}, true)
	if b.private == nil {
		return nil, nil, contract.ErrInvalid
	}
	toolName := "report_" + id
	entry, ok := b.private.Registry().ToolRegistry.Get(toolName)
	if !ok {
		return nil, nil, contract.ErrInvalid
	}
	for _, op := range []string{"discover", "describe"} {
		if err := b.private.AuthorizeCatalogTool(ctx, toolName, op); err != nil {
			return nil, nil, err
		}
	}
	out, rpcErr := action(ctx, entry)
	if rpcErr != nil {
		return nil, rpcErr, nil
	}
	if ref.URI != "" {
		current, hash, err := g.owner.SelectRoot(ctx, f.source)
		if err != nil {
			return nil, nil, err
		}
		if hash != g.hash || current != ref {
			return nil, nil, contract.ErrConflict
		}
	}
	return out, nil, nil
}

func reportResult(data map[string]any) (*schema.CallToolResult, *jsonrpc.Error) {
	return &schema.CallToolResult{StructuredContent: data}, nil
}
func (g *componentToolGeneration) listReports(ctx context.Context, r *schema.CallToolRequest) (*schema.CallToolResult, *jsonrpc.Error) {
	start, limit := 0, 50
	for key, v := range r.Params.Arguments {
		switch key {
		case "cursor":
			raw, ok := v.(string)
			if !ok {
				return nil, jsonrpc.NewInvalidParamsError("Invalid cursor", nil)
			}
			generation, offset, found := strings.Cut(raw, ".")
			if !found || generation != g.reports.revision {
				return nil, jsonrpc.NewInvalidParamsError("Invalid or stale report cursor", nil)
			}
			pos, err := strconv.Atoi(offset)
			if err != nil || pos < 0 || pos >= len(g.reports.ids) {
				return nil, jsonrpc.NewInvalidParamsError("Invalid cursor", nil)
			}
			start = pos
		case "limit":
			n, err := strconv.Atoi(fmt.Sprint(v))
			if err != nil || n < 1 || n > 100 {
				return nil, jsonrpc.NewInvalidParamsError("Limit must be between 1 and 100", nil)
			}
			limit = n
		default:
			return nil, jsonrpc.NewInvalidParamsError("Unknown list parameter", nil)
		}
	}
	rows := make([]map[string]any, 0, limit)
	end := min(start+limit, len(g.reports.ids))
	for _, id := range g.reports.ids[start:end] {
		_, _, err := g.report(ctx, id, func(_ context.Context, e *protocol.ToolEntry) (*schema.CallToolResult, *jsonrpc.Error) {
			rows = append(rows, map[string]any{"reportId": id, "description": e.Metadata.Description})
			return nil, nil
		})
		if err != nil && !errors.Is(err, authz.ErrDenied) && !errors.Is(err, artifactcohort.ErrDenied) {
			return nil, reportFailure(err)
		}
	}
	result := map[string]any{"reports": rows}
	if end < len(g.reports.ids) {
		result["nextCursor"] = g.reports.revision + "." + strconv.Itoa(end)
	}
	return reportResult(result)
}
func (g *componentToolGeneration) describeReport(ctx context.Context, r *schema.CallToolRequest) (*schema.CallToolResult, *jsonrpc.Error) {
	if len(r.Params.Arguments) != 1 {
		return nil, jsonrpc.NewInvalidParamsError("Provide only reportId", nil)
	}
	id, _ := r.Params.Arguments["reportId"].(string)
	result, rpcErr, err := g.report(ctx, id, func(_ context.Context, e *protocol.ToolEntry) (*schema.CallToolResult, *jsonrpc.Error) {
		return reportResult(map[string]any{"reportId": id, "description": e.Metadata.Description, "inputSchema": e.Metadata.InputSchema, "outputSchema": e.Metadata.OutputSchema})
	})
	if err != nil {
		return nil, reportFailure(err)
	}
	return result, rpcErr
}
func (g *componentToolGeneration) runReport(ctx context.Context, r *schema.CallToolRequest) (*schema.CallToolResult, *jsonrpc.Error) {
	id, _ := r.Params.Arguments["reportId"].(string)
	var args map[string]any
	for k, v := range r.Params.Arguments {
		switch k {
		case "reportId":
		case "parameters":
			var ok bool
			args, ok = v.(map[string]any)
			if !ok {
				return nil, jsonrpc.NewInvalidParamsError("Parameters must be an object", nil)
			}
		default:
			return nil, jsonrpc.NewInvalidParamsError("Unknown report option", nil)
		}
	}
	result, rpcErr, err := g.report(ctx, id, func(ctx context.Context, e *protocol.ToolEntry) (*schema.CallToolResult, *jsonrpc.Error) {
		request := *r
		request.Params.Name = e.Metadata.Name
		request.Params.Arguments = args
		return e.Handler(ctx, &request)
	})
	if err != nil {
		return nil, reportFailure(err)
	}
	return result, rpcErr
}
