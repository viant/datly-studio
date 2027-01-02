package host

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"

	"github.com/viant/datly/runtime/registry"
	release "github.com/viant/forge/backend/artifactrelease"
)

func (p *componentTools) followsReaders() bool {
	return p.handlers != nil && len(p.handlers.routePaths) != 0
}

// Capture from the native publication build so drafts and other namespaces never participate.
func (b *reportBuild) capturePublishedReader(d definition, r *registry.RegisteredComponent, paths map[string]bool) error {
	if r == nil || r.Reader == nil || r.Handler != nil || r.Component == nil || (r.Component.Settings != nil && r.Component.Settings.Mutation != "") {
		return nil
	}
	for _, route := range r.Component.Routes {
		if route == nil || route.Method != http.MethodGet || !paths[route.Path] {
			continue
		}
		if prior, ok := b.publishedReaders[route.Path]; ok && prior.reportID != d.reportID {
			return fmt.Errorf("ambiguous published reader GET %s: %w", route.Path, release.ErrConflict)
		}
		b.publishedReaders[route.Path] = d
	}
	return nil
}

func (d definition) handlerPin() HandlerReader {
	return HandlerReader{ComponentID: d.reportID, Version: d.versionNo, SourceRevision: d.sourceRevision, SpecHash: d.specHash}
}

func (b *reportBuild) resolveReaders(h *registeredHandlerRevision) ([]definition, error) {
	if len(h.info.ReaderRoutes) == 0 {
		return nil, nil
	}
	defs := make([]definition, 0, len(h.info.ReaderRoutes))
	seen := make(map[string]bool, len(h.info.ReaderRoutes))
	for _, route := range h.info.ReaderRoutes {
		d, found := b.publishedReaders[route.Path]
		if !found {
			return nil, fmt.Errorf("no published reader GET %s: %w", route.Path, release.ErrConflict)
		}
		if seen[d.reportID] {
			return nil, fmt.Errorf("duplicate handler dependency GET %s: %w", route.Path, release.ErrConflict)
		}
		seen[d.reportID] = true
		d.handlerOutput = route.OutputType
		defs = append(defs, d)
	}
	return defs, nil
}

func (p *componentTools) prepareSelectedHandler(ctx context.Context, h *registeredHandlerRevision, b *reportBuild) (*activeHandler, error) {
	defs, err := b.resolveReaders(h)
	if err != nil {
		return nil, err
	}
	return p.buildSelectedHandler(ctx, h, b, defs)
}

func (p *componentTools) buildSelectedHandler(ctx context.Context, h *registeredHandlerRevision, b *reportBuild, defs []definition) (*activeHandler, error) {
	manager, err := p.service.prepareHandler(ctx, h, defs)
	if err != nil {
		return nil, err
	}
	return &activeHandler{source: h, manager: manager, definitions: defs, namespaceETag: b.namespaceETag}, nil
}

// The publication and activation paths share refreshMu. Stage replacements before
// committing the namespace build and let the existing generation retirement own them.
func (p *componentTools) stagePublishedHandlers(ctx context.Context, b *reportBuild, candidate bool) error {
	if p.active == nil {
		return nil
	}
	for name, current := range p.active.handlers {
		if len(current.source.info.ReaderRoutes) == 0 {
			continue
		}
		defs, err := b.resolveReaders(current.source)
		if err == nil && current.namespaceETag == b.namespaceETag && slices.EqualFunc(current.definitions, defs, func(a, b definition) bool {
			return a.handlerPin() == b.handlerPin() && a.bindingIdentity == b.bindingIdentity && a.resourceCheck == b.resourceCheck && reflect.DeepEqual(a.policy, b.policy)
		}) {
			continue
		}
		var replacement *activeHandler
		if err == nil {
			replacement, err = p.buildSelectedHandler(ctx, current.source, b, defs)
		}
		if err != nil {
			removed := slices.ContainsFunc(current.definitions, func(d definition) bool { _, present := b.componentHeads[d.reportID]; return !present })
			if (candidate && !removed) || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return fmt.Errorf("prepare published readers for %s: %w", name, err)
			}
			// On recovery a removed or unauthorized source must not retain its previous reader.
			p.handlers.checks[name] = "Verification failed"
		}
		if b.stagedHandlers == nil {
			b.stagedHandlers = map[string]*activeHandler{}
		}
		b.stagedHandlers[name] = replacement
	}
	return nil
}
func (b *reportBuild) discardStagedHandlers(ctx context.Context) error {
	var err error
	for _, h := range b.stagedHandlers {
		if h != nil {
			err = errors.Join(err, h.manager.Shutdown(context.WithoutCancel(ctx)))
		}
	}
	b.stagedHandlers = nil
	return err
}
