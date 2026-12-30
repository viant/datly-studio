package host

import (
	"context"
	"encoding/hex"
	"fmt"
	"github.com/viant/datly-studio/internal/predicatepolicy"
	"github.com/viant/datly-studio/runtime/reporting"
	"github.com/viant/datly-studio/studio/sourcevalidation"
	"github.com/viant/datly/constant"
	xcodec "github.com/viant/xdatly/codec"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/viant/datly-studio/audit"
	"github.com/viant/datly-studio/runtime/namespacemcp"
	sdkrelease "github.com/viant/datly-studio/sdk/artifactrelease"
	"github.com/viant/datly/application"
	"github.com/viant/datly/spec"
	"net/http"

	access "github.com/viant/authz"
	"github.com/viant/datly-studio/studio/codeccatalog"
	"github.com/viant/datly-studio/studio/predicatecatalog"
	"github.com/viant/forge/backend/artifactcohort"
	forgemcp "github.com/viant/forge/backend/provider"
	mcpprotocol "github.com/viant/mcp/server"
	"go.yaml.in/yaml/v3"
)

const LocalDevelopmentAdminToken = "datly-studio-local-runtime"

type Listener struct {
	Address string            `yaml:"Address"`
	CORS    *mcpprotocol.Cors `yaml:"CORS,omitempty"`
}
type Authentication struct {
	// ConnectionExport describes the Agently OAuth client registration. Secrets
	// remain in SCY; nil selects the existing consumer BFF for protected namespaces.
	ConnectionExport  *MCPConnectionExport               `yaml:"ConnectionExport,omitempty"`
	PublicMCPURL      string                             `yaml:"PublicMCPURL"`
	Providers         map[string]OAuthProvider           `yaml:"Providers"`
	Components        map[string]ComponentAuthentication `yaml:"Components"`
	DefaultMode       string                             `yaml:"DefaultMode"`
	CertURL           string                             `yaml:"CertURL"`
	Issuer            string                             `yaml:"Issuer"`
	Audience          string                             `yaml:"Audience"`
	Audiences         []string                           `yaml:"Audiences,omitempty"`
	SkipAudienceCheck bool                               `yaml:"SkipAudienceCheck,omitempty"`
}

type MCPConnectionExport struct {
	Provider        string   `yaml:"Provider"`
	ClientConfigURL string   `yaml:"ClientConfigURL"`
	RedirectURI     string   `yaml:"RedirectURI,omitempty"`
	Scopes          []string `yaml:"Scopes,omitempty"`
}

type OAuthProvider struct {
	CertURL  string `yaml:"CertURL"`
	Issuer   string `yaml:"Issuer"`
	Audience string `yaml:"Audience"`
}

// ComponentAuthentication is a deployment-owned policy keyed by Studio report ID.
// Provider selects runtime credentials independently of Studio's author identity.
type ComponentAuthentication struct {
	Provider string   `yaml:"Provider"`
	Public   bool     `yaml:"Public"`
	Scopes   []string `yaml:"Scopes"`
}
type Studio struct {
	Driver string `yaml:"Driver"`
	DSN    string `yaml:"DSN"`
}
type Admin struct {
	Token string `yaml:"Token"`
}

// NamespaceBuildExtension composes host-owned components into one published
// namespace generation. The host owns authorization for added entry points and
// must retain the existing authorization for dynamic components. It may wrap
// Shutdown to release additional generation-owned resources, but must retain it.
// A handler uses its session's ComponentInvoker to call readers in this build;
// it must not capture a different manager or a mutable publication alias.
type NamespaceBuildExtension func(context.Context, *application.Build) error

// NamespaceBuildResolver selects a host-owned extension from the current
// namespace identity, allowing applications to resolve persisted configuration.
// Returning nil leaves the namespace generic. It is never populated by YAML.
type NamespaceBuildResolver func(context.Context, string) (NamespaceBuildExtension, error)

// NamespaceNativeBuildResolver optionally supplies the namespace's exact native
// component capability to trusted host assembly. It takes precedence over the
// ordinary resolver; explicit NamespaceBuildExtensions remain authoritative.
type NamespaceNativeBuildResolver func(context.Context, string, NativeComponentRuntime) (NamespaceBuildExtension, error)

// ReaderIdentity selects a managed reader across compatible publication revisions.
type ReaderIdentity struct{ Owner, Namespace, ReportID string }

type Config struct {
	// ReaderOutputTypes selects trusted package-qualified runtime types for embedded consumers.
	ReaderOutputTypes map[ReaderIdentity]string `yaml:"-" json:"-"`
	// CustomHandlers opts only exact namespace IDs into independent linked-tool publication.
	CustomHandlers       map[string][]HandlerPackage `yaml:"-" json:"-"`
	Reporting            reporting.Config            `yaml:"-" json:"-"`
	namespaceDefinitions *namespacemcp.DefinitionIndex
	runtimePolicies      *predicatepolicy.RuntimePolicies
	SourceValidator      sourcevalidation.Validator `yaml:"-" json:"-"`
	MCPToolNames         MCPToolNames               `yaml:"MCPToolNames"`
	// CodecFactory is a trusted embedding-host binding; it cannot be set by YAML or requests.
	CodecFactory xcodec.Factory   `yaml:"-"`
	Const        *constant.Values `yaml:"-"`
	// InProcess disables only the separate administration endpoint requirement.
	InProcess bool `yaml:"-"`
	// NamespaceHTTPMiddleware is a trusted embedding extension around a single
	// namespace transport. It must preserve authentication and namespace isolation.
	NamespaceHTTPMiddleware func(namespacemcp.Endpoint, http.Handler) http.Handler `yaml:"-"`

	// ReaderCaches supplies deployment-owned named cache settings. Authored DQL
	// selects a name; the embedding host owns cache locations and credentials.
	// Each namespace generation owns and drains its own native cache client pool.
	ReaderCaches map[string]*spec.CacheSettings `yaml:"-"`

	// NamespaceBuildExtensions are trusted, in-process extensions keyed by exact
	// namespace ID. No default or wildcard extension is applied. Other namespaces
	// retain the stock runtime. Extensions run only for published namespace builds,
	// never for authoring preview or isolated exact-version dispatch.
	NamespaceBuildExtensions map[string]NamespaceBuildExtension `yaml:"-"`
	// An explicit exact-ID extension takes precedence over the resolver.
	NamespaceBuildResolver       NamespaceBuildResolver       `yaml:"-"`
	NamespaceNativeBuildResolver NamespaceNativeBuildResolver `yaml:"-"`

	// ExactBuildDependencyResolver supplies trusted, internal dependencies only
	// for isolated dynamic exact-version dispatch. YAML and requests cannot set it.
	// Namespace extensions and normal publication never use this hook.
	ExactBuildDependencyResolver ExactBuildDependencyResolver `yaml:"-"`

	// ToolCallAudit is an optional host-owned asynchronous audit logger.
	// Nil disables capture; the host owns the sink and shutdown drain.
	ToolCallAudit *audit.Logger `yaml:"-"`
	// ModulePath supplies virtual dynamic package authority in a source-free deployment.
	ModulePath string `yaml:"ModulePath,omitempty"`
	// LinkedComponents are immutable application builds supplied by the embedding host.
	LinkedComponents []LinkedComponentSource `yaml:"-"`
	// ForgeProvider is an opt-in host extension. Studio does not own Forge
	// definitions or report schemas; the embedding process supplies them.
	ForgeProvider *forgemcp.PrimitiveProvider `yaml:"-"`
	// ArtifactCohorts is an opt-in, process-owned published catalog. It is never
	// loaded from authored YAML or browser values. The paired callback authorizes
	// the configured host service identity on the existing authenticated MCP.
	ArtifactCohorts       artifactcohort.Caller       `yaml:"-"`
	AuthorizeArtifactHost func(context.Context) error `yaml:"-"`
	// ReleaseManagement is a trusted, host-owned editor adapter. It derives
	// tenant/account/workspace and authoring rights from verified request state;
	// authored YAML and browser arguments cannot install or scope it.
	ReleaseManagement sdkrelease.Manager `yaml:"-"`
	// ComponentReleases supplies the managed namespace's read-only release view.
	ComponentReleases func(context.Context, string) (*ComponentReleases, error) `yaml:"-"`
	// AssetSyncInterval bounds how often running namespaces check remote asset publications. Zero selects five minutes.
	AssetSyncInterval time.Duration `yaml:"assetSyncInterval"`
	// ReleaseSyncInterval controls committed release reconciliation in a
	// process sharing the release SQL store. Zero uses the host's 2s default.
	// It is trusted host configuration, never an authored or browser setting.
	ReleaseSyncInterval time.Duration `yaml:"-"`
	// Forge configures the generic stock provider for operator-owned portable
	// window definitions. Reporting remains outside this host contract.
	Forge            *ForgeConfig          `yaml:"Forge,omitempty"`
	NamespaceID      string                `yaml:"NamespaceID,omitempty"`
	NamespaceMCPPath string                `yaml:"-"`
	NamespaceMCPMode string                `yaml:"NamespaceMCPMode,omitempty"`
	Access           *ResourceAccessConfig `yaml:"Access"`
	// DecisionProvider is supplied by the embedding process, never by YAML.
	DecisionProvider  access.DecisionProvider    `yaml:"-"`
	PredicatePackages []predicatecatalog.Package `yaml:"-"`
	CodecPackages     []codeccatalog.Package     `yaml:"-"`
	HTTP              Listener                   `yaml:"HTTP"`
	MCP               Listener                   `yaml:"MCP"`
	Authentication    Authentication             `yaml:"Authentication"`
	Studio            Studio                     `yaml:"Studio"`
	Admin             Admin                      `yaml:"Admin"`
	RootDir           string                     `yaml:"RootDir"`
}

type ResourceAccessConfig struct {
	// Provider is a trusted embedding-host identity binding, never YAML input.
	// When supplied, it owns verification and overrides file verifier settings.
	Provider          access.Provider            `yaml:"-"`
	Tenant            string                     `yaml:"Tenant"`
	Issuer            string                     `yaml:"Issuer"`
	Audience          string                     `yaml:"Audience"`
	Audiences         []string                   `yaml:"Audiences,omitempty"`
	SkipAudienceCheck bool                       `yaml:"SkipAudienceCheck,omitempty"`
	PublicKeyFile     string                     `yaml:"PublicKeyFile"`
	CertURL           string                     `yaml:"CertURL,omitempty"`
	UserInfoURL       string                     `yaml:"UserInfoURL,omitempty"`
	ResourceBindings  map[string]access.Resource `yaml:"ResourceBindings"`
}

func Load(path string) (*Config, error) {
	payload, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	result := &Config{}
	if err = yaml.Unmarshal(payload, result); err != nil {
		return nil, err
	}
	if err = result.Validate(); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Config) Validate() error {
	if c.NamespaceMCPMode != "" && c.NamespaceMCPMode != "separate" && c.NamespaceMCPMode != "shared" {
		return fmt.Errorf("NamespaceMCPMode must be separate or shared")
	}

	if c.NamespaceID != "" {
		decoded, err := hex.DecodeString(c.NamespaceID)
		if err != nil || len(decoded) != 32 || c.NamespaceID != strings.ToLower(c.NamespaceID) {
			return fmt.Errorf("NamespaceID must be a canonical namespace identity")
		}
	}

	if c == nil {
		return fmt.Errorf("dynamic Datly host config is required")
	}
	if c.ReleaseSyncInterval < 0 {
		return fmt.Errorf("release reconciliation interval must not be negative")
	}
	if (strings.TrimSpace(c.Authentication.Issuer) == "") != (!c.Authentication.SkipAudienceCheck && strings.TrimSpace(c.Authentication.Audience) == "" && len(c.Authentication.Audiences) == 0) {
		return fmt.Errorf("default runtime identity requires both Issuer and Audience")
	}
	for name, provider := range c.Authentication.Providers {
		if strings.ContainsAny(name, "/\\?#%\" \t\r\n") {
			return fmt.Errorf("invalid provider name %q", name)
		}
		if strings.TrimSpace(name) == "" || provider.CertURL == "" || provider.Issuer == "" || provider.Audience == "" {
			return fmt.Errorf("runtime provider %q requires CertURL, Issuer and Audience", name)
		}
	}
	if base := c.Authentication.PublicMCPURL; base != "" {
		u, err := url.Parse(base)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
			return fmt.Errorf("PublicMCPURL must be an absolute origin")
		}
		if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())) {
			return fmt.Errorf("PublicMCPURL requires HTTPS or loopback HTTP")
		}
	}
	for id, policy := range c.Authentication.Components {
		if id == "" {
			return fmt.Errorf("component authentication requires report ID")
		}
		if policy.Public {
			if policy.Provider != "" || len(policy.Scopes) > 0 {
				return fmt.Errorf("public component %s cannot require a provider or scopes", id)
			}
			continue
		}
		if _, ok := c.Authentication.Providers[policy.Provider]; !ok {
			return fmt.Errorf("component %s has unknown runtime provider %q", id, policy.Provider)
		}
	}
	if err := validAddress("HTTP", c.HTTP.Address); err != nil {
		return err
	}
	if err := validAddress("MCP", c.MCP.Address); err != nil {
		return err
	}
	if c.HTTP.Address == c.MCP.Address && !strings.HasSuffix(c.HTTP.Address, ":0") {
		return fmt.Errorf("dynamic HTTP and MCP listeners must use dedicated addresses")
	}
	if strings.TrimSpace(c.Studio.Driver) == "" || strings.TrimSpace(c.Studio.DSN) == "" {
		return fmt.Errorf("dynamic Studio database configuration is required")
	}
	if strings.TrimSpace(c.RootDir) == "" {
		c.RootDir = "."
	}
	if !c.InProcess && strings.TrimSpace(c.Admin.Token) == "" {
		return fmt.Errorf("dynamic runtime administration token is required")
	}
	host, _, _ := net.SplitHostPort(strings.TrimSpace(c.HTTP.Address))
	if ip := net.ParseIP(host); (ip == nil || !ip.IsLoopback()) && c.Admin.Token == LocalDevelopmentAdminToken {
		return fmt.Errorf("default dynamic runtime administration token is restricted to loopback listeners")
	}
	switch strings.ToLower(strings.TrimSpace(c.Authentication.DefaultMode)) {
	case "required", "trusted_backend", "public":
	default:
		return fmt.Errorf("unsupported dynamic authentication mode %q", c.Authentication.DefaultMode)
	}
	if c.Access != nil {
		if c.Access.Tenant == "" || c.Access.Provider == nil && (c.Access.Issuer == "" || (!c.Access.SkipAudienceCheck && c.Access.Audience == "" && len(c.Access.Audiences) == 0) || (c.Access.PublicKeyFile == "") == (c.Access.CertURL == "")) {
			return fmt.Errorf("resource access requires Tenant, Issuer, Audience and one public key file or CertURL")
		}
		for prefix, r := range c.Access.ResourceBindings {
			if prefix == "" || !strings.HasSuffix(prefix, "/") || r.Kind == "" || r.ID == "" || r.Version == "" || r.Tenant != c.Access.Tenant {
				return fmt.Errorf("invalid resource access binding %q", prefix)
			}
		}
	}
	if c.Access == nil && !strings.EqualFold(c.Authentication.DefaultMode, "public") && strings.TrimSpace(c.Authentication.CertURL) == "" {
		return fmt.Errorf("dynamic authenticated mode needs CertURL")
	}
	if err := validateForgeConfig(c); err != nil {
		return err
	}
	if (c.ArtifactCohorts == nil) != (c.AuthorizeArtifactHost == nil) {
		return fmt.Errorf("artifact cohort publisher requires a configured host service authorizer")
	}
	if c.ArtifactCohorts != nil && c.Forge == nil && c.ForgeProvider == nil {
		return fmt.Errorf("artifact cohorts require a configured Forge MCP producer")
	}
	return nil
}

func validAddress(name, address string) error {
	host, port, err := net.SplitHostPort(strings.TrimSpace(address))
	if err != nil || host == "" || port == "" {
		return fmt.Errorf("dynamic %s listener address is invalid", name)
	}
	return nil
}
