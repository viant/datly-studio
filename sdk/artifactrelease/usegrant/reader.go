// Package usegrant checks committed release component bindings from Studio's
// shared database. It is safe for the separate Studio API process: no runtime
// Publisher memory, browser-selected scope, or permanent component ACL row is
// treated as release authority.
package usegrant

import (
	"context"
	"errors"
	"reflect"

	"github.com/viant/authz"
	sdkrelease "github.com/viant/datly-studio/sdk/artifactrelease"
	releasevalue "github.com/viant/datly-studio/sdk/artifactrelease/value"
	"github.com/viant/forge/backend/artifactcohort"
	contract "github.com/viant/forge/backend/artifactrelease"
)

type SelectionStore interface {
	ActiveSelections(context.Context) ([]releasevalue.ActiveSelection, error)
	Channel(context.Context, contract.Key) (contract.Channel, error)
}

type Reader struct {
	Store             SelectionStore
	Scope             releasevalue.Scope
	VerifyScope       func(context.Context) (releasevalue.Scope, error)
	Provider          authz.Provider
	Decisions         authz.DecisionProvider
	NamedDocuments    func(context.Context, []authz.NamedReference) ([]authz.Document, error)
	FenceDependencies func(context.Context, []authz.NamedDependency) error
	// RootAvailable checks the producer's committed archive/publication state
	// from shared storage, so a retained immutable bundle cannot revive a
	// withdrawn root in the separate SDK process.
	RootAvailable func(context.Context, artifactcohort.RootRef) error
	// NativeConstraints retains explicit component deny, account/entity scope,
	// and row predicates. A producer may return deny for unsupported bounds.
	NativeConstraints func(context.Context, releasevalue.ComponentBinding, string) error
}

func (r *Reader) Allowed(ctx context.Context, componentID, revision, permission string) (bool, error) {
	if r == nil || r.Store == nil || r.VerifyScope == nil || r.Provider == nil || r.NamedDocuments == nil || r.FenceDependencies == nil || r.RootAvailable == nil || r.NativeConstraints == nil || ctx == nil || ctx.Err() != nil || componentID == "" || (permission != "view" && permission != "run") || permission == "run" && revision == "" {
		return false, contract.ErrInvalid
	}
	actual, err := r.VerifyScope(ctx)
	if err != nil {
		return false, err
	}
	if actual != r.Scope {
		return false, contract.ErrInvalid
	}
	allowed, err := r.allowedIn(ctx, r.Store, componentID, revision, permission)
	if err != nil || allowed {
		return allowed, err
	}
	if provider, ok := r.Store.(interface {
		NamespaceReleaseStore() sdkrelease.ReleaseStore
	}); ok {
		return r.allowedIn(ctx, provider.NamespaceReleaseStore(), componentID, revision, permission)
	}
	return false, nil
}

func (r *Reader) allowedIn(ctx context.Context, store SelectionStore, componentID, revision, permission string) (bool, error) {
	selections, err := store.ActiveSelections(ctx)
	if err != nil {
		return false, err
	}
	for _, selected := range selections {
		channel, bundle, bindings := selected.Channel, selected.Bundle, selected.Bindings
		if !r.Scope.Owns(channel.Key) {
			return false, contract.ErrInvalid
		}
		matched := false
		for _, binding := range bindings {
			if binding.ComponentID != componentID || revision != "" && binding.ComponentRevision != revision {
				continue
			}
			if availableErr := r.RootAvailable(ctx, binding.Root); availableErr != nil {
				if errors.Is(availableErr, authz.ErrDenied) || errors.Is(availableErr, artifactcohort.ErrDenied) {
					continue
				}
				return false, availableErr
			}
			if readErr := r.NativeConstraints(ctx, binding, permission); readErr != nil {
				if errors.Is(readErr, authz.ErrDenied) {
					continue
				}
				return false, readErr
			}
			matched = true
			break
		}
		if !matched {
			continue
		}
		persisted := selected.Dependencies
		if len(persisted) == 0 {
			continue
		}
		if readErr := r.FenceDependencies(ctx, persisted); readErr != nil {
			if errors.Is(readErr, contract.ErrConflict) || errors.Is(readErr, authz.ErrDenied) {
				continue
			}
			return false, readErr
		}

		docs, readErr := r.NamedDocuments(ctx, channel.Policies)
		if readErr != nil {
			return false, readErr
		}
		compiled, readErr := contract.CompileCohorts(ctx, channel, bundle, docs)
		if readErr != nil {
			if errors.Is(readErr, contract.ErrConflict) || errors.Is(readErr, contract.ErrInvalid) || errors.Is(readErr, authz.ErrDenied) {
				continue
			}
			return false, readErr
		}
		if !reflect.DeepEqual(compiled.Dependencies, persisted) {
			continue
		}
		policyStore, readErr := authz.NewStaticStore(compiled.Policies)
		if readErr != nil {
			return false, readErr
		}
		service := &authz.Service{Store: policyStore, Provider: r.Provider, Decisions: r.Decisions}
		for _, cohort := range compiled.Cohorts {
			decision, _, observed, decisionErr := service.AuthorizeWithStatus(ctx, authz.Request{Resource: cohort.PolicyResource, Action: artifactcohort.PolicyAction})
			if errors.Is(decisionErr, authz.ErrDenied) || errors.Is(decisionErr, authz.ErrIdentityDenied) {
				continue
			}
			if decisionErr != nil {
				return false, decisionErr
			}
			if observed != int64(channel.Revision) || decision.Bounded {
				return false, contract.ErrBoundedMembership
			}
			if readErr = r.FenceDependencies(ctx, persisted); readErr != nil {
				return false, readErr
			}
			for _, binding := range bindings {
				if binding.ComponentID == componentID && (revision == "" || binding.ComponentRevision == revision) {
					if availableErr := r.RootAvailable(ctx, binding.Root); availableErr != nil {
						return false, availableErr
					}
				}
			}
			// Policy heads can remain unchanged while a channel moves to another
			// bundle. Fence the exact committed selection as well as its policy.
			current, readErr := store.Channel(ctx, channel.Key)
			if readErr != nil {
				return false, readErr
			}
			if !reflect.DeepEqual(current, channel) {
				return false, contract.ErrConflict
			}
			return true, nil
		}
	}
	return false, nil
}
