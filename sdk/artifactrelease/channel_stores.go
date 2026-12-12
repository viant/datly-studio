package artifactrelease

import (
	"context"
	contract "github.com/viant/forge/backend/artifactrelease"
)

// Both channel families project under one gate. A legacy store that lacks a
// namespace family retains its existing single-scope behavior.
type channelStores struct {
	ReleaseStore
	namespace ReleaseStore
}

func (s *channelStores) forScope(scope string) (ReleaseStore, error) {
	switch scope {
	case "", contract.ScopeGlobal:
		return s.ReleaseStore, nil
	case contract.ScopeNamespace:
		if s.namespace != nil {
			return s.namespace, nil
		}
	}
	return nil, contract.ErrInvalid
}

// A committed local pointer owns this namespace even when its policy or
// artifacts are unavailable. Unpublished channel rows never select a family.
func (s *channelStores) effectiveSelections(ctx context.Context) ([]ActiveSelection, error) {
	if s.namespace != nil {
		local, err := s.namespace.ActiveSelections(ctx)
		if err != nil || len(local) != 0 {
			return local, err
		}
	}
	return s.ReleaseStore.ActiveSelections(ctx)
}

func (s *channelStores) Pending(ctx context.Context) ([]contract.PendingRevision, error) {
	rows, err := s.ReleaseStore.Pending(ctx)
	if err != nil || s.namespace == nil {
		return rows, err
	}
	local, err := s.namespace.Pending(ctx)
	if err != nil {
		return nil, err
	}
	return append(rows, local...), nil
}

func (s *channelStores) CompleteRevision(ctx context.Context, key contract.Key, revision uint64, id string) error {
	store, err := s.forScope(key.Scope)
	if err != nil {
		return err
	}
	return store.CompleteRevision(ctx, key, revision, id)
}

func (s *channelStores) FailRevision(ctx context.Context, key contract.Key, revision uint64, id, code string) error {
	store, err := s.forScope(key.Scope)
	if err != nil {
		return err
	}
	return store.FailRevision(ctx, key, revision, id, code)
}

func (s *channelStores) StageRevision(ctx context.Context, current, next contract.Channel, bundle contract.Bundle) (string, error) {
	store, err := s.forScope(current.Key.Scope)
	if err != nil {
		return "", err
	}
	return store.StageRevision(ctx, current, next, bundle)
}
