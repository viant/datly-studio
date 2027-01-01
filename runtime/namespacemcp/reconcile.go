package namespacemcp

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	nschange "github.com/viant/datly-studio/studio/namespaces/change"
	dexec "github.com/viant/datly/exec"
	druntime "github.com/viant/datly/runtime"
)

type Change struct {
	NamespaceID string    `json:"namespaceId"`
	Status      string    `json:"status"`
	Endpoint    *Endpoint `json:"endpoint,omitempty"`
	Message     string    `json:"message,omitempty"`
	Cause       error     `json:"-"`
}

type Reconciler struct {
	// Last complete poll, independent of the directory refreshed by local writes.
	// Only Apply owns this snapshot, serialized by mu.
	previous       map[string]Definition
	assetRuntime   *druntime.Runtime
	assetTarget    dexec.ComponentTarget
	assetInterval  time.Duration
	nextAssetCheck time.Time
	Manager        *Manager
	Definitions    Definitions
	Index          *DefinitionIndex
	mu             sync.Mutex
	pending        map[string]nschange.Identity
}

// Apply reads a complete persisted snapshot before changing any listeners.
// One listener failure does not stop reconciliation of independent namespaces.
func (r *Reconciler) Apply(ctx context.Context) ([]Change, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Manager == nil || r.Definitions == nil {
		return nil, fmt.Errorf("namespace manager and definitions are required")
	}
	// Do not hold a manager lock during database I/O. Lifecycle operations can
	// commit while this snapshot loads; their per-namespace revisions fence it.
	r.Manager.mu.Lock()
	revisions := make(map[string]uint64, len(r.Manager.configurationRevisions))
	for id, revision := range r.Manager.configurationRevisions {
		revisions[id] = revision
	}
	r.Manager.mu.Unlock()
	definitions, err := r.Definitions.Load(ctx)
	if err != nil {
		return nil, err
	}
	desired := map[string]Definition{}
	for _, definition := range definitions {
		decoded, err := hex.DecodeString(definition.NamespaceID)
		if err != nil || len(decoded) != 32 || strings.ToLower(definition.NamespaceID) != definition.NamespaceID || definition.Port < 0 || definition.Port > 65535 {
			return nil, fmt.Errorf("invalid persisted namespace MCP configuration")
		}
		if _, exists := desired[definition.NamespaceID]; exists {
			return nil, fmt.Errorf("duplicate persisted namespace identity")
		}
		definition.AllowedRoles = slices.Clone(definition.AllowedRoles)
		desired[definition.NamespaceID] = definition
	}
	r.Manager.mu.Lock()
	// An operation committed after the database snapshot began owns the newer
	// namespace state. Do not replace its metadata with that older snapshot.
	currentSnapshot := true
	for id, revision := range r.Manager.configurationRevisions {
		if revisions[id] != revision {
			currentSnapshot = false
			break
		}
	}
	var prior map[string]Definition
	if currentSnapshot {
		prior, r.previous = r.previous, desired
		if r.Index != nil {
			r.Index.Replace(definitions)
		}
	}
	current := map[string]int{}
	checkAssets := r.assetRuntime != nil && !time.Now().Before(r.nextAssetCheck)
	var checkIDs []string
	var sources map[string]func(AssetHeads) bool
	if checkAssets {
		sources = make(map[string]func(AssetHeads) bool)
	}
	for id, entry := range r.Manager.entries {
		current[id] = entry.requestedPort
		if checkAssets && entry.matchesAssetHeads != nil && desired[id].Enabled && desired[id].Port == entry.requestedPort {
			sources[id] = entry.matchesAssetHeads
			checkIDs = append(checkIDs, id)
		}
	}
	r.Manager.mu.Unlock()
	// Observe only confirmed snapshots,
	// including disabled namespaces, and never invoke host code under the manager lock.
	if prior != nil {
		for id, old := range prior {
			next, ok := desired[id]
			if !ok || !sameDefinition(old, next) {
				r.queueNamespace(old)
			}
		}
		for id, next := range desired {
			if _, ok := prior[id]; !ok {
				r.queueNamespace(next)
			}
		}
	}
	var refresh map[string]bool
	var failures error
	// A replacement must drop the entire handler, including sessions, even
	// when the port and every published version number are reused.
	for id, old := range prior {
		next, ok := desired[id]
		if !ok || !next.Enabled || sameInstance(old, next) {
			continue
		}
		if _, running := current[id]; !running {
			continue
		}
		expected := revisions[id]
		err := r.Manager.stopManaged(ctx, id, nil, &expected)
		if errors.Is(err, errSnapshotSuperseded) {
			continue
		}
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("drain replaced namespace %s: %w", id, err))
		}
		revisions[id]++
		delete(current, id)
		delete(sources, id)
	}
	if len(r.pending) > 0 {
		batch := make([]nschange.Identity, 0, len(r.pending))
		for _, item := range r.pending {
			batch = append(batch, item)
		}
		sort.Slice(batch, func(i, j int) bool { return batch[i].NamespaceID < batch[j].NamespaceID })
		if err := nschange.Notify(ctx, batch); err != nil {
			failures = errors.Join(failures, err)
		} else {
			r.pending = nil
		}
	}
	if checkAssets {
		heads, loadErr := r.publishedAssetHeads(ctx, checkIDs)
		if loadErr != nil {
			failures = errors.Join(failures, loadErr)
		} else {
			refresh = make(map[string]bool)
			for _, id := range checkIDs {
				if desiredHead, ok := heads[id]; ok && sources[id] != nil && !sources[id](desiredHead) {
					refresh[id] = true
				}
			}
		}
		r.nextAssetCheck = time.Now().Add(r.assetInterval)
	}
	ids := map[string]bool{}
	for id := range desired {
		ids[id] = true
	}
	for id := range current {
		ids[id] = true
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	var changes []Change
	for _, id := range ordered {
		definition, present := desired[id]
		oldPort, running := current[id]
		change := Change{NamespaceID: id}
		revision := revisions[id]
		if _, pending := r.pending[id]; !present || !definition.Enabled || pending {
			if !running {
				continue
			}
			err = r.Manager.stopManaged(ctx, id, nil, &revision)
			change.Status = "stopped"
		} else {
			var endpoint Endpoint
			if running && oldPort != definition.Port {
				endpoint, err = r.Manager.start(ctx, id, definition.Port, true, nil, nil, &revision)
				change.Status = "rebound"
			} else if refresh[id] {
				// The same per-namespace lock and snapshot fence guard local publications.
				var generation int64
				endpoint, err = r.Manager.start(ctx, id, definition.Port, false, nil, &generation, &revision)
				change.Status = "reloaded"
			} else {
				endpoint, err = r.Manager.start(ctx, id, definition.Port, false, nil, nil, &revision)
				change.Status = "ready"
			}
			if endpoint.NamespaceID != "" {
				change.Endpoint = &endpoint
			}
		}
		if errors.Is(err, errSnapshotSuperseded) {
			continue // A newer operation owns this namespace; other namespaces still converge.
		}
		if err != nil {
			change.Status = "failed"
			change.Message = "Namespace MCP endpoint could not be updated"
			change.Cause = err
			if endpoint, ok := r.Manager.Get(id); ok {
				change.Endpoint = &endpoint
			}
			failures = errors.Join(failures, fmt.Errorf("namespace %s: %w", id, err))
		}
		changes = append(changes, change)
	}
	return changes, failures
}

func (r *Reconciler) queueNamespace(d Definition) {
	if r.pending == nil {
		r.pending = make(map[string]nschange.Identity)
	}
	r.pending[d.NamespaceID] = nschange.Identity{NamespaceID: d.NamespaceID, OwnerID: d.OwnerID, Name: d.Name}
}

func sameInstance(a, b Definition) bool {
	return a.RowID == b.RowID && a.CreatedAt.Equal(b.CreatedAt) && a.Name == b.Name && a.OwnerID == b.OwnerID
}

func sameDefinition(a, b Definition) bool {
	return sameInstance(a, b) && a.ETag == b.ETag && a.UpdatedAt.Equal(b.UpdatedAt) &&
		a.Active == b.Active && a.Enabled == b.Enabled && a.Port == b.Port &&
		a.Visibility == b.Visibility && slices.Equal(a.AllowedRoles, b.AllowedRoles)
}
