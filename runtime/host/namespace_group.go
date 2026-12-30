package host

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/viant/datly-studio/internal/handlercontrol"
	"github.com/viant/datly-studio/internal/predicatepolicy"
	"github.com/viant/datly-studio/runtime/namespacemcp"
)

// NamespaceGroup owns the persisted-namespace MCP mode. It starts no global
// catalog. Shared listeners route only through explicit namespace paths.
type NamespaceGroup struct {
	handlerSync     []handlercontrol.Request
	handlerInterval time.Duration
	DB              *sql.DB
	Definitions     *namespacemcp.DefinitionIndex
	Listeners       *namespacemcp.Manager
	reconciler      *namespacemcp.Reconciler
	adminServer     *http.Server
	failureMu       sync.RWMutex
	failures        map[string]error
	runtimePolicies *predicatepolicy.RuntimePolicies
}

func NewNamespaceGroup(ctx context.Context, config Config) (*NamespaceGroup, error) {
	if config.runtimePolicies == nil {
		config.runtimePolicies = &predicatepolicy.RuntimePolicies{}
	}
	if config.NamespaceID != "" {
		return nil, fmt.Errorf("namespace group configuration cannot pin one namespace")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	db, err := sql.Open(config.Studio.Driver, config.Studio.DSN)
	if err != nil {
		return nil, err
	}
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	definitions := namespacemcp.SQLDefinitions{DB: db}
	config.namespaceDefinitions = &namespacemcp.DefinitionIndex{}
	var manager *namespacemcp.Manager
	if config.NamespaceMCPMode == "shared" {
		manager, err = namespacemcp.NewShared(NamespaceFactory(config), config.MCP.Address)
	} else {
		manager, err = namespacemcp.New(NamespaceFactory(config))
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	reconciler, err := namespacemcp.NewReconciler(manager, definitions, config.namespaceDefinitions, config.AssetSyncInterval)
	if err != nil {
		return nil, errors.Join(err, manager.Close(ctx), db.Close())
	}
	g := &NamespaceGroup{DB: db, Definitions: config.namespaceDefinitions, Listeners: manager, runtimePolicies: config.runtimePolicies, reconciler: reconciler, handlerInterval: config.ReleaseSyncInterval}
	if g.handlerInterval == 0 {
		g.handlerInterval = 2 * time.Second
	}
	for id, packages := range config.CustomHandlers {
		if len(packages) > 0 {
			g.handlerSync = append(g.handlerSync, handlercontrol.Request{NamespaceID: id, OwnerID: packages[0].OwnerID, Namespace: packages[0].Namespace, Action: "sync"})
		}
	}
	return g, nil
}
func (g *NamespaceGroup) StartAdmin(address, token string) error {
	if token == "" {
		return fmt.Errorf("namespace runtime admin token is required")
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	server := hardenedHTTPServer(listener.Addr().String(), g.AdminHandler(token))
	g.adminServer = server
	go func() { _ = server.Serve(listener) }()
	return nil
}
func (g *NamespaceGroup) Reconcile(ctx context.Context) ([]namespacemcp.Change, error) {
	changes, err := g.reconciler.Apply(ctx)
	// Preserve the last known failures if reading the desired state itself failed.
	if changes != nil || err == nil {
		failures := make(map[string]error)
		for _, change := range changes {
			if change.Cause != nil {
				failures[change.NamespaceID] = change.Cause
			}
		}
		g.failureMu.Lock()
		g.failures = failures
		g.failureMu.Unlock()
	}
	return changes, err
}

// RuntimeFailure exposes the last reconciliation cause to trusted host control.
// Public callers must project it through the existing diagnostic policy.
func (g *NamespaceGroup) RuntimeFailure(namespaceID string) error {
	g.failureMu.RLock()
	defer g.failureMu.RUnlock()
	return g.failures[namespaceID]
}

// Run polls configuration after startup. Each read completes before listener
// changes, and transient failures leave existing namespace listeners available.
func (g *NamespaceGroup) Run(ctx context.Context, interval time.Duration, observe func([]namespacemcp.Change, error)) error {
	if interval <= 0 {
		return fmt.Errorf("namespace reconciliation interval must be positive")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var nextSync time.Time
	for {
		if ctx.Err() != nil {
			return nil
		}
		changes, err := g.Reconcile(ctx)
		if len(g.handlerSync) > 0 && err == nil && !time.Now().Before(nextSync) {
			nextSync = time.Now().Add(g.handlerInterval)
			for _, request := range g.handlerSync {
				if _, running := g.Listeners.Get(request.NamespaceID); !running {
					continue
				}
				if _, syncErr := g.Listeners.ManageHandlers(ctx, request); syncErr != nil {
					err = errors.Join(err, fmt.Errorf("sync namespace %s linked handlers: %w", request.NamespaceID, syncErr))
				}
			}
		}
		if observe != nil {
			observe(changes, err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
func (g *NamespaceGroup) Close(ctx context.Context) error {
	var adminErr error
	if g.adminServer != nil {
		adminErr = g.adminServer.Shutdown(ctx)
		if adminErr != nil {
			adminErr = errors.Join(adminErr, g.adminServer.Close())
		}
	}
	if g.reconciler != nil {
		adminErr = errors.Join(adminErr, g.reconciler.Close(ctx))
	}
	return errors.Join(adminErr, g.Listeners.Close(ctx), g.DB.Close())
}

// AdminAddress returns the reserved process-owned admin address after StartAdmin.
// Startup owns this value; callers must not race startup and shutdown.
func (g *NamespaceGroup) AdminAddress() string {
	if g == nil || g.adminServer == nil {
		return ""
	}
	return g.adminServer.Addr
}
