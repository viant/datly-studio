package host

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/handlercontrol"
	"github.com/viant/datly-studio/sdk/artifactrelease"
	"github.com/viant/datly-studio/sdk/artifactrelease/nativestore"
	"github.com/viant/datly-studio/sdk/artifactrelease/value"
	"github.com/viant/datly/application"
	release "github.com/viant/forge/backend/artifactrelease"
)

type activeHandler struct {
	definitions   []definition
	namespaceETag int64
	source        *registeredHandlerRevision
	manager       *application.Manager
}

func (g *componentToolGeneration) composeHandlers(ctx context.Context, strict bool) error {
	if len(g.handlers) == 0 {
		return nil
	}
	names := map[string]bool{}
	for _, t := range g.registry.ListRegisteredTools() {
		names[strings.ToLower(t.Name)] = true
	}
	for name, item := range g.handlers {
		lowered := strings.ToLower(name)
		if names[lowered] {
			// A new ordinary publication always wins over a managed tool on recovery.
			if strict {
				return fmt.Errorf("duplicate tool %q: %w", name, release.ErrConflict)
			}
			delete(g.handlers, name)
			g.host.componentTools.handlers.checks[name] = "Tool name already in use"
			continue
		}
		names[lowered] = true
		_, service, err := item.manager.PinSnapshot(ctx)
		if err != nil {
			return err
		}
		entry, ok := service.Registry().ToolRegistry.Get(name)
		if !ok || entry.Handler == nil {
			return fmt.Errorf("missing linked tool %q: %w", name, release.ErrInvalid)
		}
		// Preserve native metadata and use the same generation pin as released components.
		tool := *entry
		tool.Handler = g.call
		g.registry.RegisterTool(&tool)
	}
	return nil
}

func (h *handlerCatalog) releaseStore(actor string) (artifactrelease.ReleaseStore, error) {
	store, err := nativestore.New(h.store, h.scope, func(context.Context) (string, error) { return actor, nil })
	if err != nil {
		return nil, err
	}
	return store.NamespaceReleaseStore(), nil
}
func (h *handlerCatalog) selections(ctx context.Context, store artifactrelease.ReleaseStore) (map[string]value.ActiveSelection, error) {
	selected, err := store.ChannelSelections(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[string]value.ActiveSelection, len(selected))
	for _, item := range selected {
		result[item.Channel.Key.Name] = item
	}
	return result, nil
}
func selectedVersion(selection value.ActiveSelection) uint64 {
	// Canonical bundle order places the MCP root after its pinned component roots.
	last := len(selection.Bundle.Roots) - 1
	if last < 0 || selection.Bundle.Roots[last].Kind != "mcp" {
		return 0
	}
	return selection.Bundle.Roots[last].Version
}

func (h *handlerCatalog) list(selected map[string]value.ActiveSelection, current *componentToolGeneration) []handlercontrol.Row {
	result := make([]handlercontrol.Row, 0, len(h.names))
	for _, name := range h.names {
		active := selected[name]
		row := handlercontrol.Row{Name: name, ActiveRevision: selectedVersion(active), ChannelRevision: active.Channel.Revision, Verification: h.checks[name]}
		for _, candidate := range h.byName[name] {
			info := candidate.info
			info.Readers = slices.Clone(info.Readers)
			info.ReaderRoutes = slices.Clone(info.ReaderRoutes)
			row.Revisions = append(row.Revisions, info)
			row.AvailableRevision = max(row.AvailableRevision, info.Revision)
		}
		slices.SortFunc(row.Revisions, func(a, b handlercontrol.Revision) int {
			if a.Revision > b.Revision {
				return -1
			}
			if a.Revision < b.Revision {
				return 1
			}
			return 0
		})
		if item := current.handlers[name]; item != nil {
			row.ServingRevision = item.source.info.Revision
			for _, reader := range item.definitions {
				row.ServingReaders = append(row.ServingReaders, reader.handlerPin())
			}
		}
		if row.Verification == "" {
			row.Verification = "Not verified"
		}
		result = append(result, row)
	}
	return result
}

// Reuse the native namespace release graph. A handler channel contains only
// an immutable MCP root or the standard explicit inactive bundle. It does not
// publish a public audience into the application's release catalog.
func (s *namespaceRuntimeSource) ManageHandlers(ctx context.Context, req handlercontrol.Request) ([]handlercontrol.Row, error) {
	if s == nil || s.runtime == nil || s.runtime.config.NamespaceID != req.NamespaceID {
		return nil, release.ErrInvalid
	}
	p := s.runtime.componentTools
	if p != nil && p.handlerErr != nil {
		return nil, errors.Join(handlercontrol.ErrUnavailable, p.handlerErr)
	}
	if p == nil || p.handlers == nil {
		if req.Action == "list" {
			return []handlercontrol.Row{}, nil
		}
		return nil, release.ErrInvalid
	}
	h := p.handlers
	if req.OwnerID != h.scope.Account || req.Namespace != h.scope.Namespace || req.Actor == "" && req.Action != "sync" {
		return nil, release.ErrInvalid
	}
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.closed || p.active == nil || p.failure != nil {
		return nil, handlercontrol.ErrUnavailable
	}
	store, err := h.releaseStore(req.Actor)
	if err != nil {
		return nil, err
	}
	selected, err := h.selections(ctx, store)
	if err != nil {
		return nil, err
	}
	if req.Action == "list" {
		return h.list(selected, p.active), nil
	}
	if req.Action == "sync" {
		return nil, p.syncHandlers(ctx, selected)
	}
	if len(h.byName[req.Name]) == 0 {
		return nil, release.ErrInvalid
	}
	sel, exists := selected[req.Name]
	current := sel.Channel
	if current.Revision != req.Expected {
		return nil, release.ErrConflict
	}
	if !exists {
		key := release.Key{Tenant: h.scope.Tenant, Account: h.scope.Account, Workspace: h.scope.Workspace, Namespace: h.scope.Namespace, Scope: release.ScopeNamespace, Name: req.Name}
		candidate := h.byName[req.Name][req.Revision]
		if candidate == nil || req.Action != "activate" {
			return nil, release.ErrInvalid
		}
		current, err = release.NewChannel(key, "Linked MCP handler", []authz.NamedReference{candidate.policy})
		if err != nil {
			return nil, err
		}
	}
	var bundle release.Bundle
	var target *registeredHandlerRevision
	switch req.Action {
	case "deactivate":
		if selectedVersion(sel) == 0 || req.Revision != 0 {
			return nil, release.ErrConflict
		}
		bundle, err = release.InactiveBundle(req.Namespace)
		if err != nil {
			return nil, err
		}
	case "activate", "rollback":
		target = h.byName[req.Name][req.Revision]
		if target == nil {
			return nil, release.ErrInvalid
		}
		bundle = target.bundle
		if selectedVersion(sel) == req.Revision && current.ActiveBundleHash != bundle.Hash {
			return nil, release.ErrConflict
		}
		if req.Action == "rollback" {
			history, e := store.History(ctx, current.Key)
			if e != nil {
				return nil, e
			}
			if !slices.ContainsFunc(history, func(item value.HistoryEntry) bool {
				return item.Status == "applied" && item.Next.ActiveBundleHash == bundle.Hash && item.Next.Revision < current.Revision
			}) {
				return nil, release.ErrConflict
			}
		}
	default:
		return nil, release.ErrInvalid
	}
	policies := current.Policies
	if target != nil {
		policies = []authz.NamedReference{target.policy}
	}
	next, err := release.PrepareChannelUpdate(current, req.Expected, current.Description, policies, bundle)
	if err != nil {
		return nil, err
	}
	if !exists {
		if err = store.CreateChannel(ctx, current); err != nil {
			return nil, fmt.Errorf("create handler channel: %w", err)
		}
	}
	if err = store.PutBundle(ctx, bundle); err != nil {
		return nil, fmt.Errorf("store handler revision: %w", err)
	}
	op, err := store.StageRevision(ctx, current, next, bundle)
	if err != nil {
		return nil, fmt.Errorf("stage handler revision: %w", err)
	}
	started := time.Now()
	generation, err := p.withHandler(ctx, req.Name, target)
	if err != nil {
		h.checks[req.Name] = "Verification failed"
		slog.WarnContext(ctx, "handler publication rejected", "operationId", op, "phase", "prepare", "handler", req.Name, "revision", req.Revision, "namespaceId", req.NamespaceID, "elapsedMs", time.Since(started).Milliseconds(), "errorType", fmt.Sprintf("%T", err))
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return nil, errors.Join(err, store.FailRevision(cleanup, current.Key, current.Revision, op, "verification_failed"))
	}
	if err = store.CompleteRevision(ctx, current.Key, current.Revision, op); err != nil {
		return nil, errors.Join(fmt.Errorf("commit handler activation, read back the channel before retrying: %w", err), generation.retire(ctx, p.active))
	}
	p.installHandlers(ctx, generation)
	slog.InfoContext(ctx, "handler publication applied", "namespaceId", req.NamespaceID, "handler", req.Name, "operation", req.Action, "revision", req.Revision, "channelRevision", next.Revision, "operationId", op, "elapsedMs", time.Since(started).Milliseconds())
	h.checks[req.Name] = "Verified"
	if target == nil {
		h.checks[req.Name] = "Deactivated"
	}
	selected[req.Name] = value.ActiveSelection{Channel: next, Bundle: bundle}
	return h.list(selected, p.active), nil
}

func (p *componentTools) withHandler(ctx context.Context, name string, target *registeredHandlerRevision) (*componentToolGeneration, error) {
	current := p.active
	next := *current
	next.handlers = maps.Clone(current.handlers)
	if next.handlers == nil {
		next.handlers = map[string]*activeHandler{}
	}
	delete(next.handlers, name)
	if target != nil {
		item, err := p.prepareSelectedHandler(ctx, target, next.baseReports)
		if err != nil {
			return nil, err
		}
		next.handlers[name] = item
	}
	next.byName = map[string]string{}
	next.reports = reportIndex{}
	if err := next.compose(ctx); err != nil {
		return nil, errors.Join(err, next.retire(ctx, current))
	}
	if err := next.composeHandlers(ctx, true); err != nil {
		return nil, errors.Join(err, next.retire(ctx, current))
	}
	return &next, nil
}
func (p *componentTools) installHandlers(ctx context.Context, next *componentToolGeneration) {
	p.mu.Lock()
	old := p.active
	p.active = next
	p.mu.Unlock()
	if err := old.retire(ctx, next); err != nil {
		slog.WarnContext(ctx, "retire previous handler generation", "namespaceId", p.service.config.NamespaceID, "errorType", fmt.Sprintf("%T", err))
	}
}
func (p *componentTools) syncHandlers(ctx context.Context, selected map[string]value.ActiveSelection) error {
	var failures error
	for _, name := range p.handlers.names {
		sel := selected[name]
		old := p.active.handlers[name]
		if old != nil && old.source.bundle.Hash == sel.Channel.ActiveBundleHash && slices.Equal(sel.Channel.Policies, []authz.NamedReference{old.source.policy}) {
			continue
		}
		version := selectedVersion(sel)
		target := p.handlers.byName[name][version]
		if version > 0 && (target == nil || target.bundle.Hash != sel.Channel.ActiveBundleHash || !slices.Equal(sel.Channel.Policies, []authz.NamedReference{target.policy})) {
			target = nil
			p.handlers.checks[name] = "Unavailable on this host"
			failures = errors.Join(failures, fmt.Errorf("unavailable handler %s v%d: %w", name, version, release.ErrConflict))
		}
		if old == nil && target != nil && p.handlers.checks[name] == "Tool name already in use" {
			if _, occupied := p.active.registry.ToolRegistry.Get(name); occupied {
				continue
			}
		}
		if old == nil && target == nil {
			continue
		}
		next, err := p.withHandler(ctx, name, target)
		if err != nil {
			p.handlers.checks[name] = "Verification failed"
			failures = errors.Join(failures, err)
			continue
		}
		p.installHandlers(ctx, next)
		if target != nil {
			p.handlers.checks[name] = "Verified"
		} else if version == 0 {
			p.handlers.checks[name] = "Deactivated"
		}
	}
	return failures
}
func (p *componentTools) finishComposition(ctx context.Context, next, old *componentToolGeneration) error {
	if p.handlers == nil {
		return next.compose(ctx)
	}
	if old != nil {
		next.handlers = maps.Clone(old.handlers)
		for name, item := range next.baseReports.stagedHandlers {
			if item == nil {
				delete(next.handlers, name)
			} else {
				next.handlers[name] = item
			}
		}
		next.baseReports.stagedHandlers = nil
	} else {
		store, err := p.handlers.releaseStore("")
		if err != nil {
			return err
		}
		selected, err := p.handlers.selections(ctx, store)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.ErrorContext(ctx, "handler publication recovery unavailable", "namespaceId", p.service.config.NamespaceID, "errorType", fmt.Sprintf("%T", err))
			return next.compose(ctx)
		}
		next.handlers = map[string]*activeHandler{}
		for _, name := range p.handlers.names {
			sel := selected[name]
			if v := selectedVersion(sel); v != 0 {
				target := p.handlers.byName[name][v]
				if target == nil || target.bundle.Hash != sel.Channel.ActiveBundleHash || !slices.Equal(sel.Channel.Policies, []authz.NamedReference{target.policy}) {
					p.handlers.checks[name] = "Unavailable on this host"
					continue
				}
				item, e := p.prepareSelectedHandler(ctx, target, next.baseReports)
				if e != nil {
					p.handlers.checks[name] = "Verification failed"
					continue
				}
				next.handlers[name] = item
				p.handlers.checks[name] = "Verified"
			}
		}
	}
	if err := next.compose(ctx); err != nil {
		return err
	}
	before := maps.Clone(next.handlers)
	err := next.composeHandlers(ctx, false)
	for name, item := range before {
		if next.handlers[name] == nil && (old == nil || old.handlers[name] != item) {
			err = errors.Join(err, item.manager.Shutdown(context.WithoutCancel(ctx)))
		}
	}
	return err
}
