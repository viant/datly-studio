// Package preview executes a versioned dynamic Datly reader for Studio preview.
package preview

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	requestprovider "github.com/viant/bindly/provider/request"
	"github.com/viant/bindly/provider/values"
	"github.com/viant/datly-studio/internal/predicatepolicy"
	"github.com/viant/datly-studio/internal/resourcecheck"
	"github.com/viant/datly-studio/internal/settingstore"
	"github.com/viant/datly-studio/studio/settings"
	"github.com/viant/datly-studio/studio/sourcevalidation"
	"github.com/viant/datly/constant"
	"github.com/viant/datly/typecatalog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	access "github.com/viant/authz"
	bindresource "github.com/viant/bindly/resource"
	"github.com/viant/datly-studio/internal/connectorinit"
	"github.com/viant/datly-studio/internal/connectorsecret"
	"github.com/viant/datly-studio/internal/runtimevalidation"
	"github.com/viant/datly-studio/runtime/accesscontext"
	studiocodecs "github.com/viant/datly-studio/runtime/codecs"
	studiors "github.com/viant/datly-studio/runtime/resources"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/studio/predicatecatalog"
	"github.com/viant/datly/authoring/readerbuilder"
	"github.com/viant/datly/bootstrap"
	dexec "github.com/viant/datly/exec"
	mcpresource "github.com/viant/datly/mcp/resource"
	"github.com/viant/datly/report"
	druntime "github.com/viant/datly/runtime"
	nativeoutput "github.com/viant/datly/runtime/output"
	"github.com/viant/datly/spec"
	dsql "github.com/viant/datly/sql"
	"github.com/viant/datly/transcribe"
	"github.com/viant/datly/transcribe/column"
	"github.com/viant/sqlx/io/read/cache/aerospike"
	"github.com/viant/tagly/tags"
	"golang.org/x/mod/modfile"
)

// Dynamic executes dynamic reader versions using Datly's runtime-contract
// materialization. It is an SDK preview executor, not a SQL escape hatch.
type Dynamic struct {
	// Observability is a borrowed native host owner, never request-owned.
	Observability   *druntime.Observability
	Predicates      *predicatecatalog.Catalog
	SourceValidator sourcevalidation.Validator
	Const           *constant.Values
	Dependencies    DependencyResolver
	// ReaderCaches is trusted deployment configuration shared with publication.
	// Each preview/validation owns its cache pool and closes it after execution.
	ReaderCaches map[string]*spec.CacheSettings

	Access       *access.Service
	AccessTenant string
	Types        *typecatalog.Catalog
	StudioDB     *sql.DB
	RootDir      string
	// ModulePath avoids reading go.mod for transient SQL tests in a deployed
	// binary whose working directory contains no source checkout.
	ModulePath  string
	Secrets     connectorsecret.Resolver
	Definitions *DefinitionReader
	Connectors  *ConnectorReader
}

// Validate materializes the same runtime contract and reader execution used by
// preview without issuing a business query. Connector, type, resource, route,
// predicate, MCP, and SQL-reader wiring must all be ready before publication.
func (d Dynamic) Validate(ctx context.Context, reportID string, versionNo int) error {
	definition, err := d.loadDefinition(ctx, reportID, versionNo, true)
	if err != nil {
		return runtimevalidation.Wrap("definition", err)
	}
	sources, err := openSources(ctx, definition, definition.DQL, d.Const)
	if err != nil {
		return runtimevalidation.Wrap("connector", err)
	}
	defer sources.Close()
	caches := &aerospike.Pool{}
	defer caches.Close()
	contract, err := d.runtimeContracts(ctx, &transcribe.Source{Types: definition.Types,
		Scope: definition.Scope, Name: definition.Name, Text: definition.DQL, Connector: definition.Connector,
		Resources: definition.Resources, ColumnRefiner: column.New(sources.Connections),
	})
	if err != nil {
		// Keep Datly's module authority guard authoritative and retain its cause.
		// The stored scope is host-owned metadata, never an error message.
		if module := strings.TrimSuffix(strings.TrimSpace(d.ModulePath), "/"); module != "" && !strings.HasPrefix(definition.Scope, module+"/") {
			return &runtimevalidation.Error{Stage: "contract", Code: "runtime_package_authority", Field: "componentScope", Cause: err}
		}
		return runtimevalidation.Wrap("contract", err)
	}
	if definition.ResourceCheckEnabled {
		if definition.Policy.ResourceLimits == nil {
			return runtimevalidation.Wrap("resources", errors.New("namespace resource limits are required"))
		}
	}
	if policyErr := predicatepolicy.ValidateDeclarations(contract.Component, definition.Policy, d.Predicates); policyErr != nil {
		return policyErr
	}
	artifact, err := bootstrap.BuildArtifact(bootstrap.ArtifactInput{Const: d.Const,
		Component: contract.Component, InputType: contract.InputType, OutputType: contract.OutputType,
		Types: contract.Types, Resources: contract.Resources, CodecFactory: studiocodecs.FromContext(ctx),
	})
	if err != nil {
		return runtimevalidation.Wrap("artifact", err)
	}
	if artifact.ReaderCompilation() == nil {
		return runtimevalidation.Wrap("reader", errors.New("reader compilation is unavailable"))
	}
	execution, err := artifact.ReaderCompilation().NewExecution(bootstrap.ReaderRuntimeConfig{SQL: sources.SQL, CacheIdentity: sources.dataIdentity(definition.NamespaceID), CacheSettings: d.ReaderCaches, Aerospike: caches})
	if err != nil {
		return runtimevalidation.Wrap("reader", err)
	}
	if definition.ResourceCheckEnabled {
		if _, err = resourcecheck.Wrap(execution, sources.SQL.DB, contract.Component, definition.Policy.ResourceLimits); err != nil {
			return runtimevalidation.Wrap("resources", err)
		}
	}
	if _, err = artifact.ReaderCompilation().NewProviders(bootstrap.ReaderRuntimeConfig{SQL: sources.SQL, CacheIdentity: sources.dataIdentity(definition.NamespaceID), CacheSettings: d.ReaderCaches, Aerospike: caches}); err != nil {
		return runtimevalidation.Wrap("reader", err)
	}
	if _, err = (mcpresource.Publisher{Resources: definition.ResourceStore}).Compile(ctx, definition.ResourceFolders); err != nil {
		return runtimevalidation.Wrap("resources", err)
	}
	return nil
}

// TestSQL compiles browser-authored SQL into a bounded transient Datly reader.
// It intentionally reuses the normal runtime-contract and typed reader path.
func (d Dynamic) TestSQL(ctx context.Context, connector *sdk.Connector, request sdk.SQLTestInput) (*sdk.SQLTestResult, error) {
	if connector == nil || strings.TrimSpace(connector.Name) == "" || strings.TrimSpace(connector.DSNTemplate) == "" {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "active connector is required"}
	}
	sqlText := strings.TrimSpace(request.SQL)
	if sqlText == "" {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "SQL is required"}
	}
	if request.Offset < 0 {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "SQL result offset must be nonnegative"}
	}
	limit := request.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	token := safeViewToken(connector.Name)
	modulePath := strings.TrimSpace(d.ModulePath)
	if modulePath == "" {
		var err error
		modulePath, err = previewModulePath(d.RootDir)
		if err != nil {
			return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "resolve Studio module for SQL test", Cause: err}
		}
	}
	resolvedDSN, err := connectorsecret.Resolve(ctx, d.Secrets, connector.DSNTemplate, connector.SecretRef, d.Const)
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "resolve connector secret", Cause: err}
	}
	definition := &definition{
		Scope: modulePath + "/dynamic/sqltest/" + token,
		Types: d.Types,
		Name:  "preview", Connector: connector.Name, Driver: connector.Driver, DSN: resolvedDSN, Options: connector.Options, Secrets: d.Secrets, SQLTestOffset: &request.Offset,
	}
	dql := fmt.Sprintf(`#package('%s')

#setting($_ = $connector('%s'))
#setting($_ = $route('/v1/studio/sqltest/%s', 'GET'))
#setting($_ = $case_format('lc'))

#define($_ = $Rows<[]*SQLTestRow>(output/view))

SELECT result.*,
       type(result, 'SQLTestRow'),
       set_limit(result, %d)
FROM (%s) result`, definition.Scope, connector.Name, token, limit+1, sqlText)
	preview, err := d.execute(ctx, definition, dql, sdk.PreviewInput{Limit: limit})
	if err != nil {
		return nil, err
	}
	return &sdk.SQLTestResult{Data: preview.Data, Duration: preview.Duration, Offset: request.Offset, Limit: limit, ReturnedRows: preview.Evidence.ReturnedRows, HasMore: preview.Evidence.Truncated}, nil
}

func previewModulePath(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	modulePath := strings.TrimSpace(modfile.ModulePath(data))
	if modulePath == "" {
		return "", errors.New("go.mod has no module path")
	}
	return modulePath, nil
}

func (d Dynamic) runtimeContracts(ctx context.Context, source *transcribe.Source) (*transcribe.RuntimeContract, error) {
	source.Const = d.Const
	compiler := transcribe.NewCompiler()
	if module := strings.TrimSpace(d.ModulePath); module != "" {
		return compiler.RuntimeContractsInModule(ctx, module, source)
	}
	return compiler.RuntimeContracts(ctx, d.RootDir, source)
}

func (d Dynamic) Execute(ctx context.Context, reportID string, versionNo int, request sdk.PreviewInput) (*sdk.PreviewResult, error) {
	if d.StudioDB == nil {
		return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "Studio database is unavailable"}
	}
	definition, err := d.definition(ctx, reportID, versionNo)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(definition.DQL) == "" {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "reader version has no DQL source"}
	}
	if request.Cube {
		return d.executeCube(ctx, reportID, versionNo, request.Input, true, request.Limit)
	}
	return d.execute(ctx, definition, definition.DQL, request)
}

func (d Dynamic) TestView(ctx context.Context, reportID string, versionNo int, view string, request sdk.ViewTestInput) (*sdk.ViewTestResult, error) {
	if d.StudioDB == nil {
		return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "Studio database is unavailable"}
	}
	definition, err := d.definition(ctx, reportID, versionNo)
	if err != nil {
		return nil, err
	}
	dql, err := testViewDQL(ctx, definition, view, d.Types, d.Const)
	if err != nil {
		return nil, err
	}
	preview, err := d.execute(ctx, definition, dql, sdk.PreviewInput{Input: request.Input, Limit: request.Limit})
	if err != nil {
		return nil, err
	}
	return &sdk.ViewTestResult{View: view, Data: preview.Data, Duration: preview.Duration, Diagnostics: preview.Diagnostics, Evidence: preview.Evidence}, nil
}

func (d Dynamic) TestRelation(ctx context.Context, reportID string, versionNo int, relationName string, request sdk.ViewTestInput) (*sdk.RelationTestResult, error) {
	if d.StudioDB == nil {
		return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "Studio database is unavailable"}
	}
	definition, err := d.definition(ctx, reportID, versionNo)
	if err != nil {
		return nil, err
	}
	var result *sdk.RelationTestResult
	preview, err := d.executeObserved(ctx, definition, definition.DQL, sdk.PreviewInput{Input: request.Input, Limit: request.Limit}, func(data any, contract *transcribe.RuntimeContract) error {
		resolved, resolveErr := resolveRelationPath(contract.Component.RootView, relationName)
		if resolveErr != nil {
			return resolveErr
		}
		rows := rootTypedRows(data, contract.Component)
		for _, ancestor := range resolved.path[:len(resolved.path)-1] {
			rows = attachedTypedRows(rows, ancestor)
		}
		parentRows := len(rows)
		matched, attached := 0, 0
		for _, row := range rows {
			children := relationTypedRows(row, resolved.relation)
			if len(children) > 0 {
				matched++
				attached += len(children)
			}
		}
		result = &sdk.RelationTestResult{Relation: resolved.relation.Name, ParentView: viewEvidenceName(resolved.parent), ChildView: viewEvidenceName(resolved.relation.View), Kind: string(resolved.relation.Kind), Cardinality: string(resolved.relation.Cardinality), ParentRows: parentRows, MatchedParents: matched, UnmatchedParents: parentRows - matched, AttachedChildren: attached}
		for _, key := range resolved.relation.On {
			if key != nil {
				result.Keys = append(result.Keys, sdk.RelationKeyEvidence{ParentColumn: key.ParentColumn, ChildColumn: key.ChildColumn})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "relation test evidence was not produced"}
	}
	result.Data, result.Duration, result.Evidence, result.Diagnostics = preview.Data, preview.Duration, preview.Evidence, preview.Diagnostics
	return result, nil
}

// TestCompose derives and invokes Datly's real cube-compose component from the
// persisted reader contract. Frame SQL substitution and budgets remain owned by
// Datly's report package.
func (d Dynamic) TestCompose(ctx context.Context, reportID string, versionNo int, request sdk.CubeComposeTestInput) (*sdk.CubeComposeTestResult, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	result, err := d.executeCube(ctx, reportID, versionNo, payload, false, 200)
	if err != nil {
		return nil, err
	}
	return &sdk.CubeComposeTestResult{Data: result.Data, Duration: result.Duration, Diagnostics: result.Diagnostics}, nil
}

// executeCube uses Datly's derived contract and invocation runtime for both
// selected cube fields and composition. Client fields never become SQL text.
func (d Dynamic) executeCube(ctx context.Context, reportID string, versionNo int, payload json.RawMessage, cube bool, limit int) (*sdk.PreviewResult, error) {
	definition, err := d.definition(ctx, reportID, versionNo)
	if err != nil {
		return nil, err
	}
	sources, err := openSources(ctx, definition, definition.DQL, d.Const)
	if err != nil {
		return nil, err
	}
	defer sources.Close()
	caches := &aerospike.Pool{}
	defer caches.Close()
	contract, err := d.runtimeContracts(ctx, &transcribe.Source{Types: definition.Types,
		Scope: definition.Scope, Name: definition.Name, Text: definition.DQL, Connector: definition.Connector,
		Resources: definition.Resources, ColumnRefiner: column.New(sources.Connections),
	})
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "compile cube source: " + err.Error(), Cause: err}
	}
	if policyErr := predicatepolicy.ValidateInternalComponents(contract.Component, definition.Policy); policyErr != nil {
		return nil, policyErr
	}
	dependencies, err := d.prepareContexts(ctx, definition, contract.Component)
	if err != nil {
		return nil, err
	}
	defer dependencies.close()
	contexts := dependencies.Components
	if contract.Component == nil || contract.Component.Settings == nil || contract.Component.Settings.Report == nil || !contract.Component.Settings.Report.Enabled {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "reader has no enabled cube capability", Diagnostics: []sdk.Diagnostic{{Severity: "error", Stage: "contract.cube", Field: "authoredDql", Code: "cube_not_enabled", Message: "The reader's cube setting is not enabled.", Hint: "Enable a cube on the intended grouped read-only source and validate its saved revision."}}}
	}
	if !cube && (contract.Component.Settings.Report.Compose == nil || !contract.Component.Settings.Report.Compose.Enabled) {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "cube composition is not enabled", Diagnostics: []sdk.Diagnostic{{Severity: "error", Stage: "contract.cube", Field: "input", Code: "cube_composition_not_enabled", Message: "This reader does not enable multi-cube composition.", Hint: "To test a single cube, call studio.sdk.preview.execute with input.cube=true and the cube dimensions, measures, filters and limit in input.input. Do not enable composition merely to preview a single cube."}}}
	}

	if cube && len(report.ProjectedComponents(contract.Component)) == 0 {
		message := "Cannot generate cube: the source has no eligible reader route."
		if contract.Component.RootView == nil || contract.Component.RootView.Groupable == nil || !*contract.Component.RootView.Groupable {
			message = "Cannot generate cube: the source root is not groupable."
		} else if strings.TrimSpace(contract.Component.Settings.Mutation) != "" {
			message = "Cannot generate cube: the source declares a mutation."
		}
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Field: "authoredDql", Message: message, Diagnostics: []sdk.Diagnostic{{Stage: "contract.cube", Field: "authoredDql", Severity: "error", Code: "cube_source_not_eligible", Message: message, Hint: "Use a grouped read-only source with cube enabled. Inspect the compiled root and mutation settings; HTTP method alone does not determine reader capability. Validate the corrected draft and inspect the published tool schema."}}}
	}

	if cube {
		for _, column := range contract.Component.RootView.Columns {
			if column == nil || column.Groupable == nil {
				continue
			}
			tag := tags.NewTags(strings.ReplaceAll(column.Tag, `\"`, `"`)).Lookup("groupable")
			if tag != nil && strings.EqualFold(strings.TrimSpace(string(tag.Values)), "false") && *column.Groupable {
				return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "Datly column discovery did not preserve the authored measure role; upgrade Datly before previewing this cube"}
			}
		}
	}
	compilation, err := report.NewProjectCompiler(report.ProjectConfig{Types: contract.Types}).CompileArtifacts([]bootstrap.ArtifactInput{{Const: d.Const,
		Component: contract.Component, InputType: contract.InputType, OutputType: contract.OutputType,
		DirectViewField: outputViewField(contract.Component), Types: contract.Types, Resources: contract.Resources, CodecFactory: studiocodecs.FromContext(ctx),
	}})
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "derive cube composition: " + err.Error(), Cause: err}
	}
	sourceSQL := sources.SQL
	registered, err := compilation.RuntimeComponents(ctx, report.RuntimeConfigureFunc(func(_ context.Context, artifact *report.ComponentArtifact) (report.RuntimeCapabilities, error) {
		if artifact.IsReport() {
			return report.RuntimeCapabilities{}, nil
		}
		compiled := artifact.ReaderCompilation()
		if compiled == nil {
			return report.RuntimeCapabilities{}, errors.New("cube source reader compilation is unavailable")
		}
		readerConfig := bootstrap.ReaderRuntimeConfig{SQL: sourceSQL, CacheIdentity: sources.dataIdentity(definition.NamespaceID), CacheSettings: d.ReaderCaches, Aerospike: caches}
		reader, buildErr := compiled.NewExecution(readerConfig)
		if buildErr != nil {
			return report.RuntimeCapabilities{}, buildErr
		}
		providers, providerErr := compiled.NewProviders(readerConfig)
		if providerErr != nil {
			return report.RuntimeCapabilities{}, providerErr
		}
		var guarded dexec.Reader = reader
		if definition.ResourceCheckEnabled {
			guarded, err = resourcecheck.Wrap(reader, sources.SQL.DB, contract.Component, definition.Policy.ResourceLimits)
			if err != nil {
				return report.RuntimeCapabilities{}, err
			}
		}
		return report.RuntimeCapabilities{Reader: guarded, Providers: providers}, nil
	}))
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "configure cube composition runtime", Cause: err}
	}
	runtime, err := druntime.NewRuntime(append(registered, contexts...), dependencies.Options...)
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "initialize cube composition runtime", Cause: err}
	}
	defer runtime.Shutdown(ctx)
	suffix := "/cube/compose"
	if cube {
		suffix = "/cube"
	}
	var composeArtifact *report.ComponentArtifact
	for _, artifact := range compilation.Artifacts() {
		component := artifact.Component()
		if !artifact.IsReport() || component == nil {
			continue
		}
		for _, route := range component.Routes {
			if route != nil && strings.HasSuffix(strings.TrimSuffix(route.Path, "/"), suffix) {
				composeArtifact = artifact
				break
			}
		}
	}
	if composeArtifact == nil {
		return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "derived cube composition component is unavailable"}
	}
	if cube {
		// Reject misspelled fields before native binding; composition frame codecs
		// own their own schema and must consume their raw body source.
		probe := reflect.New(composeArtifact.InputType()).Interface()
		decoder := json.NewDecoder(strings.NewReader(string(payload)))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(probe); err != nil {
			return nil, &sdk.Error{
				Code: sdk.ErrorInvalidArgument, Field: "input", Message: "cube input does not match derived contract: " + err.Error(), Cause: err,
				Diagnostics: []sdk.Diagnostic{{
					Severity: "error", Stage: "contract.cube", Field: "input", Code: "cube_input_contract_mismatch",
					Message: "The cube could not bind the selected dimensions, measures, or filters. Review Preview settings and use a list for array filters.",
				}},
			}
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://studio.invalid/cube", strings.NewReader(string(payload)))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	if credential, ok := sdk.VerifiedCredentialFromContext(ctx); ok && credential.Bearer != "" {
		request.Header.Set("Authorization", "Bearer "+credential.Bearer)
	}
	scope, err := requestprovider.New(request)
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	component := composeArtifact.Component()
	if len(component.Routes) == 0 || component.Routes[0] == nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "cube composition route is unavailable"}
	}
	plan, err := (nativeoutput.Compiler{}).Compile(nativeoutput.CompileInput{Component: component, Type: composeArtifact.OutputType()})
	if err != nil {
		return nil, err
	}
	// Preview owns a separately encoded wire result, even when invoked by a
	// native SDK handler with its own active output frame. Isolate that frame
	// before capturing the cube's selected output; do not publish it as the
	// enclosing SDK component's projection.
	ctx = dexec.CaptureChildOutputSelection(ctx)
	ctx = dexec.CaptureOutputSelection(ctx)
	started := time.Now()
	value, err := runtime.InvokeComponent(ctx, dexec.ComponentRequest{Target: dexec.ComponentTarget{
		Component: component.Key, Route: spec.RouteRef{Method: component.Routes[0].Method, Path: component.Routes[0].Path},
	}, Providers: scope.Providers()})
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "execute cube composition: " + err.Error(), Cause: err}
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	data, count, truncated := limitPreviewRows(value, limit)
	result, err := plan.Encode(ctx, "json", data)
	encoded := result.Data
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "encode cube result", Cause: err}
	}
	for len(encoded) > maxPreviewBytes && count > 1 {
		data, count, _ = limitPreviewRows(data, (count+1)/2)
		truncated = true
		result, err = plan.Encode(ctx, "json", data)
		encoded = result.Data
		if err != nil {
			return nil, err
		}
	}
	if len(encoded) > maxPreviewBytes {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "cube result exceeds preview response budget"}
	}
	return &sdk.PreviewResult{Data: encoded, Duration: time.Since(started), Evidence: sdk.ExecutionEvidence{ReportID: reportID, VersionNo: versionNo, SourceRevision: definition.SourceRevision, Connector: definition.Connector, Limit: limit, ReturnedRows: count, EncodedBytes: len(encoded), Truncated: truncated}}, nil
}

func outputViewField(component *spec.Component) string {
	if component == nil {
		return ""
	}
	for _, parameter := range component.Parameters {
		if parameter != nil && strings.EqualFold(parameter.Source.Kind, "output") && strings.EqualFold(parameter.Source.Name, "view") {
			return parameter.Name
		}
	}
	return ""
}

// Warmup invokes Datly's ReaderWarmer against the persisted reader component.
// It is server-owned: callers choose only a version, never cache paths, cases,
// connector credentials, or a background execution context.
func (d Dynamic) Warmup(ctx context.Context, reportID string, versionNo int) (*sdk.WarmupResult, error) {
	definition, err := d.definition(ctx, reportID, versionNo)
	if err != nil {
		return nil, err
	}
	sources, err := openSources(ctx, definition, definition.DQL, d.Const)
	if err != nil {
		return nil, err
	}
	defer sources.Close()
	contract, err := d.runtimeContracts(ctx, &transcribe.Source{Types: definition.Types, Scope: definition.Scope, Name: definition.Name, Text: definition.DQL, Connector: definition.Connector, Resources: definition.Resources, ColumnRefiner: column.New(sources.Connections)})
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "compile dynamic reader: " + err.Error(), Cause: err}
	}
	if contract.Component == nil || contract.Component.RootView == nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "reader version has no warmup reader"}
	}
	if policyErr := predicatepolicy.ValidateInternalComponents(contract.Component, definition.Policy); policyErr != nil {
		return nil, policyErr
	}
	dependencies, err := d.prepareContexts(ctx, definition, contract.Component)
	if err != nil {
		return nil, err
	}
	defer dependencies.close()
	initialized, err := d.initializeWarmup(ctx, sources, definition.NamespaceID, contract)
	if err != nil {
		return nil, err
	}
	defer initialized.Close()
	artifact, reader, readerConfig := initialized.artifact, initialized.reader, initialized.config
	warmupTargets := initialized.targets
	if len(warmupTargets) == 0 {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "reader version has no effective cache warmup policy"}
	}
	var connectors []string
	for _, target := range warmupTargets {
		if target.Settings != nil && target.Settings.Connector != "" {
			connectors = append(connectors, target.Settings.Connector)
		}
	}
	if err := sources.require(ctx, definition, connectors, d.Const); err != nil {
		return nil, err
	}
	providers, err := artifact.ReaderCompilation().NewProviders(readerConfig)
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "initialize dynamic reader dependencies", Cause: err}
	}
	var guarded dexec.Reader = reader
	if definition.ResourceCheckEnabled {
		guarded, err = resourcecheck.Wrap(reader, sources.SQL.DB, contract.Component, definition.Policy.ResourceLimits)
		if err != nil {
			return nil, err
		}
	}
	registered, err := artifact.Registration(druntime.RegisteredComponent{Reader: guarded, Providers: providers})
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "register dynamic warmup reader", Cause: err}
	}
	runtime, err := druntime.NewRuntime(append(dependencies.Components, registered), dependencies.Options...)
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "initialize dynamic warmup runtime", Cause: err}
	}
	defer runtime.Shutdown(ctx)
	if len(contract.Component.Routes) == 0 || contract.Component.Routes[0] == nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "reader version has no warmup route"}
	}
	route := contract.Component.Routes[0]
	target := dexec.ComponentTarget{Component: contract.Component.Key, Route: spec.RouteRef{Method: route.Method, Path: route.Path}}
	operation, err := runtime.NewWarmup(target)
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "dynamic reader does not support cache warmup", Cause: err}
	}
	planned, err := operation.PlannedCases()
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "plan dynamic cache warmup: " + err.Error(), Cause: err}
	}
	credentialHeaders, err := operation.CredentialHeaders()
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "inspect dynamic warmup credentials: " + err.Error(), Cause: err}
	}
	headers := map[string]any{}
	for _, name := range credentialHeaders {
		if !strings.EqualFold(name, "Authorization") {
			return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: fmt.Sprintf("Studio cannot supply warmup credential header %q", name)}
		}
		if credential, ok := sdk.VerifiedCredentialFromContext(ctx); ok && credential.Bearer != "" {
			headers[name] = "Bearer " + credential.Bearer
		}
	}
	operation, err = operation.Prepare(ctx, values.New("header", headers))
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "prepare dynamic cache warmup: " + err.Error(), Cause: err}
	}
	result := &sdk.WarmupResult{Status: "running", PlannedCases: planned, Target: warmupTargetEvidence(contract.Component.RootView.Name, warmupTargets)}
	// Singular limits describe one scheduled policy, independently of any
	// descriptive Work expansion (for example IndexMeta).
	if len(warmupTargets) == 1 && warmupTargets[0].Settings != nil {
		settings := warmupTargets[0].Settings
		if settings.MaxCases != nil {
			value := *settings.MaxCases
			result.MaxCases = &value
		}
		if settings.Limit != nil {
			value := *settings.Limit
			result.RowLimit = &value
		}
	}
	started := time.Now()
	entries, err := operation.Run(ctx)
	result.Entries = entries
	result.Duration = time.Since(started)
	if err != nil {
		return result, &sdk.Error{Code: sdk.ErrorInternal, Message: "execute dynamic cache warmup: " + err.Error(), Cause: err}
	}
	result.Status = "completed"
	result.CompletedCases = planned
	return result, nil
}

func (d Dynamic) execute(ctx context.Context, definition *definition, dql string, request sdk.PreviewInput) (*sdk.PreviewResult, error) {
	return d.executeObserved(ctx, definition, dql, request, nil)
}

func (d Dynamic) executeObserved(ctx context.Context, definition *definition, dql string, request sdk.PreviewInput, observe func(any, *transcribe.RuntimeContract) error) (*sdk.PreviewResult, error) {
	limit := request.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	sources, err := openSources(ctx, definition, dql, d.Const)
	if err != nil {
		return nil, err
	}
	defer sources.Close()
	caches := &aerospike.Pool{}
	defer caches.Close()
	contract, err := d.previewContract(ctx, definition, sources, dql, request.RefreshSchema, observe == nil && dql == definition.DQL)
	if err != nil {
		var public *sdk.Error
		if errors.As(err, &public) {
			return nil, err
		}
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "compile dynamic reader: " + err.Error(), Cause: err}
	}
	// Paging is owned by this transient SQL execution, independent of any
	// outer HTTP/MCP request's query providers or selector bindings.
	if definition.SQLTestOffset != nil {
		controls := contract.Component.RootView.Source.Controls
		if controls == nil {
			controls = &spec.ViewControls{}
			contract.Component.RootView.Source.Controls = controls
		}
		offset := *definition.SQLTestOffset
		controls.Offset = &offset
	}
	if policyErr := predicatepolicy.ValidateInternalComponents(contract.Component, definition.Policy); policyErr != nil {
		return nil, policyErr
	}
	dependencies, err := d.prepareContexts(ctx, definition, contract.Component)
	if err != nil {
		return nil, err
	}
	defer dependencies.close()
	contexts := dependencies.Components
	if err = rejectClientContextValues(contract.Component, request.Input); err != nil {
		return nil, err
	}
	if policyErr := predicatepolicy.ValidateInternalComponents(contract.Component, definition.Policy); policyErr != nil {
		return nil, policyErr
	}
	artifact, err := bootstrap.BuildArtifact(bootstrap.ArtifactInput{Const: d.Const, Component: contract.Component, InputType: contract.InputType, OutputType: contract.OutputType, Types: contract.Types, Resources: contract.Resources, CodecFactory: studiocodecs.FromContext(ctx)})
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "build dynamic reader artifact", Cause: err}
	}
	readerConfig := bootstrap.ReaderRuntimeConfig{SQL: sources.SQL, CacheIdentity: sources.dataIdentity(definition.NamespaceID), CacheSettings: d.ReaderCaches, Aerospike: caches}
	reader, err := artifact.ReaderCompilation().NewExecution(readerConfig)
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "initialize dynamic reader", Cause: err}
	}
	providers, err := artifact.ReaderCompilation().NewProviders(readerConfig)
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "initialize dynamic reader dependencies", Cause: err}
	}
	plan, err := (nativeoutput.Compiler{}).Compile(nativeoutput.CompileInput{Component: contract.Component, Type: contract.OutputType})
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "compile reader preview output", Cause: err}
	}
	// Preview has its own response contract, independent of the enclosing SDK
	// invocation. Preserve native casing, format names, visibility and selection.
	ctx = dexec.CaptureChildOutputSelection(ctx)
	ctx = dexec.CaptureOutputSelection(ctx)
	started := time.Now()
	var data any
	{
		var guardedReader dexec.Reader = reader
		if definition.ResourceCheckEnabled {
			guardedReader, err = resourcecheck.Wrap(reader, sources.SQL.DB, contract.Component, definition.Policy.ResourceLimits)
			if err != nil {
				return nil, err
			}
		}
		registered, registerErr := artifact.Registration(druntime.RegisteredComponent{Reader: guardedReader, Providers: providers})
		if registerErr != nil {
			return nil, registerErr
		}
		runtime, runtimeErr := druntime.NewRuntime(append(contexts, registered), dependencies.Options...)
		if runtimeErr != nil {
			return nil, runtimeErr
		}
		defer runtime.Shutdown(ctx)
		route := contract.Component.Routes[0]
		bindingPlan, bindingErr := previewInputPlan(contract, artifact)
		if bindingErr != nil {
			return nil, bindingErr
		}
		arguments := map[string]interface{}{}
		if len(request.Input) > 0 {
			if err = json.Unmarshal(request.Input, &arguments); err != nil {
				return nil, err
			}
		}
		scope, scopeErr := bindingPlan.Scope(arguments)
		if scopeErr != nil {
			return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "preview input does not match its native contract", Cause: scopeErr}
		}
		defer scope.Close()
		if credential, ok := sdk.VerifiedCredentialFromContext(ctx); ok && credential.Bearer != "" {
			scope = scope.WithHeader("Authorization", "Bearer "+credential.Bearer)
		}
		data, err = runtime.InvokeComponent(ctx, dexec.ComponentRequest{Target: dexec.ComponentTarget{Component: contract.Component.Key, Route: spec.RouteRef{Method: route.Method, Path: route.Path}}, Providers: scope.Providers()})
	}
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "execute dynamic reader: " + err.Error(), Cause: err}
	}
	data, returnedRows, truncated := limitPreviewRows(data, limit)
	if observe != nil {
		if err = observe(data, contract); err != nil {
			return nil, err
		}
	}
	result, err := plan.Encode(ctx, "json", data)
	encoded := result.Data
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "encode dynamic reader preview", Cause: err}
	}
	for len(encoded) > maxPreviewBytes && returnedRows > 1 {
		data, returnedRows, _ = limitPreviewRows(data, (returnedRows+1)/2)
		truncated = true
		result, err = plan.Encode(ctx, "json", data)
		encoded = result.Data
		if err != nil {
			return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "encode bounded dynamic reader preview", Cause: err}
		}
	}
	if len(encoded) > maxPreviewBytes {
		return nil, &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "preview result exceeds the encoded response budget"}
	}
	evidence := sdk.ExecutionEvidence{ReportID: definition.ReportID, VersionNo: definition.VersionNo, SourceRevision: definition.SourceRevision, Connector: definition.Connector, Limit: limit, ReturnedRows: returnedRows, EncodedBytes: len(encoded), Truncated: truncated}
	return &sdk.PreviewResult{Data: encoded, Duration: time.Since(started), Evidence: evidence}, nil
}

func rejectUnboundAccessContext(component *spec.Component) error {
	dependencies, err := accesscontext.DependsOn(component)
	if err != nil {
		return &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "invalid access-context dependency", Cause: err}
	}
	if len(dependencies) > 0 {
		return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio preview cannot execute server-scoped readers without a verified runtime access context"}
	}
	return nil
}

const maxPreviewBytes = 2 << 20

func limitPreviewRows(data any, limit int) (any, int, bool) {
	if limit < 0 {
		limit = 0
	}
	value := reflect.ValueOf(data)
	for value.IsValid() && (value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface) {
		if value.IsNil() {
			return data, 0, false
		}
		value = value.Elem()
	}
	if !value.IsValid() {
		return data, 0, false
	}
	if value.Kind() == reflect.Slice {
		count := value.Len()
		if count > limit {
			return value.Slice(0, limit).Interface(), limit, true
		}
		return data, count, false
	}
	if value.Kind() != reflect.Struct {
		return data, 0, false
	}
	for index := 0; index < value.NumField(); index++ {
		field := value.Field(index)
		if field.Kind() != reflect.Slice || !field.CanSet() {
			continue
		}
		count := field.Len()
		if count > limit {
			field.Set(field.Slice(0, limit))
			return data, limit, true
		}
		return data, count, false
	}
	return data, 0, false
}

type resolvedRelation struct {
	parent   *spec.View
	relation *spec.Relation
	path     []*spec.Relation
}

func resolveRelationPath(root *spec.View, identity string) (*resolvedRelation, error) {
	var matches []*resolvedRelation
	var walk func(*spec.View, []*spec.Relation)
	walk = func(parent *spec.View, path []*spec.Relation) {
		if parent == nil {
			return
		}
		for _, relation := range parent.Relations {
			if relation == nil || relation.View == nil {
				continue
			}
			next := append(append([]*spec.Relation(nil), path...), relation)
			if relationIdentityMatches(identity, parent, relation) {
				matches = append(matches, &resolvedRelation{parent: parent, relation: relation, path: next})
			}
			walk(relation.View, next)
		}
	}
	walk(root, nil)
	if len(matches) == 0 {
		return nil, &sdk.Error{Code: sdk.ErrorNotFound, Message: fmt.Sprintf("relation %q was not found", identity)}
	}
	if len(matches) > 1 {
		return nil, &sdk.Error{Code: sdk.ErrorConflict, Message: fmt.Sprintf("relation %q is ambiguous; use parent->child identity", identity)}
	}
	return matches[0], nil
}

func relationIdentityMatches(identity string, parent *spec.View, relation *spec.Relation) bool {
	parts := strings.Split(identity, "->")
	if len(parts) == 2 {
		return matchesIdentity(parts[0], parent.Name, parent.Namespace) && matchesIdentity(parts[1], relation.Name, relation.Holder, relation.View.Name, relation.View.Namespace)
	}
	return matchesIdentity(identity, relation.Name, relation.Holder, relation.View.Name, relation.View.Namespace)
}

func rootTypedRows(data any, component *spec.Component) []reflect.Value {
	candidates := []string{}
	if component != nil {
		for _, parameter := range component.Parameters {
			if parameter != nil && strings.EqualFold(parameter.Source.Kind, "output") && strings.EqualFold(parameter.Source.Name, "view") {
				candidates = append(candidates, parameter.Name)
			}
		}
		if component.RootView != nil {
			candidates = append(candidates, component.RootView.Name, component.RootView.Namespace)
		}
	}
	return typedRows(reflect.ValueOf(data), candidates...)
}

func attachedTypedRows(parents []reflect.Value, relation *spec.Relation) []reflect.Value {
	var result []reflect.Value
	for _, parent := range parents {
		result = append(result, relationTypedRows(parent, relation)...)
	}
	return result
}

func relationTypedRows(parent reflect.Value, relation *spec.Relation) []reflect.Value {
	if relation == nil || relation.View == nil {
		return nil
	}
	return typedRows(parent, relation.Holder, relation.Name, relation.View.Name, relation.View.Namespace)
}

func typedRows(value reflect.Value, candidates ...string) []reflect.Value {
	value = dereferenceValue(value)
	if !value.IsValid() {
		return nil
	}
	if value.Kind() == reflect.Slice || value.Kind() == reflect.Array {
		result := make([]reflect.Value, 0, value.Len())
		for index := 0; index < value.Len(); index++ {
			result = append(result, value.Index(index))
		}
		return result
	}
	if value.Kind() != reflect.Struct {
		return nil
	}
	for _, candidate := range candidates {
		identity := normalizedIdentity(candidate)
		if identity == "" {
			continue
		}
		for index := 0; index < value.NumField(); index++ {
			fieldType := value.Type().Field(index)
			if normalizedIdentity(fieldType.Name) != identity {
				continue
			}
			field := dereferenceValue(value.Field(index))
			if !field.IsValid() {
				return nil
			}
			if field.Kind() == reflect.Slice || field.Kind() == reflect.Array {
				result := make([]reflect.Value, 0, field.Len())
				for item := 0; item < field.Len(); item++ {
					result = append(result, field.Index(item))
				}
				return result
			}
			if field.Kind() == reflect.Struct {
				return []reflect.Value{field}
			}
			return nil
		}
	}
	return nil
}

func dereferenceValue(value reflect.Value) reflect.Value {
	for value.IsValid() && (value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface) {
		if value.IsNil() {
			return reflect.Value{}
		}
		value = value.Elem()
	}
	return value
}

func matchesIdentity(value string, candidates ...string) bool {
	want := normalizedIdentity(value)
	for _, candidate := range candidates {
		if want != "" && want == normalizedIdentity(candidate) {
			return true
		}
	}
	return false
}

func normalizedIdentity(value string) string {
	var result strings.Builder
	for _, character := range strings.ToLower(strings.TrimSpace(value)) {
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' {
			result.WriteRune(character)
		}
	}
	return result.String()
}

func viewEvidenceName(view *spec.View) string {
	if view == nil {
		return ""
	}
	if strings.EqualFold(view.Name, "reader") && strings.TrimSpace(view.Namespace) != "" {
		return view.Namespace
	}
	if strings.TrimSpace(view.Name) != "" {
		return view.Name
	}
	return view.Namespace
}

func testViewDQL(ctx context.Context, definition *definition, viewName string, types *typecatalog.Catalog, constants ...*constant.Values) (string, error) {
	available := []string{definition.Connector}
	for _, connector := range definition.Connectors {
		if connector.Name != definition.Connector {
			available = append(available, connector.Name)
		}
	}
	service := readerbuilder.New(readerbuilder.Config{Const: firstConstants(constants), Resources: definition.Resources, Types: types, Scope: definition.Scope, Name: definition.Name, AvailableConnectors: available})
	response := service.Apply(ctx, readerbuilder.Request{DQL: definition.DQL, Operation: readerbuilder.Operation{Type: readerbuilder.OperationInspect}})
	if response.Structure == nil || response.Structure.Component == nil || response.Structure.Component.TypeContext == nil {
		return "", &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "reader view structure is unavailable"}
	}
	packagePath := strings.TrimSpace(response.Structure.Component.TypeContext.PackagePath)
	if packagePath == "" {
		return "", &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "reader component package is unavailable"}
	}
	connectorName := definition.Connector
	var resolveView func(*spec.View) *spec.View
	resolveView = func(view *spec.View) *spec.View {
		if view == nil {
			return nil
		}
		if strings.EqualFold(view.Name, viewName) || strings.EqualFold(view.Namespace, viewName) {
			return view
		}
		for _, relation := range view.Relations {
			if relation != nil {
				if found := resolveView(relation.View); found != nil {
					return found
				}
			}
		}
		return nil
	}
	selected := resolveView(response.Structure.Component.RootView)
	if selected == nil {
		for _, view := range response.Structure.Component.Views {
			if selected = resolveView(view); selected != nil {
				break
			}
		}
	}
	if selected != nil && selected.Source != nil && selected.Source.Bindings != nil && selected.Source.Bindings.Connector != "" {
		connectorName = selected.Source.Bindings.Connector
	}
	var sourceSpanStart, sourceSpanEnd int
	viewAlias := ""
	found := false
	for _, view := range response.Structure.Views {
		if strings.EqualFold(view.Name, viewName) {
			sourceSpanStart, sourceSpanEnd, found = view.SourceSpan.Start, view.SourceSpan.End, true
			viewAlias = view.Name
			break
		}
	}
	inner := ""
	if selected != nil && selected.Source != nil {
		inner = selected.Source.SQL
		if selected.Namespace != "" {
			viewAlias = selected.Namespace
		} else if selected.Name != "" {
			viewAlias = selected.Name
		}
	}
	if inner == "" && found && sourceSpanStart >= 0 && sourceSpanEnd <= len(definition.DQL) && sourceSpanStart < sourceSpanEnd {
		inner = definition.DQL[sourceSpanStart:sourceSpanEnd]
	}
	if inner == "" {
		return "", &sdk.Error{Code: sdk.ErrorNotFound, Message: "reader view not found"}
	}
	var declarations []string
	for _, declaration := range response.Structure.Declarations {
		if declaration.Parameter == nil || declaration.Parameter.EmitOutput || strings.EqualFold(declaration.Parameter.Source.Kind, "output") {
			continue
		}
		if declaration.Span.Start >= 0 && declaration.Span.End <= len(definition.DQL) && declaration.Span.Start < declaration.Span.End {
			declarations = append(declarations, definition.DQL[declaration.Span.Start:declaration.Span.End])
		}
	}
	imports := ""
	for _, line := range strings.Split(definition.DQL, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#import(") {
			imports += line + "\n"
		}
	}
	token := safeViewToken(viewName)
	typeName := "Preview" + strings.ToUpper(token[:1]) + token[1:]
	// Selector declarations still refer to the authored view alias. Preserve it
	// in the isolated graph so native selector resolution keeps the same target.
	return fmt.Sprintf("#package('%s/viewtest/%s')\n%s#setting($_ = $connector('%s'))\n#setting($_ = $route('/v1/studio/viewtest/%s','GET'))\n%s#define($_ = $Rows<[]*%s>(output/view))\nSELECT %s.*, type(%s, '%s')\nFROM (%s) %s", packagePath, token, imports, connectorName, token, strings.Join(declarations, "\n")+"\n", typeName, viewAlias, viewAlias, typeName, inner, viewAlias), nil
}

func safeViewToken(value string) string {
	var result strings.Builder
	for _, character := range strings.ToLower(value) {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') || character == '_' {
			result.WriteRune(character)
		}
	}
	if result.Len() == 0 {
		return "view"
	}
	return result.String()
}

type definition struct {
	ResourceCheckEnabled                                bool
	Policy                                              *settings.Namespace
	NamespaceID                                         string
	SQLTestOffset                                       *int
	Types                                               *typecatalog.Catalog
	Scope, Name, Connector, Driver, DSN, SecretRef, DQL string
	ReportID                                            string
	VersionNo                                           int
	SourceRevision                                      int64
	SpecHash                                            string
	Secrets                                             connectorsecret.Resolver
	Options                                             json.RawMessage
	Connectors                                          []connectorDefinition
	ResourceHash                                        string
	Resources                                           *bindresource.Store
	ResourceStore                                       *bindresource.Store
	ResourceFolders                                     []mcpresource.Folder
}

type connectorDefinition struct {
	Name, Driver, DSN, SecretRef string
	Options                      json.RawMessage
}

func (d Dynamic) definition(ctx context.Context, reportID string, versionNo int) (*definition, error) {
	return d.loadDefinition(ctx, reportID, versionNo, false)
}

func (d Dynamic) loadDefinition(ctx context.Context, reportID string, versionNo int, authoring bool) (*definition, error) {
	var result definition
	result.ReportID, result.VersionNo = reportID, versionNo
	result.Secrets = d.Secrets
	reader := d.Definitions
	if reader == nil {
		var setupErr error
		reader, setupErr = NewDefinitionReader(d.StudioDB)
		if setupErr != nil {
			return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "initialize reader preview definition", Cause: setupErr}
		}
		defer reader.Close(context.Background())
	}
	row, err := reader.Get(ctx, reportID, versionNo)
	var connectorErr *sdk.Error
	if errors.As(err, &connectorErr) {
		return nil, connectorErr
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &sdk.Error{Code: sdk.ErrorNotFound, Message: "reader version not found"}
	}
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "load reader preview definition", Cause: err}
	}
	result.ResourceCheckEnabled = row.ResourceCheckEnabled
	result.NamespaceID = row.NamespaceId
	result.Policy, err = settingstore.Read(ctx, d.StudioDB, row.OwnerId, row.Namespace)
	if err != nil {
		return nil, err
	}
	result.Types, err = predicatepolicy.Types(d.Types, result.Policy, d.Predicates)
	if err != nil {
		return nil, err
	}
	result.Scope, result.Name, result.Connector = row.ComponentScope, row.ComponentName, row.DefaultConnectorName
	result.Driver, result.SecretRef = row.Driver, row.SecretRef
	if row.DsnTemplate != nil {
		result.DSN = *row.DsnTemplate
	}
	result.Options = append(json.RawMessage(nil), row.OptionsJson...)
	result.SourceRevision, result.SpecHash = row.SourceRevision, row.SpecHash
	result.DQL = row.GeneratedDql
	if strings.TrimSpace(result.DQL) == "" {
		result.DQL = row.AuthoredDql
	}
	if authoring {
		result.Policy = result.Policy.ForReader(result.ReportID, result.VersionNo, result.SourceRevision)
	}
	requireSecurity := authoring && result.Policy.Security != nil && result.Policy.Security.RequireSecurityPredicate
	var predicatePackages []string
	if result.Policy.Security != nil {
		predicatePackages = append([]string(nil), result.Policy.Security.PredicatePackages...)
	}
	if d.SourceValidator != nil {
		if hookErr := d.SourceValidator(ctx, sourcevalidation.Input{RequireSecurityPredicate: requireSecurity, PredicatePackages: predicatePackages, NamespaceID: row.NamespaceId, ComponentID: reportID, VersionNo: versionNo, SourceRevision: result.SourceRevision, Package: result.Scope, AuthoredDQL: row.AuthoredDql, DQL: result.DQL}); hookErr != nil {
			return nil, runtimevalidation.Wrap("source_policy", hookErr)
		}
	}
	if strings.TrimSpace(result.DSN) == "" && strings.TrimSpace(result.SecretRef) == "" {
		return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "reader connector has no DSN"}
	}
	loaded, loadErr := studiors.Load(ctx, d.StudioDB, []studiors.Version{{ReportID: reportID, VersionNo: versionNo}})
	if loadErr != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "load reader resources", Cause: loadErr}
	}
	result.Resources = loaded.ByVersion[studiors.Version{ReportID: reportID, VersionNo: versionNo}]
	result.ResourceHash = loaded.Fingerprints[studiors.Version{ReportID: reportID, VersionNo: versionNo}]
	result.ResourceStore, result.ResourceFolders = loaded.Store, loaded.Folders
	result.Connectors, err = d.activeConnectors(ctx, row.NamespaceId)
	if err != nil {
		return nil, err
	}
	// Admission to the reader already permits use of its active global default.
	// A local override still requires an eligible scoped binding.
	if row.BindingScopeId == "" {
		return &result, nil
	}
	for _, c := range result.Connectors {
		if c.Name == result.Connector {
			return &result, nil
		}
	}
	return nil, &sdk.Error{Code: sdk.ErrorUnavailable, Message: "reader requires an active authorized connector"}
}

func (d Dynamic) activeConnectors(ctx context.Context, ns string) ([]connectorDefinition, error) {
	reader := d.Connectors
	if reader == nil {
		var err error
		reader, err = NewConnectorReader(d.StudioDB)
		if err != nil {
			return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "initialize active Studio connectors", Cause: err}
		}
		defer reader.Close(context.Background())
	}
	var result []connectorDefinition
	var err error
	if principal, ok := sdk.PrincipalFromContext(ctx); ok {
		result, err = reader.listForPrincipal(ctx, principal.Subject, ns)
	} else {
		result, err = reader.listAll(ctx, ns)
	}
	if err != nil {
		return nil, &sdk.Error{Code: sdk.ErrorInternal, Message: "load active Studio connectors", Cause: err}
	}
	return result, nil
}

type sources struct {
	SQL         *dsql.SQLComponent
	Connections column.Connections
	opened      []*sql.DB
	definitions map[string]connectorDefinition
	captured    map[string]connectorDefinition
}

func (s *sources) Close() {
	for _, db := range s.opened {
		_ = db.Close()
	}
}

// openSources derives connector usage from Datly's compiled view metadata and
// binds exact Studio connector names to both transcription and execution. No
// connector aliases or per-view Studio registry are maintained here.
func openSources(ctx context.Context, definition *definition, dql string, constants ...*constant.Values) (*sources, error) {
	available := map[string]connectorDefinition{}
	for _, item := range definition.Connectors {
		item.Options = append(json.RawMessage(nil), item.Options...)
		available[item.Name] = item
	}
	if _, ok := available[definition.Connector]; !ok && (strings.TrimSpace(definition.DSN) != "" || strings.TrimSpace(definition.SecretRef) != "") {
		available[definition.Connector] = connectorDefinition{Name: definition.Connector, Driver: definition.Driver, DSN: definition.DSN, SecretRef: definition.SecretRef, Options: append(json.RawMessage(nil), definition.Options...)}
	}
	names := make([]string, 0, len(available))
	for name := range available {
		names = append(names, name)
	}
	required := requiredConnectors(ctx, definition, dql, names, constants...)
	result := &sources{Connections: column.Connections{}, definitions: available, captured: map[string]connectorDefinition{}}
	if err := result.require(ctx, definition, required, constants...); err != nil {
		result.Close()
		return nil, err
	}
	return result, nil
}

// require acquires exact connector names through the same secret and connection
// initialization path for ordinary reads and native-discovered warmup targets.
// Its owner closes every acquired connection, including after partial failure.
func (s *sources) require(ctx context.Context, definition *definition, names []string, constants ...*constant.Values) error {
	if s.captured == nil {
		s.captured = map[string]connectorDefinition{}
	}
	var acquired []string
	for _, name := range names {
		if _, exists := s.Connections[name]; exists {
			continue
		}
		item, ok := s.definitions[name]
		if !ok {
			return &sdk.Error{Code: sdk.ErrorUnavailable, Message: fmt.Sprintf("Datly reader requires active Studio connector %q", name)}
		}
		resolvedDSN, err := connectorsecret.Resolve(ctx, definition.Secrets, item.DSN, item.SecretRef, firstConstants(constants))
		if err != nil {
			return &sdk.Error{Code: sdk.ErrorUnavailable, Message: fmt.Sprintf("resolve Studio connector %q secret", name), Cause: err}
		}
		if strings.TrimSpace(resolvedDSN) == "" {
			return &sdk.Error{Code: sdk.ErrorUnavailable, Message: fmt.Sprintf("Studio connector %q has no DSN", name)}
		}
		item.DSN = resolvedDSN
		item.Options = append(json.RawMessage(nil), item.Options...)
		db, err := sql.Open(normalizeDriver(item.Driver), item.DSN)
		if err != nil {
			return &sdk.Error{Code: sdk.ErrorUnavailable, Message: fmt.Sprintf("open Studio connector %q", name), Cause: err}
		}
		if err = connectorinit.Configure(ctx, db, item.Driver, item.Options); err != nil {
			_ = db.Close()
			return &sdk.Error{Code: sdk.ErrorUnavailable, Message: fmt.Sprintf("configure Studio connector %q", name), Cause: err}
		}
		s.captured[name] = item
		s.opened = append(s.opened, db)
		s.Connections[name] = db
		acquired = append(acquired, name)
		if name == definition.Connector {
			s.SQL = &dsql.SQLComponent{DB: db}
		}
	}
	if s.SQL == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: fmt.Sprintf("default Studio connector %q is not active", definition.Connector)}
	}
	for _, name := range acquired {
		if err := s.SQL.RegisterConnector(name, s.Connections[name]); err != nil {
			return &sdk.Error{Code: sdk.ErrorInternal, Message: "register Datly SQL connector", Cause: err}
		}
	}
	return nil
}

func requiredConnectors(ctx context.Context, definition *definition, dql string, available []string, constants ...*constant.Values) []string {
	required := map[string]bool{definition.Connector: true}
	inspection := readerbuilder.New(readerbuilder.Config{Const: firstConstants(constants), Resources: definition.Resources, Types: definition.Types, Scope: definition.Scope, Name: definition.Name, AvailableConnectors: available}).Apply(ctx, readerbuilder.Request{DQL: dql, Operation: readerbuilder.Operation{Type: readerbuilder.OperationInspect}})
	if inspection.Structure != nil {
		for _, occurrence := range inspection.Structure.Functions {
			if strings.EqualFold(occurrence.Name, "use_connector") && len(occurrence.Args) > 1 {
				required[trimDQLString(occurrence.Args[1])] = true
			}
		}
		if component := inspection.Structure.Component; component != nil {
			if component.Settings != nil && strings.TrimSpace(component.Settings.DefaultConnector) != "" {
				required[component.Settings.DefaultConnector] = true
			}
			collectViewConnectors(component.RootView, required)
			for _, view := range component.Views {
				collectViewConnectors(view, required)
			}
		}
	}
	result := make([]string, 0, len(required))
	for name := range required {
		if strings.TrimSpace(name) != "" {
			result = append(result, name)
		}
	}
	sort.Strings(result)
	return result
}

func collectViewConnectors(view *spec.View, target map[string]bool) {
	if view == nil {
		return
	}
	if view.Source != nil && view.Source.Bindings != nil && strings.TrimSpace(view.Source.Bindings.Connector) != "" {
		target[view.Source.Bindings.Connector] = true
	}
	for _, relation := range view.Relations {
		if relation != nil {
			collectViewConnectors(relation.View, target)
		}
	}
}

func trimDQLString(value string) string {
	return strings.Trim(strings.TrimSpace(value), "'\"")
}

func normalizeDriver(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "sqlite3":
		return "sqlite"
	case "viant/bigquery":
		return "bigquery"
	case "pg", "pgx":
		return "postgres"
	default:
		return strings.TrimSpace(driver)
	}
}

func firstConstants(values []*constant.Values) *constant.Values {
	if len(values) > 0 {
		return values[0]
	}
	return nil
}
