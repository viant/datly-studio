package host

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/viant/datly-studio/audit"
	"github.com/viant/datly-studio/sdk"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/viant/datly-studio/runtime/namespacemcp"
	dexec "github.com/viant/datly/exec"
	mcpserver "github.com/viant/datly/mcp/server"
	"github.com/viant/mcp-protocol/schema"
)

// NamespaceFactory builds an independent runtime manager for each namespace.
// The returned source owns its runtime resources and closes after listener drain.
func NamespaceFactory(base Config) namespacemcp.Factory {
	return func(ctx context.Context, endpoint namespacemcp.Endpoint) (mcpserver.Config, error) {
		config := namespaceRuntimeConfig(base, endpoint)
		runtime, err := New(ctx, config)
		if err != nil {
			return mcpserver.Config{}, err
		}
		if !namespacemcp.DeferredInitialLoad(ctx, endpoint.NamespaceID) {
			if err = runtime.Reload(ctx, 0); err != nil {
				_ = runtime.Close(context.Background())
				return mcpserver.Config{}, err
			}
		}
		var forgeHandler http.Handler
		if runtime.config.ForgeProvider != nil {
			forgeHandler, err = runtime.forgeProviderHTTP(ctx)
			if err != nil {
				_ = runtime.Close(context.WithoutCancel(ctx))
				return mcpserver.Config{}, err
			}
		}
		return mcpserver.Config{Source: &namespaceRuntimeSource{runtime: runtime, endpoint: endpoint, forge: forgeHandler}, Implementation: schema.Implementation{Name: "datly-studio-namespace", Version: "1"}, Transport: mcpserver.TransportConfig{Kind: mcpserver.TransportStreamable, Address: endpoint.Address, CORS: config.MCP.CORS}}, nil
	}
}

// Public origins are deployment configuration, not listener addresses. Keep a
// configured origin unchanged; only local loopback listeners have a safe default.
func namespaceRuntimeConfig(base Config, endpoint namespacemcp.Endpoint) Config {
	config := base
	config.NamespaceID = endpoint.NamespaceID
	config.MCP.Address = endpoint.Address
	if config.Authentication.PublicMCPURL == "" {
		host, _, err := net.SplitHostPort(endpoint.Address)
		if err == nil && (strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()) {
			config.Authentication.PublicMCPURL = "http://" + endpoint.Address
		}
	}
	config.NamespaceMCPPath = strings.TrimSuffix(endpoint.Path, "/mcp")
	config.Authentication.Providers = maps.Clone(base.Authentication.Providers)
	config.Authentication.Components = maps.Clone(base.Authentication.Components)
	return config
}

type namespaceRuntimeSource struct {
	runtime  *Service
	forge    http.Handler
	endpoint namespacemcp.Endpoint
}

func (s *namespaceRuntimeSource) Pin(ctx context.Context) (context.Context, mcpserver.ServerService, error) {
	return s.runtime.manager.Pin(ctx)
}
func (s *namespaceRuntimeSource) PinSnapshot(ctx context.Context) (context.Context, mcpserver.ServerService, error) {
	return s.runtime.manager.PinSnapshot(ctx)
}
func (s *namespaceRuntimeSource) WrapHTTP(next http.Handler) http.Handler {
	if s.forge != nil {
		mux := http.NewServeMux()
		mux.Handle("/forge/", http.StripPrefix("/forge", s.forge))
		mux.Handle("/", next)
		next = mux
	}
	if wrap := s.runtime.config.NamespaceHTTPMiddleware; wrap != nil {
		next = wrap(s.endpoint, next)
	}
	return s.WrapNativeHTTP(next)
}

// WrapNativeHTTP protects the native transport independently of host composition.
func (s *namespaceRuntimeSource) WrapNativeHTTP(next http.Handler) http.Handler {
	if s.runtime.config.ToolCallAudit != nil {
		wrapped := s.runtime.config.ToolCallAudit.Wrap(next)
		next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			wrapped.ServeHTTP(w, r.WithContext(audit.WithNamespace(r.Context(), s.endpoint.NamespaceID)))
		})
	}
	return browserMCPCORS(s.runtime.config.MCP.CORS, s.runtime.oauthDiscovery(next))
}
func (s *namespaceRuntimeSource) Reload(ctx context.Context, generation int64) error {
	return s.runtime.Reload(ctx, generation)
}
func (s *namespaceRuntimeSource) Close(ctx context.Context) error { return s.runtime.Close(ctx) }

// The revision map belongs to the last successfully installed generation.
func (s *namespaceRuntimeSource) MatchesPublishedAssets(heads namespacemcp.AssetHeads) bool {
	s.runtime.diagnosticMu.RLock()
	active := s.runtime.publishedAssetHeads
	s.runtime.diagnosticMu.RUnlock()
	return active.Matches(heads)
}

func (s *namespaceRuntimeSource) RuntimeStatus() (string, int64) {
	return s.runtime.config.Authentication.DefaultMode, int64(s.runtime.manager.Revision())
}

func (s *namespaceRuntimeSource) RuntimeConnection(ctx context.Context) (json.RawMessage, error) {
	folder, uri, err := s.runtime.namespaceConnectionFolder(ctx)
	if err != nil {
		return nil, err
	}
	if folder == nil {
		return nil, fmt.Errorf("namespace connection export is not configured")
	}
	parsed, err := url.Parse(uri)
	if err != nil {
		return nil, err
	}
	data, err := fs.ReadFile(folder.FS, strings.TrimPrefix(parsed.Path, "/"))
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

func (s *namespaceRuntimeSource) InvalidatePublishedCacheView(ctx context.Context, reportID string, version int, routePath, view string) ([]dexec.CacheInvalidation, error) {
	return s.runtime.InvalidatePublishedCacheView(ctx, reportID, version, routePath, view)
}

func (s *namespaceRuntimeSource) RuntimeDiagnostics() []sdk.Diagnostic {
	return s.runtime.RuntimeDiagnostics()
}
