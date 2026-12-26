package host

import (
	"context"
	"fmt"
	"github.com/viant/datly-studio/internal/connectorsecret"
	"github.com/viant/datly-studio/runtime/reporting"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/sdk/connectivity"
	"github.com/viant/datly-studio/studio/sourcevalidation"
	"github.com/viant/datly/constant"
	druntime "github.com/viant/datly/runtime"
	"net/http"
	"strings"
	"time"

	"github.com/viant/datly-studio/runtime/preview"
	"github.com/viant/datly-studio/studio/codeccatalog"
	"github.com/viant/datly-studio/studio/predicatecatalog"
	"github.com/viant/datly/spec"
	"github.com/viant/datly/typecatalog"
	"golang.org/x/mod/module"
)

const DefaultAuthoringModule = "github.com/viant/datly-studio"

// AuthoringConfig is trusted startup configuration, never a request parameter.
type AuthoringConfig struct {
	SchemaSearch    sdk.SchemaSearchOptions
	SourceValidator sourcevalidation.Validator
	Const           *constant.Values
	Dependencies    preview.DependencyResolver
	ReaderCaches    map[string]*spec.CacheSettings
	ModulePath      string
	Config          Config
}

// Authoring is a detached immutable per-host compilation snapshot.
type Authoring struct {
	Reporting       reporting.Config
	observability   *druntime.Observability
	warmupTimeout   time.Duration
	schemaSearch    *connectivity.SchemaSearch
	sourceValidator sourcevalidation.Validator
	codecs          []*codeccatalog.Descriptor
	constants       *constant.Values
	dependencies    preview.DependencyResolver
	readerCaches    map[string]*spec.CacheSettings
	module          string
	predicates      *predicatecatalog.Catalog
	types           *typecatalog.Catalog
}

func NewAuthoring(config AuthoringConfig) (*Authoring, error) {
	timeout, err := config.Config.WarmupTimeout()
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(config.ModulePath)
	if name == "" {
		name = DefaultAuthoringModule
	}
	if err := module.CheckPath(name); err != nil {
		return nil, err
	}
	// Catalog construction captures the supplied slices and environment once.
	predicates, types, err := config.Config.RuntimeCatalogs()
	if err != nil {
		return nil, err
	}
	codecs, err := config.Config.CodecDescriptors()
	if err != nil {
		return nil, err
	}
	return &Authoring{Reporting: config.Config.Reporting, observability: config.Config.Observability, warmupTimeout: timeout, schemaSearch: connectivity.NewSchemaSearch(connectivity.SQLCatalog{Const: config.Const}, config.SchemaSearch), sourceValidator: config.SourceValidator, codecs: codecs, constants: config.Const, module: name, predicates: predicates, types: types, readerCaches: cloneReaderCaches(config.ReaderCaches), dependencies: config.Dependencies}, nil
}

func (a *Authoring) Observability() *druntime.Observability { return a.observability }

func (a *Authoring) ModulePath() string                          { return a.module }
func (a *Authoring) WarmupTimeout() time.Duration                { return a.warmupTimeout }
func (a *Authoring) RuntimeTypes() (*typecatalog.Catalog, error) { return a.types.Clone() }
func (a *Authoring) PredicateCatalog() *predicatecatalog.Catalog { return a.predicates }

type authoringKey struct{}

// AuthoringFromContext preserves the standalone default when no host supplied a snapshot.
func AuthoringFromContext(ctx context.Context) (*Authoring, error) {
	if value, ok := ctx.Value(authoringKey{}).(*Authoring); ok {
		return value, nil
	}
	return NewAuthoring(AuthoringConfig{})
}

func (a *Authoring) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(connectorsecret.WithConstants(context.WithValue(r.Context(), authoringKey{}, a), a.constants)))
	})
}

// ReaderCaches returns detached deployment settings for version validation and
// preview. Browser input cannot replace this authoring snapshot.
func (a *Authoring) ReaderCaches() map[string]*spec.CacheSettings {
	return cloneReaderCaches(a.readerCaches)
}
func cloneReaderCaches(source map[string]*spec.CacheSettings) map[string]*spec.CacheSettings {
	if source == nil {
		return nil
	}
	result := make(map[string]*spec.CacheSettings, len(source))
	for name, value := range source {
		result[name] = value.Clone()
	}
	return result
}

func (a *Authoring) Dependencies() preview.DependencyResolver { return a.dependencies }

// Constants returns immutable deployment values; request input cannot replace them.
func (a *Authoring) Constants() *constant.Values { return a.constants }

func (a *Authoring) CodecDescriptors() []*codeccatalog.Descriptor {
	result := make([]*codeccatalog.Descriptor, 0, len(a.codecs))
	for _, item := range a.codecs {
		copy := *item
		result = append(result, &copy)
	}
	return result
}

func (a *Authoring) SourceValidator() sourcevalidation.Validator { return a.sourceValidator }

// SchemaSearchFromContext requires a host-owned snapshot: never allocate a
// request-local cache when standalone authoring defaults are used.
func SchemaSearchFromContext(ctx context.Context) (sdk.SchemaSearcher, error) {
	a, ok := ctx.Value(authoringKey{}).(*Authoring)
	if !ok || a.schemaSearch == nil {
		return nil, fmt.Errorf("host schema search is unavailable")
	}
	return a.schemaSearch, nil
}

// Close cancels pending metadata work and releases retained schema indexes.
func (a *Authoring) Close() {
	if a != nil && a.schemaSearch != nil {
		a.schemaSearch.Close()
	}
}
