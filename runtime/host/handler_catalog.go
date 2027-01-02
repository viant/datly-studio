package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/handlercontrol"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/sdk/artifactrelease"
	"github.com/viant/datly-studio/sdk/artifactrelease/nativeruntime"
	"github.com/viant/datly-studio/sdk/artifactrelease/value"
	studiohost "github.com/viant/datly-studio/studio/host"
	"github.com/viant/datly/application"
	"github.com/viant/datly/bootstrap"
	"github.com/viant/datly/exec"
	"github.com/viant/datly/runtime/registry"
	"github.com/viant/datly/spec"
	"github.com/viant/datly/typecatalog"
	"github.com/viant/forge/backend/artifactcohort"
	release "github.com/viant/forge/backend/artifactrelease"
)

type HandlerReader = handlercontrol.Reader
type HandlerReaderRoute = handlercontrol.ReaderRoute

// HandlerPackage opts an exact linked package into management. The embedding
// host supplies immutable build identity, tested reader pins, and the existing
// producer's authorizer. No request can nominate a Go package or supply a pin.
type HandlerPackage struct {
	Policy                                   authz.NamedReference
	OwnerID, Namespace, Package, Fingerprint string
	Revision                                 uint64
	Readers                                  map[string][]HandlerReader
	ReaderRoutes                             map[string][]HandlerReaderRoute
	Authorize                                func(context.Context, authz.NamedReference, string, string) error
	// Verify checks the producer's required reader types and dependencies before activation.
	Verify func(context.Context, string, []*registry.RegisteredComponent) error
}

type registeredHandlerRevision struct {
	policy    authz.NamedReference
	info      handlercontrol.Revision
	source    *bootstrap.RouteSource
	name      string
	bundle    release.Bundle
	authorize func(context.Context, authz.NamedReference, string, string) error
	verify    func(context.Context, string, []*registry.RegisteredComponent) error
}
type handlerCatalog struct {
	routePaths map[string]bool
	scope      value.Scope
	store      *nativeruntime.Runtime
	byName     map[string]map[uint64]*registeredHandlerRevision
	names      []string
	checks     map[string]string
}

func (s *Service) discoverHandlers(ctx context.Context, packages []HandlerPackage) (*handlerCatalog, error) {
	if len(packages) == 0 {
		return nil, nil
	}
	h := &handlerCatalog{routePaths: map[string]bool{}, byName: map[string]map[uint64]*registeredHandlerRevision{}, checks: map[string]string{}}
	reflections := map[string]*bootstrap.ReflectedPackages{}
	for _, pkg := range packages {
		if !pkg.Policy.Valid() || (s.config.Access != nil && s.config.Access.Tenant != pkg.Policy.Resource.Tenant) ||
			(h.scope.Tenant != "" && h.scope.Tenant != pkg.Policy.Resource.Tenant) ||
			pkg.Namespace == "" || pkg.OwnerID == "" || namespaceaccess.ID(pkg.OwnerID, pkg.Namespace) != s.config.NamespaceID ||
			pkg.Revision == 0 || pkg.Fingerprint == "" || pkg.Authorize == nil || pkg.Verify == nil ||
			pkg.Package == "" || strings.ContainsAny(pkg.Package, "*?[]") || strings.HasSuffix(pkg.Package, "...") {
			return nil, fmt.Errorf("invalid linked handler package: %w", release.ErrInvalid)
		}
		// Private control channels use the canonical namespace as their workspace.
		// They never share the workspace release projection used by application assets.
		h.scope = value.Scope{Tenant: pkg.Policy.Resource.Tenant, Account: pkg.OwnerID, Workspace: "handlers-" + s.config.NamespaceID, Namespace: pkg.Namespace}
		discovered := reflections[pkg.Package]
		if discovered == nil {
			var err error
			discovered, err = bootstrap.ReflectPackages([]string{pkg.Package})
			if err != nil {
				return nil, err
			}
			reflections[pkg.Package] = discovered
		}
		found := map[string]bool{}
		for _, source := range discovered.Components {
			if source.PackagePath != pkg.Package || source.LinkedHandler == nil || source.Tag.Handler == "" {
				continue
			}
			c, err := source.Resolve(source.LinkedInputType, source.LinkedOutputType)
			if err != nil {
				return nil, err
			}
			if len(c.Routes) != 1 || c.Routes[0].Internal || c.Settings != nil && c.Settings.Mutation != "" {
				continue
			}
			for _, tool := range c.Routes[0].MCP {
				if tool == nil || tool.Kind != spec.MCPExposureTool {
					continue
				}
				name := tool.Name
				readers := slices.Clone(pkg.Readers[name])
				seen := map[string]bool{}
				for _, r := range readers {
					if r.ComponentID == "" || r.Version < 1 || r.SourceRevision < 1 || r.SpecHash == "" || seen[r.ComponentID] {
						return nil, fmt.Errorf("invalid reader pin for %s: %w", name, release.ErrInvalid)
					}
					seen[r.ComponentID] = true
				}
				routes := slices.Clone(pkg.ReaderRoutes[name])
				if len(readers) > 0 && len(routes) > 0 {
					return nil, fmt.Errorf("handler %s declares pinned and published readers: %w", name, release.ErrInvalid)
				}
				slices.SortFunc(routes, func(a, b HandlerReaderRoute) int { return strings.Compare(a.Path, b.Path) })
				for i, r := range routes {
					if !strings.HasPrefix(r.Path, "/") || strings.ContainsAny(r.Path, "?#*") || strings.TrimSpace(r.OutputType) == "" || (i > 0 && routes[i-1].Path == r.Path) {
						return nil, fmt.Errorf("invalid reader route for %s: %w", name, release.ErrInvalid)
					}
					h.routePaths[r.Path] = true
				}
				rev := handlercontrol.Revision{ReaderRoutes: routes, Revision: pkg.Revision, Package: pkg.Package, Fingerprint: pkg.Fingerprint, Readers: readers}
				data, err := json.Marshal(struct {
					Revision handlercontrol.Revision
					Policy   authz.NamedReference
				}{rev, pkg.Policy})
				if err != nil {
					return nil, err
				}
				root := artifactcohort.RootRef{URI: "mcp://" + pkg.Namespace + "/" + name, Kind: "mcp", Version: pkg.Revision, Hash: artifactcohort.Hash(data)}
				bundle := release.Bundle{Namespace: pkg.Namespace}
				for _, r := range readers {
					uri, e := artifactrelease.ComponentURI(pkg.Namespace, r.ComponentID)
					if e != nil {
						return nil, e
					}
					pin := artifactrelease.ComponentRevision{ComponentID: r.ComponentID, NamespaceID: s.config.NamespaceID, SourceRevision: r.SourceRevision, Version: r.Version, SpecHash: r.SpecHash}
					a, e := (artifactcohort.ArtifactBuilder[artifactrelease.ComponentRevision]{}).Build(ctx, artifactcohort.RootRef{Kind: "component", URI: uri, Version: uint64(r.Version)}, pin)
					if e != nil {
						return nil, e
					}
					bundle.Roots = append(bundle.Roots, a.Root)
				}
				slices.SortFunc(bundle.Roots, func(a, b artifactcohort.RootRef) int { return strings.Compare(a.URI, b.URI) })
				bundle.Roots = append(bundle.Roots, root)
				bundle.Hash = release.BundleHash(bundle)
				if err = release.ValidateBundle(bundle); err != nil {
					return nil, fmt.Errorf("handler %s: %w", name, err)
				}
				if h.byName[name] == nil {
					h.byName[name] = map[uint64]*registeredHandlerRevision{}
					h.names = append(h.names, name)
				}
				if h.byName[name][pkg.Revision] != nil {
					return nil, fmt.Errorf("duplicate linked handler %s v%d: %w", name, pkg.Revision, release.ErrConflict)
				}
				h.byName[name][pkg.Revision] = &registeredHandlerRevision{pkg.Policy, rev, source, name, bundle, pkg.Authorize, pkg.Verify}
				found[name] = true
			}
		}
		if len(found) == 0 {
			return nil, fmt.Errorf("no linked custom MCP tools in %s: %w", pkg.Package, release.ErrInvalid)
		}
		for name := range pkg.ReaderRoutes {
			if !found[name] {
				return nil, fmt.Errorf("unknown linked handler %s: %w", name, release.ErrInvalid)
			}
		}
		for name := range pkg.Readers {
			if !found[name] {
				return nil, fmt.Errorf("unknown linked handler %s: %w", name, release.ErrInvalid)
			}
		}
	}
	slices.Sort(h.names)
	var err error
	h.store, err = nativeruntime.New(ctx, s.studio)
	return h, err
}

// A selected custom tool gets a private generation with just its tested
// readers. Its reader registrations never enter the public tool registry.
func (s *Service) prepareHandler(ctx context.Context, h *registeredHandlerRevision, published []definition) (*application.Manager, error) {
	types, err := (studiohost.Config{PredicatePackages: s.config.PredicatePackages, CodecPackages: s.config.CodecPackages}).RuntimeTypes()
	if err != nil {
		return nil, err
	}
	manager, err := application.New(types)
	if err != nil {
		return nil, err
	}
	err = manager.Reload(ctx, application.Request{Revision: h.info.Revision, Compile: func(ctx context.Context, seed *typecatalog.Catalog) (result *application.Build, err error) {
		defs := slices.Clone(published)
		for _, pin := range h.info.Readers {
			d, e := s.exactDefinition(ctx, pin.ComponentID, pin.Version)
			if e != nil {
				return nil, fmt.Errorf("load pinned reader %s v%d: %w", pin.ComponentID, pin.Version, e)
			}
			if d.namespaceID != s.config.NamespaceID || d.sourceRevision != pin.SourceRevision || d.specHash != pin.SpecHash {
				return nil, release.ErrConflict
			}
			defs = append(defs, d)
		}
		build, err := s.compileDefinitions(ctx, seed, defs)
		if err != nil {
			return nil, err
		}
		defer func() {
			if err != nil && build != nil && build.Shutdown != nil {
				err = errors.Join(err, build.Shutdown(context.WithoutCancel(ctx)))
			}
		}()
		src := h.source
		c, err := src.Resolve(src.LinkedInputType, src.LinkedOutputType)
		if err != nil {
			return nil, err
		}
		c = c.Clone()
		route := c.Routes[0]
		route.MCP = slices.DeleteFunc(route.MCP, func(m *spec.MCPExposure) bool { return m == nil || m.Kind != spec.MCPExposureTool || m.Name != h.name })
		if len(route.MCP) != 1 {
			return nil, release.ErrConflict
		}
		impl, err := src.LinkedHandler()
		if err != nil {
			return nil, err
		}
		if impl == nil {
			return nil, release.ErrInvalid
		}
		artifact, err := bootstrap.BuildArtifact(bootstrap.ArtifactInput{Component: c, InputType: src.LinkedInputType, OutputType: src.LinkedOutputType, Handler: impl, HandlerOwnedOutput: true, Types: build.Types, Resources: build.Resources, CodecFactory: s.codecs})
		if err != nil {
			return nil, err
		}
		registered, err := artifact.Registration(registry.RegisteredComponent{})
		if err != nil {
			return nil, err
		}
		build.Components = append(build.Components, registered)
		// Compose the pinned generation after the linked parent exists. The
		// namespace owner can now bind its request-scoped providers. The
		// extension owns cleanup on composition failure; subsequent failures
		// are handled by this build's deferred shutdown.
		build, err = s.extendNamespaceBuild(ctx, build)
		if err != nil {
			return nil, err
		}
		children := make([]*registry.RegisteredComponent, 0, len(build.Components))
		for _, component := range build.Components {
			if component != registered {
				children = append(children, component)
			}
		}
		if err = h.verify(ctx, h.name, children); err != nil {
			return nil, fmt.Errorf("verify linked handler contracts: %w", err)
		}
		authorize := func(ctx context.Context, action string) error {
			if err := s.authorizeNamespace(ctx); err != nil {
				return err
			}
			return h.authorize(ctx, h.policy, h.name, action)
		}
		priorTool, priorCatalog, priorMeta := build.MCP.AuthorizeTool, build.MCP.AuthorizeCatalogTool, build.MCP.ToolMetadata
		build.MCP.AuthorizeTool = func(ctx context.Context, t exec.ComponentTarget) error {
			if t.Component == c.Key {
				return authorize(ctx, "execute")
			}
			return priorTool(ctx, t)
		}
		build.MCP.AuthorizeCatalogTool = func(ctx context.Context, t exec.ComponentTarget, action string) error {
			if t.Component == c.Key {
				return authorize(ctx, action)
			}
			return priorCatalog(ctx, t, action)
		}
		build.MCP.ToolMetadata = func(ctx context.Context, t exec.ComponentTarget) (map[string]interface{}, error) {
			if t.Component == c.Key {
				return map[string]interface{}{"handlerRevision": h.info.Revision}, nil
			}
			return priorMeta(ctx, t)
		}
		return build, nil
	}})
	if err != nil {
		return nil, errors.Join(err, manager.Shutdown(context.WithoutCancel(ctx)))
	}
	return manager, nil
}
