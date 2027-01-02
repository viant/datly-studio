package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/viant/authz"
	release "github.com/viant/datly-studio/sdk/artifactrelease"
	studiohost "github.com/viant/datly-studio/studio/host"
	"github.com/viant/datly/application"
	"github.com/viant/datly/mcp"
	server "github.com/viant/datly/mcp/server"
	"github.com/viant/datly/typecatalog"
	"github.com/viant/forge/backend/artifactcohort"
	contract "github.com/viant/forge/backend/artifactrelease"
	"github.com/viant/jsonrpc"
	"github.com/viant/mcp-protocol/schema"
	protocol "github.com/viant/mcp-protocol/server"
)

// ComponentReleases is resolved only from the host's managed namespace.
// It has no publication authority. The controller owns all audience decisions.
type ComponentReleases struct {
	Namespace  string
	Catalog    *PublishedArtifactCatalog
	SelectRoot func(context.Context, string) (artifactcohort.RootRef, string, error)
}

type componentTools struct {
	handlerErr     error
	handlers       *handlerCatalog
	service        *Service
	owner          *ComponentReleases
	unsubscribe    func()
	refreshMu      sync.Mutex
	mu             sync.RWMutex
	active         *componentToolGeneration
	closed         bool
	failure        error
	reportsBlocked bool
}
type componentToolGeneration struct {
	handlers       map[string]*activeHandler
	host           *Service
	baseReports    *reportBuild
	releaseReports map[artifactcohort.RootRef]*reportBuild
	reports        reportIndex
	*mcp.Service
	registry            *protocol.Registry
	owner               *ComponentReleases
	hash                string
	publisherGeneration uint64
	byName              map[string]string
	versions            map[artifactcohort.RootRef]*application.Manager
}

func (s *Service) initComponentTools(ctx context.Context) error {
	if s.config.NamespaceID == "" {
		return nil
	}
	handlers, handlerErr := s.discoverHandlers(ctx, s.config.CustomHandlers[s.config.NamespaceID])
	if handlerErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.ErrorContext(ctx, "linked handler discovery failed", "namespaceId", s.config.NamespaceID, "cause", handlerErr)
	}
	var err error
	var owner *ComponentReleases
	if s.config.ComponentReleases != nil {
		owner, err = s.config.ComponentReleases(ctx, s.config.NamespaceID)
	}
	if err != nil {
		return err
	}
	if owner == nil {
		s.componentTools = &componentTools{handlerErr: handlerErr, handlers: handlers, service: s, unsubscribe: func() {}}
		return nil
	}
	if owner.Namespace == "" || owner.Catalog == nil || owner.Catalog.Publisher == nil || owner.SelectRoot == nil || s.resourceAccess == nil {
		return fmt.Errorf("incomplete component release authority")
	}
	tools := &componentTools{handlerErr: handlerErr, handlers: handlers, service: s, owner: owner}
	tools.unsubscribe = owner.Catalog.SubscribeResources(tools)
	s.componentTools = tools
	return nil
}

func (p *componentTools) Notify(ctx context.Context, event *jsonrpc.Notification) error {
	if event == nil || event.Method != artifactcohort.NotificationListChanged {
		return nil
	}
	err := p.refresh(ctx, nil)
	if err != nil {
		slog.ErrorContext(ctx, "component publication refresh failed", "namespace", p.owner.Namespace, "errorType", fmt.Sprintf("%T", err))
	}
	return err
}
func (p *componentTools) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.unsubscribe()
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	p.mu.Lock()
	p.closed = true
	old := p.active
	p.active = nil
	p.mu.Unlock()
	return old.retire(ctx, nil)
}
func (g *componentToolGeneration) retire(ctx context.Context, next *componentToolGeneration) error {
	if g == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var failure error
	for name, item := range g.handlers {
		if next == nil || next.handlers[name] != item {
			failure = errors.Join(failure, item.manager.Shutdown(cleanup))
		}
	}
	for ref, manager := range g.versions {
		if next == nil || next.versions[ref] != manager {
			failure = errors.Join(failure, manager.Shutdown(cleanup))
		}
	}
	return failure
}

// Preparation runs on generation load and existing catalog notifications.
// Reusing a pin after an audience-only edit never retains a caller or decision.
func (p *componentTools) refresh(ctx context.Context, reports *reportBuild) (err error) {
	if p == nil {
		return nil
	}
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	return p.refreshLocked(ctx, reports)
}
func (p *componentTools) refreshLocked(ctx context.Context, reports *reportBuild) (err error) {
	if p.closed {
		return application.ErrClosed
	}
	p.mu.RLock()
	old := p.active
	p.mu.RUnlock()
	baseChanged := reports != nil
	if !baseChanged {
		if old == nil {
			return nil
		}
		reports = old.baseReports
	}
	next := &componentToolGeneration{host: p.service, baseReports: reports, releaseReports: map[artifactcohort.RootRef]*reportBuild{}, owner: p.owner, versions: map[artifactcohort.RootRef]*application.Manager{}, byName: map[string]string{}}
	defer func() {
		p.mu.Lock()
		p.failure = err
		if err != nil {
			p.mu.Unlock()
			err = errors.Join(err, next.retire(ctx, old))
			return
		}
		p.active = next
		if baseChanged {
			p.reportsBlocked = false
		}
		p.mu.Unlock()
		err = old.retire(ctx, next)
	}()
	_, base, err := p.service.manager.PinSnapshot(ctx)
	if err != nil {
		return err
	}
	var ok bool
	if next.Service, ok = base.(*mcp.Service); !ok {
		return fmt.Errorf("native component catalog required")
	}
	if p.owner == nil {
		return p.finishComposition(ctx, next, old)
	}
	manifest, err := p.owner.Catalog.Discover(ctx)
	if err != nil {
		return err
	}
	next.hash = manifest.Hash
	next.publisherGeneration = manifest.Generation
	for _, audience := range manifest.Cohorts {
		for _, ref := range audience.Roots {
			if ref.Kind != "component" || next.versions[ref] != nil {
				continue
			}
			if !baseChanged && old != nil && old.versions[ref] != nil {
				next.versions[ref] = old.versions[ref]
				next.releaseReports[ref] = old.releaseReports[ref]
				continue
			}
			artifact, e := p.owner.Catalog.Publisher.Get(ref)
			if e != nil {
				return e
			}
			var pin release.ComponentRevision
			if e = json.Unmarshal(artifact.Payload, &pin); e != nil {
				return e
			}
			uri, e := release.ComponentURI(p.owner.Namespace, pin.ComponentID)
			if e != nil || uri != ref.URI || pin.NamespaceID != p.service.config.NamespaceID || pin.Version < 1 || uint64(pin.Version) != ref.Version {
				return contract.ErrInvalid
			}
			version := &reportBuild{config: reports.config, namespace: reports.namespace}
			manager, e := p.service.prepareComponentVersion(ctx, pin, version)
			next.releaseReports[ref] = version
			if e != nil {
				return fmt.Errorf("prepare released component v%d: %w", ref.Version, e)
			}
			next.versions[ref] = manager
		}
	}
	return p.finishComposition(ctx, next, old)
}

func (s *Service) prepareComponentVersion(ctx context.Context, pin release.ComponentRevision, reporting *reportBuild) (*application.Manager, error) {
	source, err := s.exactDefinition(ctx, pin.ComponentID, pin.Version)
	if err != nil {
		return nil, err
	}
	if source.namespaceID != pin.NamespaceID || source.sourceRevision != pin.SourceRevision || pin.SpecHash == "" || source.specHash != pin.SpecHash {
		return nil, contract.ErrConflict
	}
	types, err := (studiohost.Config{PredicatePackages: s.config.PredicatePackages, CodecPackages: s.config.CodecPackages}).RuntimeTypes()
	if err != nil {
		return nil, err
	}
	manager, err := application.New(types)
	if err != nil {
		return nil, err
	}
	err = manager.Reload(ctx, application.Request{Revision: uint64(pin.Version), Compile: func(ctx context.Context, seed *typecatalog.Catalog) (*application.Build, error) {
		if reporting == nil {
			reporting = &reportBuild{}
		}
		build, e := s.compileDefinitions(ctx, seed, []definition{source}, reporting.capture)
		if e != nil {
			return nil, e
		}

		ref := ComponentReference{Kind: "dynamic", ID: pin.ComponentID, Revision: strconv.Itoa(pin.Version)}
		for _, component := range build.Components {
			if component.Component != nil && len(component.Component.Routes) > 0 {
				route := component.Component.Routes[0]
				if route != nil {
					ref.Route, ref.Method = route.Path, route.Method
					break
				}
			}
		}
		if _, e = s.addExactBuildDependencies(ctx, ref, build); e != nil {
			if build.Shutdown != nil {
				e = errors.Join(e, build.Shutdown(context.WithoutCancel(ctx)))
			}
			return nil, e
		}
		if e = reporting.prepare(ctx, manager, build); e != nil {
			return nil, errors.Join(e, build.Shutdown(context.WithoutCancel(ctx)))
		}
		return build, nil
	}})
	if err != nil {
		return nil, errors.Join(err, manager.Shutdown(context.WithoutCancel(ctx)))
	}
	return manager, nil
}

func componentIdentity(tool schema.Tool) (mcp.ToolSourceIdentity, bool) {
	if identity, ok := tool.Meta[mcp.ToolSourceMetaKey].(mcp.ToolSourceIdentity); ok {
		return identity, true
	}
	var result mcp.ToolSourceIdentity
	if value, ok := tool.Meta[mcp.ToolSourceMetaKey]; ok {
		data, err := json.Marshal(value)
		if err == nil && json.Unmarshal(data, &result) == nil && result.ReportID != "" && result.Version > 0 {
			return result, true
		}
	}
	return result, false
}
func (g *componentToolGeneration) compose(ctx context.Context) error {
	base := g.Service.Registry()
	if len(g.versions) == 0 && len(g.handlers) == 0 && !g.baseReports.config.Enabled {
		g.registry = base
		return nil
	}
	registry := protocol.NewRegistry()
	registry.ResourceTemplateRegistry = base.ResourceTemplateRegistry
	registry.Prompts = base.Prompts
	base.Methods.Range(func(method string, enabled bool) bool { registry.Methods.Put(method, enabled); return true })
	if !base.ImplementsSkills() {
		registry.ResourceRegistry = base.ResourceRegistry
	} else {
		// Static skills must keep their compiler-owned readers and sealed roots.
		// RegisterSkills writes resource entries, so never share the live map
		// with the generation being prepared.
		base.ResourceRegistry.Range(func(uri string, entry *protocol.ResourceEntry) bool {
			registry.ResourceRegistry.Put(uri, entry)
			return true
		})
		if resources := g.Service.Catalog().ResourceCatalog(); resources != nil {
			if err := resources.RegisterSkills(registry); err != nil {
				return fmt.Errorf("register compiled namespace skills: %w", err)
			}
		}
		for _, skill := range base.ListRegisteredSkills() {
			if skill.Resources.Dynamic {
				if err := registry.RegisterSkill(skill); err != nil {
					return fmt.Errorf("register dynamic namespace skill: %w", err)
				}
			}
		}
	}
	families := map[string]bool{}
	for ref := range g.versions {
		families[ref.URI] = true
	}
	if err := g.indexReports(families); err != nil {
		return err
	}
	base.ToolRegistry.Range(func(name string, entry *protocol.ToolEntry) bool {
		if identity, ok := componentIdentity(entry.Metadata); ok && g.owner != nil {
			uri, err := release.ComponentURI(g.owner.Namespace, identity.ReportID)
			if err == nil && families[uri] {
				return true
			}
		}
		registry.ToolRegistry.Put(name, entry)
		return true
	})
	for ref, manager := range g.versions {
		_, service, err := manager.PinSnapshot(ctx)
		if err != nil {
			return err
		}
		found := false
		for _, tool := range service.Registry().ListRegisteredTools() {
			identity, ok := componentIdentity(tool)
			if !ok {
				continue
			}
			uri, err := release.ComponentURI(g.owner.Namespace, identity.ReportID)
			if err != nil || uri != ref.URI || uint64(identity.Version) != ref.Version {
				return contract.ErrConflict
			}
			found = true
			name := tool.Name
			if other, exists := g.byName[name]; exists {
				if other != uri {
					return fmt.Errorf("ambiguous component tool: %w", contract.ErrConflict)
				}
				continue
			}
			if _, exists := registry.ToolRegistry.Get(name); exists {
				return contract.ErrConflict
			}
			g.byName[name] = uri
			registry.RegisterTool(&protocol.ToolEntry{Metadata: schema.Tool{Name: name}, Handler: g.call})
		}
		if !found && len(g.releaseReports[ref].sources) == 0 {
			return fmt.Errorf("released component declares no MCP tool: %w", contract.ErrInvalid)
		}
	}
	g.registry = registry
	return g.composeReporting()
}
func (g *componentToolGeneration) Registry() *protocol.Registry { return g.registry }

// One MCP operation owns the metadata decision for each family. Discovery,
// description and schema resolution retain separate native action checks.
type releaseLookupKey struct{}
type releaseLookups struct {
	generation *componentToolGeneration
	mu         sync.Mutex
	selected   map[string]func() (artifactcohort.RootRef, string, error)
}

func (g *componentToolGeneration) selection(ctx context.Context, uri string) (artifactcohort.RootRef, string, error) {
	if err := ctx.Err(); err != nil {
		return artifactcohort.RootRef{}, "", err
	}
	lookups, ok := ctx.Value(releaseLookupKey{}).(*releaseLookups)
	if !ok || lookups.generation != g {
		return g.owner.SelectRoot(ctx, uri)
	}
	lookups.mu.Lock()
	if lookups.selected == nil {
		lookups.selected = make(map[string]func() (artifactcohort.RootRef, string, error))
	}
	lookup := lookups.selected[uri]
	if lookup == nil {
		var ref artifactcohort.RootRef
		var hash string
		run := sync.OnceValue(func() error { var err error; ref, hash, err = g.owner.SelectRoot(ctx, uri); return err })
		lookup = func() (artifactcohort.RootRef, string, error) { err := run(); return ref, hash, err }
		lookups.selected[uri] = lookup
	}
	lookups.mu.Unlock()
	return lookup()
}

// The authz callback is evaluated on the same pinned version that owns the
// native argument codecs, data authorization and execution. No user selector
// is accepted. An absent audience hides only this tool.
func (g *componentToolGeneration) resolve(ctx context.Context, name string) (context.Context, *mcp.Service, *protocol.ToolEntry, error) {
	if item := g.handlers[name]; item != nil {
		return pinTool(ctx, item.manager, name)
	}
	ref, hash, err := g.selection(ctx, g.byName[name])
	if err != nil {
		return ctx, nil, nil, err
	}
	if hash != g.hash {
		return ctx, nil, nil, contract.ErrConflict
	}
	if ref.URI == "" {
		return ctx, nil, nil, authz.ErrDenied
	}
	manager := g.versions[ref]
	if manager == nil {
		return ctx, nil, nil, contract.ErrConflict
	}
	return pinTool(ctx, manager, name)
}
func pinTool(ctx context.Context, manager *application.Manager, name string) (context.Context, *mcp.Service, *protocol.ToolEntry, error) {
	pinned, service, err := manager.PinOwned(ctx)
	if err != nil {
		return ctx, nil, nil, err
	}
	native, ok := service.(*mcp.Service)
	if !ok {
		server.Release(pinned)
		return ctx, nil, nil, contract.ErrInvalid
	}
	entry, ok := native.Registry().ToolRegistry.Get(name)
	if !ok {
		server.Release(pinned)
		return ctx, nil, nil, authz.ErrDenied
	}
	return pinned, native, entry, nil
}
func (g *componentToolGeneration) AuthorizeCatalogTool(ctx context.Context, name, action string) error {
	if g.reports.tools[name] {
		return g.reportAccess(ctx)
	}
	if g.byName[name] == "" && g.handlers[name] == nil {
		return g.Service.AuthorizeCatalogTool(ctx, name, action)
	}
	pinned, s, _, err := g.resolve(ctx, name)
	if err != nil {
		return err
	}
	defer server.Release(pinned)
	return s.AuthorizeCatalogTool(pinned, name, action)
}
func (g *componentToolGeneration) DescribeTool(ctx context.Context, tool schema.Tool) (schema.Tool, bool, error) {
	if g.reports.tools[tool.Name] {
		return tool, true, nil
	}
	if g.byName[tool.Name] == "" && g.handlers[tool.Name] == nil {
		return g.Service.DescribeTool(ctx, tool)
	}
	pinned, s, entry, err := g.resolve(ctx, tool.Name)
	if err != nil {
		return schema.Tool{}, true, err
	}
	defer server.Release(pinned)
	metadata, _, err := s.DescribeTool(pinned, entry.Metadata)
	return metadata, true, err
}
func (g *componentToolGeneration) call(ctx context.Context, request *schema.CallToolRequest) (*schema.CallToolResult, *jsonrpc.Error) {
	name := request.Params.Name
	pinned, _, entry, err := g.resolve(ctx, name)
	if errors.Is(err, authz.ErrDenied) {
		return nil, jsonrpc.NewInvalidParamsError("Tool unavailable", nil)
	}
	if err != nil {
		return nil, jsonrpc.NewInternalError("Component release unavailable", nil).WithCause(err)
	}
	defer server.Release(pinned)
	result, rpcErr := entry.Handler(pinned, request)
	if g.handlers[name] != nil || rpcErr != nil || result == nil || result.IsError != nil && *result.IsError {
		return result, rpcErr
	}
	// Recheck the caller and release at completion. Never return stale data.
	ref, hash, err := g.owner.SelectRoot(ctx, g.byName[name])
	identity, ok := componentIdentity(entry.Metadata)
	if err != nil || !ok || hash != g.hash || ref.URI != g.byName[name] || ref.Version != uint64(identity.Version) {
		if err == nil {
			err = contract.ErrConflict
		}
		return nil, jsonrpc.NewInternalError("Component release changed", nil).WithCause(err)
	}
	return result, nil
}
func (s *namespaceRuntimeSource) PinOwned(ctx context.Context) (context.Context, server.ServerService, error) {
	pinned, base, err := s.runtime.manager.PinOwned(ctx)
	p := s.runtime.componentTools
	if err != nil || p == nil {
		return pinned, base, err
	}
	p.mu.RLock()
	active, failure := p.active, p.failure
	p.mu.RUnlock()
	if failure != nil || active == nil || active.Service != base || (p.owner != nil && p.owner.Catalog.Publisher.Generation() != active.publisherGeneration) {
		server.Release(pinned)
		if failure == nil {
			failure = artifactcohort.ErrUnavailable
		}
		return ctx, nil, failure
	}
	if len(active.handlers) == 0 && len(active.versions) == 0 && len(active.reports.tools) == 0 {
		return pinned, base, nil
	}
	return context.WithValue(pinned, releaseLookupKey{}, &releaseLookups{generation: active}), active, nil
}
