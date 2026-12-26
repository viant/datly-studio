// Package sqltransport is the canonical SQLite/MySQL-backed SDK transport.
// It speaks SDK DTOs only; Forge does not need to know about Studio control
// services or the generated component implementation.
package sqltransport

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/predicatepolicy"
	"github.com/viant/datly-studio/internal/settingstore"
	"github.com/viant/datly-studio/runtime/reporting"
	resourcecheckstore "github.com/viant/datly-studio/studio/report_versions/store_resource_check"
	"github.com/viant/datly-studio/studio/settings"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/internal/namespaceroles"
	"github.com/viant/datly-studio/internal/namespacevalidation"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	"github.com/viant/datly-studio/internal/readerinspection"
	"github.com/viant/datly-studio/internal/reportcapability"
	"github.com/viant/datly-studio/internal/runtimevalidation"
	"github.com/viant/datly-studio/internal/versionidentity"
	"github.com/viant/datly-studio/runtime/accesscontext"
	studiors "github.com/viant/datly-studio/runtime/resources"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/sdk/connectivity"
	publicationstore "github.com/viant/datly-studio/sdk/transport/sql/internal/publications"
	"github.com/viant/datly-studio/studio/codeccatalog"
	exact "github.com/viant/datly-studio/studio/connectors/store_catalog"
	connectorconfig "github.com/viant/datly-studio/studio/connectors/store_config"
	connectorinsert "github.com/viant/datly-studio/studio/connectors/store_insert"
	connectorstatus "github.com/viant/datly-studio/studio/connectors/store_status"
	"github.com/viant/datly-studio/studio/predicatecatalog"
	publicationactivate "github.com/viant/datly-studio/studio/report_publications/store_activate"
	publicationdelete "github.com/viant/datly-studio/studio/report_publications/store_delete"
	publicationinsert "github.com/viant/datly-studio/studio/report_publications/store_insert"
	publicationrecover "github.com/viant/datly-studio/studio/report_publications/store_recover"
	publicationstage "github.com/viant/datly-studio/studio/report_publications/store_stage"
	versionedit "github.com/viant/datly-studio/studio/report_versions/store_edit"
	versioninsert "github.com/viant/datly-studio/studio/report_versions/store_insert"
	versionvalidation "github.com/viant/datly-studio/studio/report_versions/store_validation"
	reportconfig "github.com/viant/datly-studio/studio/reports/store_config"
	reportinsert "github.com/viant/datly-studio/studio/reports/store_insert"
	"github.com/viant/datly/authoring/readerbuilder"
	dexec "github.com/viant/datly/exec"
	datlyreport "github.com/viant/datly/report"
	"github.com/viant/datly/spec"
	"github.com/viant/datly/transcribe"
	"github.com/viant/datly/transcribe/dql"
	"github.com/viant/datly/typecatalog"
	xhandler "github.com/viant/xdatly/handler"
)

type PreviewExecutor interface {
	Execute(context.Context, string, int, sdk.PreviewInput) (*sdk.PreviewResult, error)
}

const previewExecutionTimeout = 30 * time.Second

type ViewTester interface {
	TestView(context.Context, string, int, string, sdk.ViewTestInput) (*sdk.ViewTestResult, error)
}

type RelationTester interface {
	TestRelation(context.Context, string, int, string, sdk.ViewTestInput) (*sdk.RelationTestResult, error)
}

type CubeComposeTester interface {
	TestCompose(context.Context, string, int, sdk.CubeComposeTestInput) (*sdk.CubeComposeTestResult, error)
}

type WarmupExecutor interface {
	Warmup(context.Context, string, int) (*sdk.WarmupResult, error)
}

type CacheViewInvalidator interface {
	InvalidatePublishedCacheView(context.Context, string, int, string, string) ([]dexec.CacheInvalidation, error)
}

type VersionValidator interface {
	Validate(context.Context, string, int) error
}

type RuntimeActivator interface {
	Reload(context.Context, int64) error
}

type RuntimeActivatorFunc func(context.Context, int64) error

func (f RuntimeActivatorFunc) Reload(ctx context.Context, generation int64) error {
	return f(ctx, generation)
}

type RuntimeHostProbe interface {
	ProbeRuntime(context.Context) (*sdk.RuntimeHost, error)
}

type RuntimeHostProbeFunc func(context.Context) (*sdk.RuntimeHost, error)

func (f RuntimeHostProbeFunc) ProbeRuntime(ctx context.Context) (*sdk.RuntimeHost, error) {
	return f(ctx)
}

// AuthorizationRequest describes one SDK operation without leaking storage or
// generated-component types to the authorization implementation.
type AuthorizationRequest struct {
	ConnectorScopeID string
	Operation        string
	ReportID         string
	VersionNo        string
	ConnectorName    string
	NamespaceName    string
	OwnerID          string
	Permission       string
}

// Authorizer is mandatory for the in-process SQL transport. HTTP transports
// can adapt their verified request principal to this same contract.
type Authorizer interface {
	Authorize(context.Context, AuthorizationRequest) error
}

type AuthorizerFunc func(context.Context, AuthorizationRequest) error

func (f AuthorizerFunc) Authorize(ctx context.Context, request AuthorizationRequest) error {
	return f(ctx, request)
}

type releaseUseMarkerKey struct{}

// MarkReleaseUse is called only by the trusted authorizer after a release
// grant, never from request input. It enables the post-preview revocation
// fence without adding an extra check to ordinary Studio preview requests.
func MarkReleaseUse(ctx context.Context) {
	if marker, ok := ctx.Value(releaseUseMarkerKey{}).(*bool); ok && marker != nil {
		*marker = true
	}
}

type ContractInspector interface {
	InspectContract(context.Context, string, int) (*spec.Component, error)
}

type PreviewInputInspector interface {
	InspectPreviewInput(context.Context, string, int) (*sdk.PreviewInputContract, error)
}

type EffectiveWarmupInspector interface {
	InspectEffectiveWarmup(context.Context, string, int) (*sdk.EffectiveWarmupInspection, error)
}

// ExecutionMetadataInspector resolves requested projections through one native
// contract and connector lifetime. Each projection retains its own error.
type ExecutionMetadataInspector interface {
	InspectExecutionMetadata(context.Context, string, int, bool, bool) (*sdk.PreviewInputContract, *sdk.EffectiveWarmupInspection, error, error)
}

type CandidateContractInspector interface {
	InspectCandidateContract(context.Context, string, int, string) (*spec.Component, error)
}

type Transport struct {
	Reporting reporting.Config `yaml:"-" json:"-"`
	// ReaderCaches is trusted host configuration, never operation input. Only
	// enabled storage map keys are advertised to the native Reader Builder.
	ReaderCaches map[string]*spec.CacheSettings

	// WarmupOperationTimeout is trusted host startup configuration, never input.
	// Nil preserves five minutes; embedding hosts validate through host.Config.
	WarmupOperationTimeout *string

	// AuthoringModule is trusted host configuration, never request data.
	AuthoringModule string
	// ReleaseNamespace is a trusted startup capability. Empty hides native
	// releases regardless of static tool annotations.
	ReleaseNamespace           string
	ReleaseManagementAvailable bool
	RuntimeTypes               *typecatalog.Catalog
	ContractInspector          ContractInspector
	DB                         *sql.DB
	// ComponentInvoker runs linked reader/writer components in the caller's
	// Datly database unit. Native mutations must use it instead of opening a
	// second transaction and compiling a separate child runtime.
	ComponentInvoker         dexec.ComponentInvoker
	Now                      func() time.Time
	Preview                  PreviewExecutor
	ViewTester               ViewTester
	RelationTester           RelationTester
	ComposeTester            CubeComposeTester
	Warmup                   WarmupExecutor
	CacheInvalidator         CacheViewInvalidator
	Validator                VersionValidator
	Activator                RuntimeActivator
	RuntimeProbe             RuntimeHostProbe
	Authorizer               Authorizer
	SystemCredentialProvider sdk.SystemCredentialProvider
	Probe                    sdk.ConnectorProbe
	SchemaSearch             sdk.SchemaSearcher
	Catalog                  sdk.CatalogExplorer
	SQLTester                sdk.ConnectorSQLTester
	Predicates               *predicatecatalog.Catalog
	predicateReaderMu        sync.Mutex
	predicateReader          *authorizationPredicateReader
	capabilityReaderMu       sync.Mutex
	capabilityReader         *reportcapability.Reader
	aclReaderMu              sync.Mutex
	aclReader                *aclStoreReader
	publicationReaderMu      sync.Mutex
	publicationReader        *publicationEventStoreReader
	publicationMu            sync.Mutex
	warmupMu                 sync.Mutex
}

func (t *Transport) Invoke(ctx context.Context, operation string, input, output any) error {
	if t == nil || t.DB == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "Studio database is unavailable"}
	}
	// Namespace management and globally shared connectors are control-plane
	// operations. A revoked selection must not prevent choosing another workspace.
	if !strings.HasPrefix(operation, "namespaces.") && !strings.HasPrefix(operation, "connectors.") {
		var namespaceErr error
		ctx, namespaceErr = t.resolveNamespace(ctx)
		if namespaceErr != nil {
			return namespaceErr
		}
	}
	var releaseUsed *bool
	if operation == sdk.OperationPreviewExecute {
		releaseUsed = new(bool)
		ctx = context.WithValue(ctx, releaseUseMarkerKey{}, releaseUsed)
	}
	if err := t.authorize(ctx, operation, input); err != nil {
		return err
	}
	switch operation {
	case "access.list":
		return t.listAccessResources(ctx, input, output)
	case sdk.OperationVersionLoadDQL, sdk.OperationVersionLoadArchive:
		return t.loadDQL(ctx, operation, input, output)
	case sdk.OperationVersionDownload:
		return t.downloadComponent(ctx, input, output)
	case sdk.OperationConnectorCreate:
		return t.createConnector(ctx, input, output)
	case sdk.OperationConnectorGet:
		return t.getConnector(ctx, input, output)
	case sdk.OperationConnectorList:
		return t.listConnectors(ctx, input, output)
	case sdk.OperationConnectorUpdate:
		return t.updateConnector(ctx, input, output)
	case sdk.OperationConnectorActivate, sdk.OperationConnectorDisable:
		return t.setConnectorStatus(ctx, operation, input, output)
	case sdk.OperationConnectorDelete:
		return t.deleteConnector(ctx, input)
	case sdk.OperationConnectorTest:
		return t.testConnector(ctx, input, output)
	case sdk.OperationConnectorSearch, sdk.OperationConnectorDiscover, sdk.OperationConnectorSchemas, sdk.OperationConnectorTables, sdk.OperationConnectorTable, sdk.OperationConnectorTestSQL:
		return t.connectorCatalog(ctx, operation, input, output)
	case sdk.OperationNamespaceSettingsGet, sdk.OperationNamespaceSettingsUpdate:
		return t.namespaceSettings(ctx, operation, input, output)
	case sdk.OperationNamespaceCreate:
		return t.createNamespace(ctx, input, output)
	case sdk.OperationNamespaceGet:
		return t.getNamespace(ctx, input, output)
	case sdk.OperationNamespaceList:
		return t.listNamespaces(ctx, input, output)
	case sdk.OperationNamespaceUpdate:
		return t.updateNamespace(ctx, input, output)
	case sdk.OperationNamespaceDelete:
		return t.deleteNamespace(ctx, input)
	case sdk.OperationAuthorizationPredicateCreate:
		return t.createAuthorizationPredicate(ctx, input, output)
	case sdk.OperationAuthorizationPredicateGet:
		return t.getAuthorizationPredicate(ctx, input, output)
	case sdk.OperationAuthorizationPredicateList:
		return t.listAuthorizationPredicates(ctx, input, output)
	case sdk.OperationAuthorizationPredicateUpdate:
		return t.updateAuthorizationPredicate(ctx, input, output)
	case sdk.OperationAuthorizationPredicateDelete:
		return t.deleteAuthorizationPredicate(ctx, input)
	case sdk.OperationAuthorizationPredicateTypes:
		return t.scopedAuthorizationPredicateTypes(ctx, input, output)
	case sdk.OperationComponentDelete, sdk.OperationVersionDelete:
		return t.deleteNative(ctx, operation, input, output)
	case sdk.OperationComponentCreate:
		return t.createReport(ctx, input, output)
	case sdk.OperationComponentGet:
		return t.getReport(ctx, input, output)
	case sdk.OperationComponentList:
		return t.listReports(ctx, input, output)
	case sdk.OperationComponentUpdate:
		return t.updateReport(ctx, input, output)
	case sdk.OperationVersionCreate:
		return t.createVersion(ctx, input, output)
	case sdk.OperationVersionGet:
		return t.getVersion(ctx, input, output)
	case sdk.OperationVersionList:
		return t.listVersions(ctx, input, output)
	case sdk.OperationVersionApply:
		return t.applyVersionEdit(ctx, input, output)
	case sdk.OperationVersionValidate:
		return t.validateVersion(ctx, input, output)
	case sdk.OperationVersionExportDQL:
		return t.exportDQL(ctx, input, output)
	case sdk.OperationVersionInspect:
		return t.inspectVersion(ctx, input, output)
	case sdk.OperationVersionBuilder:
		return t.applyReaderBuilder(ctx, input, output)
	case sdk.OperationVersionTestView:
		return t.testVersionView(ctx, input, output)
	case sdk.OperationVersionTestRelation:
		return t.testVersionRelation(ctx, input, output)
	case sdk.OperationVersionTestCompose:
		return t.testVersionCompose(ctx, input, output)
	case sdk.OperationWarmupScheduleGet, sdk.OperationWarmupScheduleSave, sdk.OperationWarmupScheduleDelete:
		return t.ManageWarmupSchedule(ctx, operation, input, output)
	case sdk.OperationVersionWarmup:
		return t.warmupVersion(ctx, input, output)
	case sdk.OperationVersionInvalidateCache:
		return t.invalidateVersionCache(ctx, input, output)
	case sdk.OperationVersionWarmupGet:
		return t.getWarmupRun(ctx, input, output)
	case sdk.OperationVersionWarmupList:
		return t.listWarmupRuns(ctx, input, output)
	case sdk.OperationVersionDescriptor:
		return t.versionDescriptor(ctx, input, output)
	case sdk.OperationPreviewExecute:
		if err := t.preview(ctx, input, output); err != nil {
			return err
		}
		// A released exact component may be revoked while its fresh preview
		// query runs. Ordinary previews retain their single authorization check.
		if releaseUsed != nil && *releaseUsed {
			return t.authorize(ctx, operation, input)
		}
		return nil
	case sdk.OperationPublicationPublish:
		return t.publish(ctx, input, output, "publish")
	case sdk.OperationPublicationGet:
		var in struct {
			ReportID string `json:"reportId"`
		}
		if err := decode(input, &in); err != nil {
			return invalid(err)
		}
		return t.getPublication(ctx, in.ReportID, output)
	case sdk.OperationPublicationRemove:
		return t.unpublish(ctx, input, output)
	case sdk.OperationPublicationRollback:
		return t.publish(ctx, input, output, "rollback")
	case sdk.OperationPublicationEventsList:
		return t.listPublicationEvents(ctx, input, output)
	case sdk.OperationRuntimeStatus:
		return t.runtimeStatus(ctx, output)
	case sdk.OperationResourcesGet, sdk.OperationResourcesUpsertFile, sdk.OperationResourcesDeleteFile,
		sdk.OperationResourcesUpsertFolder, sdk.OperationResourcesDeleteFolder, sdk.OperationResourcesUpsertSkill, sdk.OperationResourcesDeleteSkill:
		return t.resources(ctx, operation, input, output)
	case sdk.OperationACLList, sdk.OperationACLUpsert, sdk.OperationACLDelete:
		return t.acl(ctx, operation, input, output)
	default:
		return &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "unsupported SDK operation", Field: "operation"}
	}
}

func (t *Transport) connectorCatalog(ctx context.Context, operation string, input, output any) error {
	if operation != sdk.OperationConnectorTestSQL && operation != sdk.OperationConnectorSearch && t.Catalog == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "connector catalog explorer is not configured"}
	}
	if operation == sdk.OperationConnectorTestSQL && t.SQLTester == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "connector SQL tester is not configured"}
	}
	var envelope struct {
		Name    string          `json:"name"`
		ScopeID *string         `json:"scopeId"`
		Input   json.RawMessage `json:"input"`
	}
	if err := decode(input, &envelope); err != nil {
		return invalid(err)
	}
	var connector *connectorValue
	var err error
	if envelope.ScopeID == nil {
		connector, err = t.getConnectorValue(ctx, envelope.Name, "run")
	} else {
		scopeID := *envelope.ScopeID
		if scopeID == "" || strings.TrimSpace(envelope.Name) == "" {
			return invalid(errors.New("local connector scopeId and name are required"))
		}
		if selected, exists := sdk.NamespaceSelectionFromContext(ctx); exists && selected != scopeID {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Connector scope does not match the selected namespace"}
		}
		rows, readErr := t.readConnectorCatalog(ctx, connectorCatalogRequest{Name: envelope.Name, ReaderNamespace: scopeID, ScopeID: scopeID, Permission: "run", Limit: 2})
		if readErr != nil {
			return internal(readErr)
		}
		if len(rows) != 1 {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio authorization denied"}
		}
		connector = &connectorValue{*rows[0]}
	}
	if err != nil {
		return err
	}
	if connector.Status != "active" {
		return &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: "connector must be active before browsing schema"}
	}
	switch operation {
	case sdk.OperationConnectorSearch:
		if t.SchemaSearch == nil {
			return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "connector schema search is not configured"}
		}
		principal, ok := sdk.PrincipalFromContext(ctx)
		if !ok {
			return &sdk.Error{Code: sdk.ErrorUnauthorized, Message: "verified principal is required for schema search"}
		}
		var request sdk.SchemaSearchInput
		if err = decode(envelope.Input, &request); err != nil {
			return invalid(err)
		}
		result, searchErr := t.SchemaSearch.Search(ctx, &connector.Connector, principal, request)
		if searchErr != nil {
			return searchErr
		}
		return assign(output, result)
	case sdk.OperationConnectorTestSQL:
		var request sdk.SQLTestInput
		if err = decode(envelope.Input, &request); err != nil {
			return invalid(err)
		}
		result, testErr := t.SQLTester.TestSQL(ctx, &connector.Connector, request)
		if testErr != nil {
			return testErr
		}
		return assign(output, result)
	case sdk.OperationConnectorDiscover:
		explorer, ok := t.Catalog.(sdk.DatabaseDiscoverer)
		if !ok {
			return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "database discovery is not configured"}
		}
		var request sdk.DatabaseDiscoveryInput
		if err = decode(envelope.Input, &request); err != nil {
			return invalid(err)
		}
		result, err := explorer.Discover(ctx, &connector.Connector, request)
		if err != nil {
			return internal(err)
		}
		return assign(output, result)
	case sdk.OperationConnectorSchemas:
		var request sdk.SchemaCatalogInput
		if err = decode(envelope.Input, &request); err != nil {
			return invalid(err)
		}
		result, exploreErr := t.Catalog.Schemas(ctx, &connector.Connector, request)
		if exploreErr != nil {
			return internal(exploreErr)
		}
		return assign(output, result)
	case sdk.OperationConnectorTables:
		var request sdk.TableCatalogInput
		if err = decode(envelope.Input, &request); err != nil {
			return invalid(err)
		}
		result, exploreErr := t.Catalog.Tables(ctx, &connector.Connector, request)
		if exploreErr != nil {
			return internal(exploreErr)
		}
		return assign(output, result)
	case sdk.OperationConnectorTable:
		var request sdk.TableDetailInput
		if err = decode(envelope.Input, &request); err != nil {
			return invalid(err)
		}
		result, exploreErr := t.Catalog.Table(ctx, &connector.Connector, request)
		if exploreErr != nil {
			return internal(exploreErr)
		}
		return assign(output, result)
	}
	return invalid(errors.New("unsupported connector catalog operation"))
}

func (t *Transport) authorize(ctx context.Context, operation string, input any) error {
	if t.Authorizer == nil {
		return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio authorization is required"}
	}
	var identity struct {
		ScopeID   string `json:"scopeId"`
		ReportID  string `json:"reportId"`
		VersionNo int    `json:"versionNo"`
		ID        string `json:"id"`
		Name      string `json:"name"`
		OwnerID   string `json:"ownerId"`
	}
	if input != nil {
		if err := decode(input, &identity); err != nil {
			return invalid(err)
		}
	}
	permission := "view"
	switch operation {
	case sdk.OperationVersionLoadDQL, sdk.OperationVersionLoadArchive:
		permission = "dql"
	case sdk.OperationConnectorCreate, sdk.OperationConnectorUpdate, sdk.OperationConnectorActivate, sdk.OperationConnectorDisable, sdk.OperationConnectorDelete,
		sdk.OperationNamespaceSettingsUpdate, sdk.OperationNamespaceCreate, sdk.OperationNamespaceUpdate, sdk.OperationNamespaceDelete,
		sdk.OperationComponentCreate, sdk.OperationComponentUpdate, sdk.OperationVersionCreate, sdk.OperationVersionApply, sdk.OperationVersionValidate, sdk.OperationVersionBuilder,
		sdk.OperationResourcesUpsertFile, sdk.OperationResourcesDeleteFile, sdk.OperationResourcesUpsertFolder, sdk.OperationResourcesDeleteFolder, sdk.OperationResourcesUpsertSkill, sdk.OperationResourcesDeleteSkill:
		permission = "edit"
	case sdk.OperationPreviewExecute, sdk.OperationVersionTestView, sdk.OperationVersionTestRelation, sdk.OperationVersionTestCompose:
		permission = "run"
	case sdk.OperationVersionExportDQL, sdk.OperationVersionDownload:
		permission = "dql"
	case sdk.OperationACLUpsert, sdk.OperationACLDelete,
		sdk.OperationAuthorizationPredicateCreate, sdk.OperationAuthorizationPredicateGet, sdk.OperationAuthorizationPredicateList, sdk.OperationAuthorizationPredicateUpdate, sdk.OperationAuthorizationPredicateDelete, sdk.OperationAuthorizationPredicateTypes:
		permission = "publish"
	case sdk.OperationPublicationPublish, sdk.OperationPublicationRemove, sdk.OperationPublicationRollback, sdk.OperationPublicationEventsList, sdk.OperationRuntimeStatus, sdk.OperationVersionWarmup, sdk.OperationVersionWarmupGet, sdk.OperationVersionWarmupList, sdk.OperationVersionInvalidateCache, sdk.OperationWarmupScheduleGet, sdk.OperationWarmupScheduleSave, sdk.OperationWarmupScheduleDelete:
		permission = "publish"
	}
	// resolveNamespace has already verified the selected namespace's visibility.
	// Its endpoint must be discoverable before the first component is created;
	// unscoped status still requires the existing global publish authority.
	if operation == sdk.OperationRuntimeStatus {
		if _, selected := selectedNamespace(ctx); selected {
			permission = "view"
		}
	}
	reportID := identity.ReportID
	if reportID == "" && strings.HasPrefix(operation, "components.") {
		reportID = identity.ID
	}
	connectorName := ""
	namespaceName := ""
	if strings.HasPrefix(operation, "connectors.") {
		connectorName = identity.Name
	}
	if strings.HasPrefix(operation, "namespaces.") {
		namespaceName = identity.Name
	}
	if operation == sdk.OperationNamespaceCreate {
		namespaceName = ""
	}
	if operation == sdk.OperationConnectorCreate {
		connectorName = ""
	}
	if operation == sdk.OperationComponentCreate {
		reportID = ""
	}
	if _, scoped := selectedNamespace(ctx); scoped && reportID != "" && operation != sdk.OperationPublicationEventsList {
		rows, err := t.readReportCatalog(ctx, reportCatalogRequest{ID: reportID, Limit: 2, Unscoped: true})
		if err != nil || len(rows) != 1 {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Component is outside the selected namespace", Cause: err}
		}
	}
	version := ""
	if identity.VersionNo > 0 {
		version = strconv.Itoa(identity.VersionNo)
	}
	if err := t.Authorizer.Authorize(ctx, AuthorizationRequest{Operation: operation, ReportID: reportID, VersionNo: version, ConnectorName: connectorName, ConnectorScopeID: identity.ScopeID, NamespaceName: namespaceName, OwnerID: identity.OwnerID, Permission: permission}); err != nil {
		var sdkErr *sdk.Error
		if errors.As(err, &sdkErr) {
			return err
		}
		return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio authorization denied", Cause: err}
	}
	return nil
}

func (t *Transport) now() time.Time {
	if t.Now != nil {
		return t.Now().UTC()
	}
	return time.Now().UTC()
}

func decode(input, target any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, target); err != nil {
		return err
	}
	return nil
}

func (t *Transport) createConnector(ctx context.Context, input, output any) error {
	var in sdk.CreateConnectorInput
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Driver) == "" {
		return invalid(errors.New("name and driver are required"))
	}
	if err := connectorkey.ValidateName(in.Name); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.OwnerID) == "" {
		principal, ok := sdk.PrincipalFromContext(ctx)
		if !ok {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio principal is required"}
		}
		in.OwnerID = principal.Subject
	}
	now := t.now()
	options := string(in.Options)
	if options == "" {
		options = "{}"
	}
	if in.ScopeID != nil {
		principal, ok := sdk.PrincipalFromContext(ctx)
		if !ok || principal.Subject != in.OwnerID {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "verified Studio owner is required"}
		}
	}
	binding := &connectorinsert.StoredConnector{
		Name: in.Name, Driver: in.Driver, DsnTemplate: namespaceOptionalDescription(in.DSNTemplate),
		SecretRef: namespaceOptionalDescription(in.SecretRef), Description: namespaceOptionalDescription(in.Description),
		OwnerId: in.OwnerID, Status: "draft", OptionsJson: json.RawMessage(options), Etag: 1,
		CreatedAt: now, UpdatedAt: now,
		Has: &connectorinsert.StoredConnectorHas{Name: true, Driver: true, DsnTemplate: true,
			SecretRef: true, Description: true, OwnerId: true, Status: true, OptionsJson: true,
			Etag: true, CreatedAt: true, UpdatedAt: true},
	}
	err := connectorinsert.Insert(ctx, t.DB, in.ScopeID, binding)
	if err != nil {
		if errors.Is(err, connectorinsert.ErrManagementDenied) {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: err.Error()}
		}
		if errors.Is(err, connectorinsert.ErrInvalidKey) {
			return invalid(err)
		}
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "connector already exists"}
		}
		return classify(err, "connector", in.Name)
	}
	if in.ScopeID != nil {
		return assign(output, &sdk.Connector{ScopeID: *in.ScopeID, Name: in.Name, Driver: in.Driver, OwnerID: in.OwnerID, Description: in.Description, Status: "draft", Options: json.RawMessage(options), DSNConfigured: in.DSNTemplate != "", SecretConfigured: in.SecretRef != "", ETag: binding.Etag, CreatedAt: now, UpdatedAt: now})
	}
	return t.getConnector(ctx, struct {
		Name string `json:"name"`
	}{in.Name}, output)
}

func (t *Transport) getConnector(ctx context.Context, input, output any) error {
	var in struct {
		ScopeID *string `json:"scopeId"`
		Name    string  `json:"name"`
	}
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	value, err := t.exactConnector(ctx, in.Name, in.ScopeID, "view")
	if err != nil {
		return err
	}
	return assign(output, &value.Connector)
}

type connectorList struct {
	EffectiveForNamespaceID        *string `json:"effectiveForNamespaceId"`
	IncludeScoped                  bool
	Query, Status, OwnerID, Driver string
	Limit, Offset                  int
}

func (t *Transport) listConnectors(ctx context.Context, input, output any) error {
	var in connectorList
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	if in.Offset < 0 {
		in.Offset = 0
	}
	request := connectorCatalogRequest{Permission: "view", IncludeScoped: in.IncludeScoped, Query: in.Query, Status: in.Status,
		OwnerID: in.OwnerID, Driver: in.Driver, Limit: limit, Offset: in.Offset}
	if in.EffectiveForNamespaceID != nil {
		selected, err := t.resolveNamespace(sdk.WithNamespaceSelection(ctx, *in.EffectiveForNamespaceID))
		if err != nil {
			return err
		}
		ctx = selected
		request.ReaderNamespace = *in.EffectiveForNamespaceID
		request.IncludeScoped = false
		request.Permission = "run"
		if in.Status != "" && in.Status != "active" {
			return assign(output, &sdk.ConnectorPage{Items: []*sdk.Connector{}, Limit: limit, Offset: in.Offset})
		}
		request.Status = "active"
	}
	items, err := t.readConnectorCatalog(ctx, request)
	if err != nil {
		return internal(err)
	}
	page := &sdk.ConnectorPage{Items: items, Limit: limit, Offset: in.Offset}
	return assign(output, page)
}

type connectorUpdate struct {
	ScopeID *string `json:"scopeId"`
	Name    string  `json:"name"`
	Input   struct {
		Driver, DSNTemplate, SecretRef, Description *string
		Options                                     *json.RawMessage
		ETag                                        int64
	} `json:"input"`
}

func (t *Transport) updateConnector(ctx context.Context, input, output any) error {
	var in connectorUpdate
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if in.Input.ETag <= 0 {
		return invalid(errors.New("etag is required"))
	}
	current, err := t.exactConnector(ctx, in.Name, in.ScopeID, "edit")
	if err != nil {
		return err
	}
	if in.Input.Driver != nil {
		current.Driver = *in.Input.Driver
	}
	if in.Input.DSNTemplate != nil {
		current.DSNTemplate = *in.Input.DSNTemplate
	}
	if in.Input.SecretRef != nil {
		current.SecretRef = *in.Input.SecretRef
	}
	if in.Input.Description != nil {
		current.Description = *in.Input.Description
	}
	options := current.Options
	if in.Input.Options != nil {
		options = *in.Input.Options
	}
	now := t.now()
	etag := in.Input.ETag
	err = t.writeConnectorConfig(ctx, current.ScopeID, &connectorconfig.StoredConnector{
		Name: in.Name, Driver: current.Driver, DsnTemplate: namespaceOptionalDescription(current.DSNTemplate),
		SecretRef: namespaceOptionalDescription(current.SecretRef), Description: namespaceOptionalDescription(current.Description),
		OptionsJson: options, Etag: &etag, UpdatedAt: &now,
		Has: &connectorconfig.StoredConnectorHas{Name: true, Driver: true, DsnTemplate: true,
			SecretRef: true, Description: true, OptionsJson: true, Etag: true, UpdatedAt: true},
	})
	if err != nil {
		if errors.Is(err, connectorconfig.ErrEditDenied) {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio authorization denied"}
		}
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "connector etag does not match"}
		}
		return internal(err)
	}
	if in.ScopeID != nil {
		fresh, err := t.exactConnector(ctx, in.Name, in.ScopeID, "edit")
		if err != nil {
			return err
		}
		return assign(output, &fresh.Connector)
	}
	return t.getConnector(ctx, struct {
		Name string `json:"name"`
	}{in.Name}, output)
}

func (t *Transport) setConnectorStatus(ctx context.Context, operation string, input, output any) error {
	var in struct {
		ScopeID *string `json:"scopeId"`
		Name    string  `json:"name"`
		ETag    int64   `json:"etag"`
	}
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	scope := ""
	statusOperation := "activate"
	if operation == sdk.OperationConnectorDisable {
		statusOperation = "disable"
	}
	if statusOperation == "activate" || in.ScopeID != nil {
		current, err := t.exactConnector(ctx, in.Name, in.ScopeID, "edit")
		if err != nil {
			return err
		}
		scope = current.ScopeID
		if statusOperation == "activate" && current.LastTestStatus != "passed" {
			return invalid(errors.New("connector must pass a connectivity test before activation"))
		}
	}
	now, etag := t.now(), in.ETag
	err := t.writeConnectorStatus(ctx, statusOperation, scope, &connectorstatus.StoredConnector{Name: in.Name, Etag: &etag, UpdatedAt: &now,
		Has: &connectorstatus.StoredConnectorHas{Name: true, Etag: true, UpdatedAt: true}})
	if err != nil {
		if errors.Is(err, connectorstatus.ErrEditDenied) {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio authorization denied"}
		}
		if errors.Is(err, connectorstatus.ErrProbeRequired) {
			return invalid(err)
		}
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "connector etag does not match"}
		}
		return internal(err)
	}
	if scope != "" {
		current, err := t.exactConnector(ctx, in.Name, in.ScopeID, "edit")
		if err != nil {
			return err
		}
		return assign(output, &current.Connector)
	}
	return t.getConnector(ctx, struct {
		Name string `json:"name"`
	}{in.Name}, output)
}

func (t *Transport) deleteConnector(ctx context.Context, input any) error {
	var in struct {
		ScopeID *string `json:"scopeId"`
		Name    string  `json:"name"`
		ETag    int64   `json:"etag"`
	}
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	scope := ""
	if in.ScopeID == nil {
		used, err := t.connectorUsage(ctx, in.Name)
		if err != nil {
			return internal(err)
		}
		if used > 0 {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "connector is referenced by a report"}
		}
	} else {
		binding, err := t.exactConnector(ctx, in.Name, in.ScopeID, "edit")
		if err != nil {
			return err
		}
		scope = binding.ScopeID
	}
	now, etag := t.now(), in.ETag
	err := t.writeConnectorStatus(ctx, "delete", scope, &connectorstatus.StoredConnector{Name: in.Name, Etag: &etag, UpdatedAt: &now, DeletedAt: &now,
		Has: &connectorstatus.StoredConnectorHas{Name: true, Etag: true, UpdatedAt: true, DeletedAt: true}})
	if err != nil {
		if errors.Is(err, connectorstatus.ErrEditDenied) {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio authorization denied"}
		}
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			if scope != "" {
				return &sdk.Error{Code: sdk.ErrorConflict, Message: conflict.Reason}
			}
			return &sdk.Error{Code: sdk.ErrorNotFound, Message: "connector not found"}
		}
		return internal(err)
	}
	return nil
}

func (t *Transport) testConnector(ctx context.Context, input, output any) error {
	var in struct {
		ScopeID *string `json:"scopeId"`
		Name    string  `json:"name"`
	}
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	value, err := t.exactConnector(ctx, in.Name, in.ScopeID, "edit")
	if err != nil {
		return err
	}
	if t.Probe == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "connector probe is not configured"}
	}
	result, probeErr := t.Probe.Probe(ctx, &value.Connector)
	if result == nil {
		result = &sdk.ConnectorTestResult{}
	}
	result.Name, result.TestedAt = value.Name, t.now()
	if probeErr != nil {
		result.Status = "failed"
		// A driver or secret resolver error can contain the connection string.
		result.ErrorCode, result.Message = connectivity.Diagnostic(probeErr)
	} else if result.Status == "" {
		result.Status = "passed"
	}
	now, etag := t.now(), value.ETag
	status, code, testedAt := result.Status, namespaceOptionalDescription(result.ErrorCode), result.TestedAt
	err = t.writeConnectorStatus(ctx, "probe", value.ScopeID, &connectorstatus.StoredConnector{Name: value.Name, Etag: &etag, UpdatedAt: &now,
		LastTestStatus: &status, LastTestErrorCode: code, LastTestedAt: &testedAt,
		Has: &connectorstatus.StoredConnectorHas{Name: true, Etag: true, UpdatedAt: true,
			LastTestStatus: true, LastTestErrorCode: true, LastTestedAt: true}})
	if err != nil {
		if errors.Is(err, connectorstatus.ErrEditDenied) {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio authorization denied"}
		}
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "connector changed during connectivity test"}
		}
		return internal(err)
	}
	if probeErr != nil {
		return assign(output, result)
	}
	return assign(output, result)
}

func (t *Transport) exactConnector(ctx context.Context, name string, scope *string, permission string) (*connectorValue, error) {
	if scope == nil {
		return t.getConnectorValue(ctx, name, permission)
	}
	if *scope == "" {
		return nil, invalid(errors.New("local connector scopeId is required"))
	}
	if principal, ok := sdk.PrincipalFromContext(ctx); !ok || principal.Subject == "" {
		return nil, &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio principal is required"}
	}
	rows, err := t.readConnectorCatalog(ctx, connectorCatalogRequest{Name: name, ScopeID: *scope, Permission: permission, Limit: 2})
	if errors.Is(err, exact.ErrLocalEditDenied) {
		return nil, &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio authorization denied"}
	}
	if err != nil {
		return nil, internal(err)
	}
	if len(rows) == 0 {
		return nil, mapReadError(sql.ErrNoRows, "connector", name)
	}
	if len(rows) != 1 {
		return nil, internal(errors.New("ambiguous connector binding"))
	}
	return &connectorValue{*rows[0]}, nil
}

type connectorValue struct{ sdk.Connector }

func (t *Transport) getConnectorValue(ctx context.Context, name, permission string) (*connectorValue, error) {
	if name == "" {
		return nil, mapReadError(sql.ErrNoRows, "connector", name)
	}
	items, err := t.readConnectorCatalog(ctx, connectorCatalogRequest{Name: name, Permission: permission, Limit: 2})
	if err != nil {
		return nil, internal(err)
	}
	if len(items) == 0 {
		return nil, mapReadError(sql.ErrNoRows, "connector", name)
	}
	if len(items) != 1 {
		return nil, internal(errors.New("connector catalog returned ambiguous rows"))
	}
	if connectorkey.ValidateName(items[0].Name) != nil {
		return nil, mapReadError(sql.ErrNoRows, "connector", name)
	}
	return &connectorValue{*items[0]}, nil
}

type reportCreate struct{ ID, Namespace, Slug, Title, Description, OwnerID, DefaultConnectorName, ComponentScope, ComponentName string }

func (t *Transport) createReport(ctx context.Context, input, output any) error {
	var in reportCreate
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if selected, ok := selectedNamespace(ctx); ok {
		if in.Namespace != "" && in.Namespace != selected.Name || in.OwnerID != "" && in.OwnerID != selected.OwnerID {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Component creation is outside the selected namespace"}
		}
		in.Namespace, in.OwnerID = selected.Name, selected.OwnerID
	}
	if !validReportSlug(in.Slug) || strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.DefaultConnectorName) == "" {
		return invalid(errors.New("slug, title, and defaultConnectorName are required; slug must use lowercase letters, numbers, and dashes"))
	}
	if strings.TrimSpace(in.Namespace) == "" {
		in.Namespace = "general"
	}
	if !validBusinessNamespace(in.Namespace) {
		return invalid(errors.New("namespace must use lowercase letters, numbers, underscores, and optional dot-separated segments"))
	}
	principal, hasPrincipal := sdk.PrincipalFromContext(ctx)
	if strings.TrimSpace(in.OwnerID) == "" {
		if !hasPrincipal {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio principal is required"}
		}
		in.OwnerID = principal.Subject
	}
	if hasPrincipal && in.OwnerID != principal.Subject {
		selected, ok := selectedNamespace(ctx)
		encoded, encodeErr := (namespaceroles.Grants{Manage: selected.ManagerRoles}).Encode()
		if !ok || encodeErr != nil || selected.OwnerID != in.OwnerID || !namespacevisibility.CanManage(ctx, principal.Subject, selected.OwnerID, &encoded) {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "cannot create another principal's report"}
		}
	}
	if strings.TrimSpace(in.ID) == "" {
		var err error
		in.ID, err = generatedReportID()
		if err != nil {
			return internal(err)
		}
	}
	if hasPrincipal || strings.TrimSpace(in.ComponentScope) == "" {
		in.ComponentScope = t.dynamicComponentScope(in.OwnerID, in.ID)
	}
	if hasPrincipal || strings.TrimSpace(in.ComponentName) == "" {
		in.ComponentName = "reader"
	}
	scope := namespaceaccess.ID(in.OwnerID, in.Namespace)
	selected, bindingETag, err := t.resolveDefaultConnector(ctx, scope, in.DefaultConnectorName)
	if err != nil {
		return err
	}
	now := t.now()
	if err = t.ensureReportNamespace(ctx, in.OwnerID, in.Namespace, now); err != nil {
		return err
	}
	err = t.writeReportInsert(ctx, &reportinsert.StoredReport{
		Id: in.ID, Namespace: in.Namespace, Slug: in.Slug, Title: in.Title,
		Description: namespaceOptionalDescription(in.Description), OwnerId: in.OwnerID,
		Status: "draft", DefaultConnectorName: selected,
		ComponentScope: in.ComponentScope, ComponentName: in.ComponentName,
		Etag: 1, CreatedAt: now, UpdatedAt: now,
		Has: &reportinsert.StoredReportHas{Id: true, Namespace: true, Slug: true, Title: true,
			Description: true, OwnerId: true, Status: true, DefaultConnectorName: true,
			ComponentScope: true, ComponentName: true, Etag: true, CreatedAt: true, UpdatedAt: true},
	}, bindingETag)
	if err != nil {
		if errors.Is(err, reportinsert.ErrDefaultUnavailable) {
			return &sdk.Error{Code: sdk.ErrorConflict, Field: "defaultConnectorName", Message: "default connector changed; reload before creating", Cause: err}
		}
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Field: "id", Message: "component identity is permanently reserved", Cause: err}
		}
		return classify(err, "report", in.ID)
	}
	return t.getReport(ctx, struct {
		ID string `json:"id"`
	}{in.ID}, output)
}

func validBusinessNamespace(value string) bool {
	return namespacevalidation.ValidName(value)
}

func (t *Transport) dynamicComponentScope(ownerID, reportID string) string {
	module := strings.TrimSuffix(strings.TrimSpace(t.AuthoringModule), "/")
	if module == "" {
		module = "github.com/viant/datly-studio"
	}
	return module + "/dynamic/" + sdk.OwnerPackageSegment(ownerID) + "/" + strings.TrimSpace(reportID)
}

func validReportSlug(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 200 || value[0] == '-' || value[len(value)-1] == '-' {
		return false
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') && (character < '0' || character > '9') && character != '-' {
			return false
		}
	}
	return true
}

func generatedReportID() (string, error) {
	data := make([]byte, 10)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return "r" + hex.EncodeToString(data), nil
}
func (t *Transport) getReport(ctx context.Context, input, output any) error {
	var in struct {
		ID string `json:"id"`
	}
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	value, err := t.getReportValue(ctx, in.ID)
	if err != nil {
		return err
	}
	value.DefaultConnectorName = connectorkey.Logical(namespaceaccess.ID(value.OwnerID, value.Namespace), value.DefaultConnectorName)
	return assign(output, value)
}

type reportList struct {
	Query, Namespace, Status, OwnerID, ConnectorName string
	Limit, Offset                                    int
}

func (t *Transport) listReports(ctx context.Context, input, output any) error {
	var in reportList
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	items, err := t.readReportCatalog(ctx, reportCatalogRequest{Query: in.Query, Namespace: in.Namespace,
		Status: in.Status, OwnerID: in.OwnerID, ConnectorName: in.ConnectorName,
		Limit: limit, Offset: in.Offset})
	if err != nil {
		return internal(err)
	}
	for _, item := range items {
		item.DefaultConnectorName = connectorkey.Logical(namespaceaccess.ID(item.OwnerID, item.Namespace), item.DefaultConnectorName)
	}
	page := &sdk.ComponentPage{Items: items, Limit: limit, Offset: in.Offset}
	return assign(output, page)
}

type reportUpdate struct {
	ID    string `json:"id"`
	Input struct {
		Namespace, Slug, Title, Description, Status, DefaultConnectorName, ComponentScope, ComponentName *string
		CurrentDraftVersion                                                                              *int
		ETag                                                                                             int64
	} `json:"input"`
}

func (t *Transport) resolveDefaultConnector(ctx context.Context, scope, name string) (string, int64, error) {
	bindings, err := t.readConnectorCatalog(ctx, connectorCatalogRequest{ReaderNamespace: scope, Name: name, Permission: "run", Limit: 2})
	if err != nil {
		return "", 0, internal(err)
	}
	if len(bindings) == 0 {
		return "", 0, mapReadError(sql.ErrNoRows, "connector", name)
	}
	binding := bindings[0]
	if binding.Status != "active" {
		return "", 0, invalid(errors.New("default connector must be active"))
	}
	if binding.ScopeID != "" {
		key, err := connectorkey.Local(binding.ScopeID, binding.Name)
		if err != nil {
			return "", 0, invalid(err)
		}
		return key, binding.ETag, nil
	}
	return binding.Name, binding.ETag, nil
}

func (t *Transport) updateReport(ctx context.Context, input, output any) error {
	var in reportUpdate
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if in.Input.ETag <= 0 {
		return invalid(errors.New("etag is required"))
	}
	current, err := t.getReportValue(ctx, in.ID)
	if err != nil {
		return err
	}
	if _, hasPrincipal := sdk.PrincipalFromContext(ctx); hasPrincipal && (in.Input.ComponentScope != nil || in.Input.ComponentName != nil) {
		return &sdk.Error{Code: sdk.ErrorForbidden, Message: "component package identity is server managed"}
	}
	if in.Input.Slug != nil {
		current.Slug = *in.Input.Slug
	}
	if in.Input.Namespace != nil {
		if selected, ok := selectedNamespace(ctx); ok && *in.Input.Namespace != selected.Name {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Component cannot move outside the selected namespace"}
		}

		if !validBusinessNamespace(*in.Input.Namespace) {
			return invalid(errors.New("namespace must use lowercase letters, numbers, underscores, and optional dot-separated segments"))
		}
		if *in.Input.Namespace != current.Namespace {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Component namespace ownership cannot change through configuration", Field: "namespace"}
		}
		current.Namespace = *in.Input.Namespace
	}
	if in.Input.Title != nil {
		current.Title = *in.Input.Title
	}
	if in.Input.Description != nil {
		current.Description = *in.Input.Description
	}
	if in.Input.Status != nil {
		current.Status = *in.Input.Status
	}
	if in.Input.DefaultConnectorName != nil {
		requested := strings.TrimSpace(*in.Input.DefaultConnectorName)
		if requested == "" {
			return invalid(errors.New("default connector name is required"))
		}
		scope := namespaceaccess.ID(current.OwnerID, current.Namespace)
		if requested != connectorkey.Logical(scope, current.DefaultConnectorName) {
			selected, _, err := t.resolveDefaultConnector(ctx, scope, requested)
			if err != nil {
				return err
			}
			versions, versionErr := t.readVersionCatalog(ctx, versionCatalogRequest{ReportID: in.ID, Limit: 1})
			if versionErr != nil {
				return internal(versionErr)
			}
			if len(versions) > 0 {
				return &sdk.Error{Code: sdk.ErrorConflict, Message: "default connector is part of the versioned reader contract; change it through Reader Builder and create a validated version"}
			}
			current.DefaultConnectorName = selected
		}
	}
	if in.Input.ComponentScope != nil {
		current.ComponentScope = *in.Input.ComponentScope
	}
	if in.Input.ComponentName != nil {
		current.ComponentName = *in.Input.ComponentName
	}
	draft := current.CurrentDraftVersion
	if in.Input.CurrentDraftVersion != nil {
		draft = in.Input.CurrentDraftVersion
	}
	if err = t.requireActiveNamespace(ctx, current.OwnerID, current.Namespace); err != nil {
		return err
	}
	now := t.now()
	etag := in.Input.ETag
	err = t.writeReportConfig(ctx, nil, &reportconfig.StoredReport{
		Id: in.ID, Namespace: current.Namespace, Slug: current.Slug, Title: current.Title,
		Description: namespaceOptionalDescription(current.Description), OwnerId: current.OwnerID,
		Status: current.Status, DefaultConnectorName: current.DefaultConnectorName,
		ComponentScope: current.ComponentScope, ComponentName: current.ComponentName,
		CurrentDraftVersion: draft, Etag: &etag, UpdatedAt: &now,
		Has: &reportconfig.StoredReportHas{Id: true, Namespace: true, Slug: true, Title: true,
			Description: true, OwnerId: true, Status: true, DefaultConnectorName: true,
			ComponentScope: true, ComponentName: true, CurrentDraftVersion: true, Etag: true, UpdatedAt: true},
	})
	if err != nil {
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "report etag does not match"}
		}
		return internal(err)
	}
	return t.getReport(ctx, struct {
		ID string `json:"id"`
	}{in.ID}, output)
}

func (t *Transport) ensureReportNamespace(ctx context.Context, ownerID, name string, now time.Time) error {
	err := t.requireActiveNamespace(ctx, ownerID, name)
	if err == nil {
		return nil
	}
	var sdkErr *sdk.Error
	if name != "general" || !errors.As(err, &sdkErr) || sdkErr.Code != sdk.ErrorNotFound {
		return err
	}
	insertErr := t.insertDefaultNamespace(ctx, ownerID, now)
	if insertErr != nil {
		if retryErr := t.requireActiveNamespace(ctx, ownerID, name); retryErr == nil {
			return nil
		}
		return classify(insertErr, "namespace", name)
	}
	return nil
}

func (t *Transport) requireActiveNamespace(ctx context.Context, ownerID, name string) error {
	status, err := t.ownedNamespaceStatus(ctx, ownerID, name)
	if errors.Is(err, sql.ErrNoRows) {
		return &sdk.Error{Code: sdk.ErrorNotFound, Message: "namespace not found"}
	}
	if err != nil {
		return internal(err)
	}
	if status != "active" {
		return invalid(errors.New("namespace must be active"))
	}
	return nil
}
func (t *Transport) getReportValue(ctx context.Context, id string) (*sdk.Component, error) {
	if id == "" {
		return nil, mapReadError(sql.ErrNoRows, "report", id)
	}
	items, err := t.readReportCatalog(ctx, reportCatalogRequest{ID: id, Limit: 2})
	if err != nil {
		return nil, internal(err)
	}
	if len(items) == 0 {
		return nil, mapReadError(sql.ErrNoRows, "report", id)
	}
	if len(items) != 1 {
		return nil, internal(errors.New("report catalog returned ambiguous rows"))
	}
	return items[0], nil
}

type versionCreateRequest struct {
	ReportID string                 `json:"reportId"`
	Input    sdk.CreateVersionInput `json:"input"`
}

type versionIdentityRequest struct {
	ReportID  string `json:"reportId"`
	VersionNo int    `json:"versionNo"`
}

type versionValidationRequest struct {
	versionIdentityRequest
	ExpectedSourceRevision int64 `json:"expectedSourceRevision"`
}

func (t *Transport) createVersion(ctx context.Context, input, output any) error {
	var in versionCreateRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.ReportID) == "" {
		return invalid(errors.New("reportId is required"))
	}
	principal, hasPrincipal := sdk.PrincipalFromContext(ctx)
	if strings.TrimSpace(in.Input.CreatedBy) == "" {
		if !hasPrincipal {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio principal is required"}
		}
		in.Input.CreatedBy = principal.Subject
	}
	if hasPrincipal && in.Input.CreatedBy != principal.Subject {
		return &sdk.Error{Code: sdk.ErrorForbidden, Message: "cannot create a version for another principal"}
	}
	mode := strings.ToLower(strings.TrimSpace(in.Input.AuthoringMode))
	if mode == "" {
		mode = "structured"
	}
	if mode != "sql" && mode != "dql" && mode != "structured" {
		return invalid(errors.New("authoringMode must be sql, dql, or structured"))
	}
	namespaceID, err := t.resourceWorkspaceID(ctx, nil, in.ReportID)
	if err != nil {
		return err
	}
	tx, err := t.DB.BeginTx(ctx, nil)
	if err != nil {
		return internal(err)
	}
	defer tx.Rollback()
	next, err := t.nextVersionNo(ctx, tx, in.ReportID, namespaceID)
	if err != nil {
		return internal(err)
	}
	spec := in.Input.ComponentSpec
	if len(spec) == 0 {
		spec = json.RawMessage(`{}`)
	}
	generated := in.Input.AuthoredDQL
	if generated == "" {
		generated = in.Input.AuthoredSQL
	}
	specHash := hashVersion(in.ReportID, next, mode, in.Input.AuthoredSQL, in.Input.AuthoredDQL, spec)
	now := t.now()
	err = t.writeVersionInsert(ctx, tx, &versioninsert.StoredVersion{
		ResourceCheckEnabled: in.Input.ResourceCheckEnabled, ReportId: in.ReportID, VersionNo: next, State: "draft", AuthoringMode: mode,
		AuthoredSql:       namespaceOptionalDescription(in.Input.AuthoredSQL),
		AuthoredDql:       namespaceOptionalDescription(in.Input.AuthoredDQL),
		ComponentSpecJson: spec, SpecFormatVersion: "studio.v1", SpecHash: specHash,
		GeneratedDql: namespaceOptionalDescription(generated), TypeManifestJson: json.RawMessage(`{}`),
		CompileStatus: "pending", DatlyVersion: "v1", CompilerVersion: "studio.v1",
		SourceRevision: 1, Notes: namespaceOptionalDescription(in.Input.Notes),
		CreatedBy: in.Input.CreatedBy, CreatedAt: now,
		Has: &versioninsert.StoredVersionHas{ResourceCheckEnabled: true, ReportId: true, VersionNo: true, State: true,
			AuthoringMode: true, AuthoredSql: true, AuthoredDql: true, ComponentSpecJson: true,
			SpecFormatVersion: true, SpecHash: true, GeneratedDql: true, TypeManifestJson: true,
			CompileStatus: true, DatlyVersion: true, CompilerVersion: true, SourceRevision: true,
			Notes: true, CreatedBy: true, CreatedAt: true},
	})
	if err != nil {
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "Component version changed concurrently", Cause: err}
		}
		return classify(err, "report version", fmt.Sprintf("%s/%d", in.ReportID, next))
	}
	if err = commitWithServerGuard(ctx, tx); err != nil {
		return internal(err)
	}
	return t.getVersion(ctx, versionIdentityRequest{ReportID: in.ReportID, VersionNo: next}, output)
}

func (t *Transport) getVersion(ctx context.Context, input, output any) error {
	var in versionIdentityRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	capabilities, err := t.reportCapabilities(ctx, in.ReportID)
	if err != nil {
		return err
	}
	value, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo)
	if err != nil {
		return err
	}
	return assign(output, redactVersionDQL(value, capabilities.CanUseDQL))
}

type versionListRequest struct {
	ReportID string                `json:"reportId"`
	Input    sdk.ListVersionsInput `json:"input"`
}

func (t *Transport) listVersions(ctx context.Context, input, output any) error {
	var in versionListRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.ReportID) == "" {
		return invalid(errors.New("reportId is required"))
	}
	limit := in.Input.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	capabilities, err := t.reportCapabilities(ctx, in.ReportID)
	if err != nil {
		return err
	}
	items, err := t.readVersionCatalog(ctx, versionCatalogRequest{ReportID: in.ReportID,
		State: in.Input.State, AuthoringMode: in.Input.AuthoringMode,
		CompileStatus: in.Input.CompileStatus, CreatedBy: in.Input.CreatedBy,
		Limit: limit, Offset: maxZero(in.Input.Offset)})
	if err != nil {
		return internal(err)
	}
	for index, item := range items {
		items[index] = redactVersionDQL(item, capabilities.CanUseDQL)
	}
	page := &sdk.VersionPage{Items: items, Limit: limit, Offset: maxZero(in.Input.Offset)}
	return assign(output, page)
}

func (t *Transport) getVersionValue(ctx context.Context, reportID string, versionNo int) (*sdk.ReportVersion, error) {
	if reportID == "" || versionNo <= 0 {
		return nil, mapReadError(sql.ErrNoRows, "report version", fmt.Sprintf("%s/%d", reportID, versionNo))
	}
	items, err := t.readVersionCatalog(ctx, versionCatalogRequest{ReportID: reportID, VersionNo: versionNo, Limit: 2})
	if err != nil {
		return nil, internal(err)
	}
	if len(items) == 0 {
		return nil, mapReadError(sql.ErrNoRows, "report version", fmt.Sprintf("%s/%d", reportID, versionNo))
	}
	if len(items) != 1 {
		return nil, internal(errors.New("version catalog returned ambiguous rows"))
	}
	return items[0], nil
}

type versionEditRequest struct {
	ReportID  string          `json:"reportId"`
	VersionNo int             `json:"versionNo"`
	Command   sdk.EditCommand `json:"command"`
}

func (t *Transport) applyVersionEdit(ctx context.Context, input, output any) error {
	var in versionEditRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if in.Command.ExpectedSourceRevision <= 0 {
		return invalid(errors.New("expectedSourceRevision must be positive for version edits"))
	}
	current, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo)
	if err != nil {
		return err
	}
	if current.State != "draft" {
		return &sdk.Error{Code: sdk.ErrorConflict, Message: "published version cannot be mutated"}
	}
	if in.Command.ExpectedSourceRevision != current.SourceRevision {
		return &sdk.Error{Code: sdk.ErrorConflict, Message: "version source revision does not match"}
	}
	if len(in.Command.Payload) == 0 {
		return invalid(errors.New("edit payload is required"))
	}
	capabilities, err := t.reportCapabilities(ctx, in.ReportID)
	if err != nil {
		return err
	}
	if strings.ToLower(strings.TrimSpace(in.Command.Kind)) == "set_resource_check" {
		enabled, err := settings.ResourceCheckEnabled(in.Command.Payload)
		if err != nil {
			return invalid(err)
		}
		expected := current.SourceRevision
		row := &resourcecheckstore.StoredVersion{ReportId: in.ReportID, VersionNo: in.VersionNo, ResourceCheckEnabled: enabled, SourceRevision: &expected, Has: &resourcecheckstore.StoredVersionHas{ReportId: true, VersionNo: true, ResourceCheckEnabled: true, SourceRevision: true}}
		if err = t.writeVersionResourceCheck(ctx, nil, row); err != nil {
			return err
		}
		updated, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo)
		if err != nil {
			return err
		}
		return assign(output, &sdk.EditResult{Version: redactVersionDQL(updated, capabilities.CanUseDQL), Diagnostics: []sdk.Diagnostic{}})
	}
	spec := current.ComponentSpec
	if len(spec) == 0 {
		spec = json.RawMessage(`{}`)
	}
	var authoredSQL, authoredDQL string = current.AuthoredSQL, current.AuthoredDQL
	var generatedDQL = current.GeneratedDQL
	switch strings.ToLower(strings.TrimSpace(in.Command.Kind)) {
	case "replace_spec", "set_spec":
		var candidate any
		if err := json.Unmarshal(in.Command.Payload, &candidate); err != nil {
			return invalid(fmt.Errorf("component spec: %w", err))
		}
		spec = in.Command.Payload
	case "set_dql":
		var payload struct {
			AuthoredDQL  string `json:"authoredDql"`
			GeneratedDQL string `json:"generatedDql"`
		}
		if err := json.Unmarshal(in.Command.Payload, &payload); err != nil {
			return invalid(err)
		}
		if strings.TrimSpace(payload.AuthoredDQL) == "" {
			return invalid(errors.New("authoredDql is required"))
		}
		authoredDQL, generatedDQL = payload.AuthoredDQL, payload.GeneratedDQL
		if generatedDQL == "" {
			generatedDQL = authoredDQL
		}
	case "set_sql":
		var payload struct {
			AuthoredSQL string `json:"authoredSql"`
		}
		if err := json.Unmarshal(in.Command.Payload, &payload); err != nil {
			return invalid(err)
		}
		if strings.TrimSpace(payload.AuthoredSQL) == "" {
			return invalid(errors.New("authoredSql is required"))
		}
		authoredSQL, generatedDQL = payload.AuthoredSQL, payload.AuthoredSQL
	default:
		return invalid(fmt.Errorf("unsupported version edit kind %q", in.Command.Kind))
	}
	hash := hashVersion(in.ReportID, in.VersionNo, current.AuthoringMode, authoredSQL, authoredDQL, spec)
	expected := current.SourceRevision
	err = t.writeVersionEdit(ctx, nil, &versionedit.StoredVersion{
		ReportId: in.ReportID, VersionNo: in.VersionNo,
		AuthoredSql:       namespaceOptionalDescription(authoredSQL),
		AuthoredDql:       namespaceOptionalDescription(authoredDQL),
		ComponentSpecJson: spec, SpecHash: hash,
		GeneratedDql:  namespaceOptionalDescription(generatedDQL),
		CompileStatus: "pending", CompileDiagnosticsJson: json.RawMessage(`[]`),
		SourceRevision: &expected,
		Has: &versionedit.StoredVersionHas{ReportId: true, VersionNo: true,
			AuthoredSql: true, AuthoredDql: true, ComponentSpecJson: true,
			SpecHash: true, GeneratedDql: true, CompileStatus: true,
			CompileDiagnosticsJson: true, SourceRevision: true},
	})
	if err != nil {
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "version source revision does not match"}
		}
		return internal(err)
	}
	updated, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo)
	if err != nil {
		return err
	}
	return assign(output, &sdk.EditResult{Version: redactVersionDQL(updated, capabilities.CanUseDQL)})
}

func (t *Transport) validateVersion(ctx context.Context, input, output any) error {
	var in versionValidationRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if in.ExpectedSourceRevision <= 0 {
		return invalid(errors.New("expectedSourceRevision must be positive for validation"))
	}
	value, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo)
	if err != nil {
		return err
	}
	if value.SourceRevision != in.ExpectedSourceRevision {
		return &sdk.Error{Code: sdk.ErrorConflict, Message: "version source revision does not match", ExpectedSourceRevision: in.ExpectedSourceRevision, CurrentSourceRevision: value.SourceRevision}
	}
	capabilities, err := t.reportCapabilities(ctx, in.ReportID)
	if err != nil {
		return err
	}
	valid := strings.TrimSpace(value.AuthoredDQL) != "" || strings.TrimSpace(value.AuthoredSQL) != ""
	var diagnostics []sdk.Diagnostic
	if !valid {
		diagnostics = append(diagnostics, sdk.Diagnostic{Severity: "error", Code: "empty_source", Message: "authored SQL or DQL is required"})
	} else if validateErr := t.validateNamespaceAuthorizationPredicate(ctx, in.ReportID, value); validateErr != nil {
		valid = false
		diagnostics = append(diagnostics, runtimevalidation.Diagnostics(validateErr)...)
	} else if t.Validator != nil {
		if validateErr := t.Validator.Validate(ctx, in.ReportID, in.VersionNo); validateErr != nil {
			valid = false
			diagnostics = append(diagnostics, runtimevalidation.Diagnostics(validateErr)...)
		}
	}
	status := "valid"
	if !valid {
		status = "invalid"
	}
	diagnosticJSON, err := json.Marshal(diagnostics)
	if err != nil {
		return internal(err)
	}
	now := t.now()
	expected := in.ExpectedSourceRevision
	err = t.writeVersionValidation(ctx, &versionvalidation.StoredVersion{
		ReportId: in.ReportID, VersionNo: in.VersionNo, CompileStatus: status,
		CompileDiagnosticsJson: diagnosticJSON, ValidatedAt: &now,
		SourceRevision: &expected,
		Has: &versionvalidation.StoredVersionHas{ReportId: true, VersionNo: true,
			CompileStatus: true, CompileDiagnosticsJson: true, ValidatedAt: true,
			SourceRevision: true},
	})
	if err != nil {
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "version source revision changed during validation"}
		}
		return internal(err)
	}
	value.CompileStatus = status
	value.CompileDiagnostics = append(json.RawMessage(nil), diagnosticJSON...)
	value.ValidatedAt = &now
	result := &sdk.ValidationResult{Valid: valid,
		Version:     redactVersionDQL(value, capabilities.CanUseDQL),
		Diagnostics: readerinspection.RedactDiagnostics(diagnostics, capabilities.CanUseDQL)}
	return assign(output, result)
}

func (t *Transport) exportDQL(ctx context.Context, input, output any) error {
	var in versionIdentityRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	value, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo)
	if err != nil {
		return err
	}
	dql := value.GeneratedDQL
	if dql == "" {
		dql = value.AuthoredDQL
	}
	if dql == "" {
		dql = value.AuthoredSQL
	}
	return assign(output, &sdk.DQLExport{DQL: dql, Complete: dql != ""})
}

func (t *Transport) versionDescriptor(ctx context.Context, input, output any) error {
	var in versionIdentityRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	value, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo)
	if err != nil {
		return err
	}
	return assign(output, &sdk.ComponentDescriptor{Component: value.ComponentSpec, Types: value.TypeManifest, Resources: value.ResourceManifest})
}

func (t *Transport) inspectVersion(ctx context.Context, input, output any) error {
	var in struct {
		versionIdentityRequest
		DiscoverColumns        *bool `json:"discoverColumns,omitempty"`
		IncludePreviewInput    *bool `json:"includePreviewInput,omitempty"`
		IncludeEffectiveWarmup *bool `json:"includeEffectiveWarmup,omitempty"`
	}
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	version, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo)
	if err != nil {
		return err
	}
	response, err := t.runReaderBuilder(ctx, in.ReportID, version, readerbuilder.Operation{Type: readerbuilder.OperationInspect})
	if err != nil {
		return err
	}
	capabilities, err := t.reportCapabilities(ctx, in.ReportID)
	if err != nil {
		return err
	}
	if (in.DiscoverColumns == nil || *in.DiscoverColumns) && capabilities.CanUseDQL && t.ContractInspector != nil && response.Structure != nil && response.Structure.Component != nil {
		resolved, inspectErr := t.ContractInspector.InspectContract(ctx, in.ReportID, in.VersionNo)
		if inspectErr == nil && resolved != nil {
			readerinspection.HydrateColumns(response.Structure.Component.RootView, resolved.RootView)
		} else {
			response.Structure.Status = "partial"
			response.Diagnostics = append(response.Diagnostics, &transcribe.Diagnostic{Severity: transcribe.SeverityWarning, Code: "column_inspection_unavailable", Message: "Column metadata is unavailable; check the draft source and connector configuration."})
		}
	}
	projected := readerinspection.Project(version, response, capabilities, t.Predicates)
	wantInput := (in.IncludePreviewInput == nil || *in.IncludePreviewInput) && capabilities.CanRun
	wantWarmup := (in.IncludeEffectiveWarmup == nil || *in.IncludeEffectiveWarmup) && t.authorize(ctx, sdk.OperationVersionWarmup, in) == nil
	inputAuthorized := wantInput && t.authorize(ctx, sdk.OperationPreviewExecute, in) == nil
	var inputMetadata *sdk.PreviewInputContract
	var warmupMetadata *sdk.EffectiveWarmupInspection
	if inputAuthorized || wantWarmup {
		// Share only an identical configured executor. Separate custom preview
		// and warmup implementations retain their original ownership.
		if inspector, ok := t.Preview.(ExecutionMetadataInspector); ok && reflect.TypeOf(t.Preview).Comparable() && any(t.Preview) == any(t.Warmup) {
			metadataCtx, cancel := context.WithTimeout(ctx, previewExecutionTimeout)
			var inputErr, warmupErr error
			inputMetadata, warmupMetadata, inputErr, warmupErr = inspector.InspectExecutionMetadata(metadataCtx, in.ReportID, in.VersionNo, inputAuthorized, wantWarmup)
			cancel()
			if inputErr != nil {
				inputMetadata = nil
			}
			if warmupErr != nil {
				warmupMetadata = nil
			}
		} else {
			// Preserve hosts supplying the existing projection-specific executors.
			if inspector, ok := t.Preview.(PreviewInputInspector); inputAuthorized && ok {
				metadataCtx, cancel := context.WithTimeout(ctx, previewExecutionTimeout)
				inputMetadata, err = inspector.InspectPreviewInput(metadataCtx, in.ReportID, in.VersionNo)
				cancel()
				if err != nil {
					inputMetadata = nil
				}
			}
			if inspector, ok := t.Warmup.(EffectiveWarmupInspector); wantWarmup && ok {
				metadataCtx, cancel := context.WithTimeout(ctx, previewExecutionTimeout)
				warmupMetadata, err = inspector.InspectEffectiveWarmup(metadataCtx, in.ReportID, in.VersionNo)
				cancel()
				if err != nil {
					warmupMetadata = nil
				}
			}
		}
	}
	if wantInput {
		readerinspection.SetPreviewInput(projected, inputMetadata)
	}
	if wantWarmup {
		readerinspection.SetEffectiveWarmup(projected, warmupMetadata)
	}
	return assign(output, projected)
}

type readerBuilderRequest struct {
	ReportID  string                   `json:"reportId"`
	VersionNo int                      `json:"versionNo"`
	Command   sdk.ReaderBuilderCommand `json:"command"`
}

func (t *Transport) applyReaderBuilder(ctx context.Context, input, output any) error {
	var in readerBuilderRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if in.Command.ExpectedSourceRevision <= 0 {
		return invalid(errors.New("expectedSourceRevision must be positive for reader builder commands"))
	}
	if len(in.Command.Operation) == 0 {
		return invalid(errors.New("reader builder operation is required"))
	}
	version, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo)
	if err != nil {
		return err
	}
	if in.Command.ExpectedSourceRevision != version.SourceRevision {
		return &sdk.Error{Code: sdk.ErrorConflict, Field: "sourceRevision", Message: "version source revision does not match"}
	}
	operation, markAuthorization, err := decodeReaderOperation(in.Command.Operation)
	if err != nil {
		return invalid(fmt.Errorf("reader builder operation: %w", err))
	}
	if operation.Type != readerbuilder.OperationInspect && version.State != "draft" {
		return &sdk.Error{Code: sdk.ErrorConflict, Field: "state", Message: "published version cannot be mutated"}
	}
	response, err := t.runReaderBuilder(ctx, in.ReportID, version, operation, readerBuilderEditor{raw: in.Command.Operation, markAuthorization: markAuthorization})
	if err != nil {
		return err
	}
	capabilities, err := t.reportCapabilities(ctx, in.ReportID)
	if err != nil {
		return err
	}
	inspection := readerinspection.Project(version, response, capabilities, t.Predicates)
	if !response.Applied || operation.Type == readerbuilder.OperationInspect {
		return assign(output, &sdk.ReaderBuilderResult{Applied: response.Applied, Inspection: inspection})
	}
	if err = t.validateMCPToolNames(ctx, in.ReportID, response.Structure); err != nil {
		return err
	}
	connector := ""
	if response.Structure != nil && response.Structure.Component != nil && response.Structure.Component.Settings != nil {
		connector = strings.TrimSpace(response.Structure.Component.Settings.DefaultConnector)
	}
	// Resolve candidate metadata before an enclosing native writer owns locks.
	if capabilities.CanUseDQL && response.Structure != nil && response.Structure.Component != nil {
		if inspector, ok := t.ContractInspector.(CandidateContractInspector); ok {
			resolved, inspectErr := inspector.InspectCandidateContract(ctx, in.ReportID, in.VersionNo, response.DQL)
			if inspectErr == nil && resolved != nil {
				readerinspection.HydrateColumns(response.Structure.Component.RootView, resolved.RootView)
			}
		}
	}
	editedVersion, err := t.persistReaderBuilderDQL(ctx, in.ReportID, version, response.DQL, connector,
		operation.Type == readerbuilder.OperationSetPackage)
	if err != nil {
		return err
	}
	_, candidateInspected := t.ContractInspector.(CandidateContractInspector)
	if !candidateInspected && t.ComponentInvoker == nil && capabilities.CanUseDQL && t.ContractInspector != nil && response.Structure != nil && response.Structure.Component != nil {
		resolved, inspectErr := t.ContractInspector.InspectContract(ctx, in.ReportID, in.VersionNo)
		if inspectErr == nil && resolved != nil {
			readerinspection.HydrateColumns(response.Structure.Component.RootView, resolved.RootView)
		}
	}
	inspection = readerinspection.Project(editedVersion, response, capabilities, t.Predicates)
	return assign(output, &sdk.ReaderBuilderResult{Applied: true, Inspection: inspection})
}

// ApplyReaderBuilder is the trusted native endpoint entrypoint after its
// verified principal and edit guard have authorized the exact report.
func (t *Transport) ApplyReaderBuilder(ctx context.Context, input, output any) error {
	return t.applyReaderBuilder(ctx, input, output)
}

func (t *Transport) persistReaderBuilderDQL(ctx context.Context, reportID string, current *sdk.ReportVersion, dql, connector string, setPackage bool) (*sdk.ReportVersion, error) {
	if current == nil || strings.TrimSpace(dql) == "" {
		return nil, invalid(errors.New("reader builder DQL is required"))
	}
	if current.State != "draft" {
		return nil, &sdk.Error{Code: sdk.ErrorConflict, Field: "state", Message: "published version cannot be mutated"}
	}
	spec := current.ComponentSpec
	if len(spec) == 0 {
		spec = json.RawMessage(`{}`)
	}
	hash := hashVersion(reportID, current.VersionNo, current.AuthoringMode, current.AuthoredSQL, dql, spec)
	var report *sdk.Component
	var err error
	if connector != "" || setPackage {
		report, err = t.getReportValue(ctx, reportID)
		if err != nil {
			return nil, err
		}
	}
	var tx *sql.Tx
	if t.ComponentInvoker == nil {
		tx, err = t.DB.BeginTx(ctx, nil)
		if err != nil {
			return nil, internal(err)
		}
		defer tx.Rollback()
	}
	expected := current.SourceRevision
	err = t.builderWriteVersionEdit(ctx, tx, &versionedit.StoredVersion{
		ReportId: reportID, VersionNo: current.VersionNo,
		AuthoredSql: namespaceOptionalDescription(current.AuthoredSQL),
		AuthoredDql: namespaceOptionalDescription(dql), ComponentSpecJson: spec,
		SpecHash: hash, GeneratedDql: namespaceOptionalDescription(dql),
		CompileStatus: "pending", CompileDiagnosticsJson: json.RawMessage(`[]`),
		SourceRevision: &expected,
		Has: &versionedit.StoredVersionHas{ReportId: true, VersionNo: true,
			AuthoredSql: true, AuthoredDql: true, ComponentSpecJson: true,
			SpecHash: true, GeneratedDql: true, CompileStatus: true,
			CompileDiagnosticsJson: true, SourceRevision: true},
	})
	if err != nil {
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			failure := &sdk.Error{Code: sdk.ErrorConflict, Message: "reader version changed during save", Cause: err}
			switch conflict.Field {
			case "source_revision", "SourceRevision":
				failure.Field, failure.Message = "sourceRevision", "version source revision does not match"
			case "state":
				failure.Field, failure.Message = "state", "published version cannot be mutated"
			}
			return nil, failure
		}
		return nil, internal(err)
	}
	if report != nil && (setPackage || connector != "" && connector != report.DefaultConnectorName) {
		etag := report.ETag
		now := t.now()
		defaultConnector := report.DefaultConnectorName
		if connector != "" {
			defaultConnector = connector
		}
		componentScope, componentName := report.ComponentScope, report.ComponentName
		if setPackage {
			componentScope = t.dynamicComponentScope(report.OwnerID, report.ID)
			componentName = "reader"
		}
		err = t.builderWriteReportConfig(ctx, tx, &reportconfig.StoredReport{
			Id: report.ID, Namespace: report.Namespace, Slug: report.Slug, Title: report.Title,
			Description: namespaceOptionalDescription(report.Description), OwnerId: report.OwnerID,
			Status: report.Status, DefaultConnectorName: defaultConnector,
			ComponentScope: componentScope, ComponentName: componentName,
			CurrentDraftVersion: report.CurrentDraftVersion, Etag: &etag, UpdatedAt: &now,
			Has: &reportconfig.StoredReportHas{Id: true, Namespace: true, Slug: true,
				Title: true, Description: true, OwnerId: true, Status: true,
				DefaultConnectorName: true, ComponentScope: true, ComponentName: true,
				CurrentDraftVersion: true, Etag: true, UpdatedAt: true},
		})
		if err != nil {
			var conflict *xhandler.Conflict
			if errors.As(err, &conflict) {
				failure := &sdk.Error{Code: sdk.ErrorConflict, Message: "component configuration changed during save", Cause: err}
				switch conflict.Field {
				case "etag", "Etag":
					failure.Field, failure.Message = "etag", "report etag does not match"
				case "id":
					failure.Field, failure.Message = "id", "report is absent or deleted"
				case "owner_id":
					failure.Field, failure.Message = "ownerId", "report owner cannot change"
				case "namespace":
					failure.Field, failure.Message = "namespace", "component namespace ownership cannot change through configuration"
				}
				return nil, failure
			}
			return nil, internal(err)
		}
	}
	if tx != nil {
		if err = commitWithServerGuard(ctx, tx); err != nil {
			return nil, internal(err)
		}
	}
	return t.getVersionValue(ctx, reportID, current.VersionNo)
}

func (t *Transport) validateMCPToolNames(ctx context.Context, reportID string, structure *readerbuilder.Structure) error {
	report, err := t.getReportValue(ctx, reportID)
	if err != nil {
		return err
	}
	names := mcpToolNames(structure)
	prefix := report.OwnerPackage + "."
	for _, name := range names {
		if !canonicalMCPToolName(name) {
			return &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: fmt.Sprintf("MCP tool %q must start with a letter, use only letters, numbers, dots, dashes, or underscores, and leave room for generated Cube names", name)}
		}
		if !strings.HasPrefix(name, prefix) {
			return &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: fmt.Sprintf("MCP tool %q must use the owner prefix %q", name, prefix)}
		}
	}
	if len(names) == 0 {
		return nil
	}
	sources, err := t.readMCPNameSources(ctx, reportID)
	if err != nil {
		return internal(err)
	}
	requested := map[string]bool{}
	for _, name := range names {
		key := strings.ToLower(name)
		if requested[key] {
			return &sdk.Error{Code: sdk.ErrorConflict, Field: "mcp.name", Message: fmt.Sprintf("MCP tool name %q is duplicated in this component", name)}
		}
		requested[key] = true
	}
	for _, row := range sources {
		source := versionOptionalString(row.GeneratedDql)
		if strings.TrimSpace(source) == "" {
			source = versionOptionalString(row.AuthoredDql)
		}
		prepared := dql.PrepareSource(source)
		if prepared == nil || prepared.Directives == nil || prepared.Directives.MCP == nil {
			continue
		}
		name := strings.TrimSpace(prepared.Directives.MCP.Name)
		var settings *spec.ReportSettings
		if prepared.Directives.Settings != nil {
			settings = prepared.Directives.Settings.Report
		}
		for _, candidate := range mcpToolFamily(name, settings) {
			if requested[strings.ToLower(candidate)] {
				return &sdk.Error{Code: sdk.ErrorConflict, Field: "mcp.name", Message: fmt.Sprintf("MCP tool name %q is already used by another reader", candidate)}
			}
		}
	}
	return nil
}

func mcpToolNames(structure *readerbuilder.Structure) []string {
	if structure == nil || structure.Component == nil {
		return nil
	}
	var result []string
	for _, route := range structure.Component.Routes {
		if route == nil {
			continue
		}
		for _, exposure := range route.MCP {
			if exposure != nil && (exposure.Kind == "" || exposure.Kind == "tool") && strings.TrimSpace(exposure.Name) != "" {
				var settings *spec.ReportSettings
				if structure.Component.Settings != nil {
					settings = structure.Component.Settings.Report
				}
				result = append(result, mcpToolFamily(strings.TrimSpace(exposure.Name), settings)...)
			}
		}
	}
	return result
}

func mcpToolFamily(base string, settings *spec.ReportSettings) []string {
	result := []string{base}
	if settings == nil || !settings.Enabled {
		return result
	}
	if settings.MCPTool == nil || *settings.MCPTool {
		result = append(result, base+"Cube")
	}
	if settings.Compose != nil && settings.Compose.Enabled && (settings.Compose.MCPTool == nil || *settings.Compose.MCPTool) {
		result = append(result, base+"CubeCompose")
	}
	return result
}

func canonicalMCPToolName(name string) bool {
	if len(name) == 0 || len(name)+len("CubeCompose") > 128 || name[0] < 'A' || name[0] > 'Z' && (name[0] < 'a' || name[0] > 'z') {
		return false
	}
	for _, char := range name {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '.' || char == '-' || char == '_' {
			continue
		}
		return false
	}
	return true
}

type versionViewTestRequest struct {
	ReportID  string            `json:"reportId"`
	VersionNo int               `json:"versionNo"`
	View      string            `json:"view"`
	Input     sdk.ViewTestInput `json:"input"`
}

type versionRelationTestRequest struct {
	ReportID  string            `json:"reportId"`
	VersionNo int               `json:"versionNo"`
	Relation  string            `json:"relation"`
	Input     sdk.ViewTestInput `json:"input"`
}

type versionComposeTestRequest struct {
	ReportID  string                   `json:"reportId"`
	VersionNo int                      `json:"versionNo"`
	Input     sdk.CubeComposeTestInput `json:"input"`
}

func (t *Transport) testVersionCompose(ctx context.Context, input, output any) error {
	if t.ComposeTester == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "dynamic cube composition tester is not configured"}
	}
	var in versionComposeTestRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.ReportID) == "" || in.VersionNo <= 0 || len(in.Input.Cubes) == 0 || strings.TrimSpace(in.Input.SQL) == "" {
		return invalid(errors.New("reportId, versionNo, cubes, and SQL are required"))
	}
	result, err := t.ComposeTester.TestCompose(ctx, in.ReportID, in.VersionNo, in.Input)
	if err != nil {
		return err
	}
	return assign(output, result)
}

func (t *Transport) testVersionView(ctx context.Context, input, output any) error {
	if t.ViewTester == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "dynamic view tester is not configured"}
	}
	var in versionViewTestRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.ReportID) == "" || in.VersionNo <= 0 || strings.TrimSpace(in.View) == "" {
		return invalid(errors.New("reportId, versionNo, and view are required"))
	}
	executionCtx, cancel := context.WithTimeout(ctx, previewExecutionTimeout)
	defer cancel()
	result, err := t.ViewTester.TestView(executionCtx, in.ReportID, in.VersionNo, in.View, in.Input)
	if err != nil {
		var sdkErr *sdk.Error
		if errors.As(err, &sdkErr) {
			return err
		}
		return internal(err)
	}
	return assign(output, result)
}

func (t *Transport) testVersionRelation(ctx context.Context, input, output any) error {
	if t.RelationTester == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "dynamic relation tester is not configured"}
	}
	var in versionRelationTestRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.ReportID) == "" || in.VersionNo <= 0 || strings.TrimSpace(in.Relation) == "" {
		return invalid(errors.New("reportId, versionNo, and relation are required"))
	}
	executionCtx, cancel := context.WithTimeout(ctx, previewExecutionTimeout)
	defer cancel()
	result, err := t.RelationTester.TestRelation(executionCtx, in.ReportID, in.VersionNo, in.Relation, in.Input)
	if err != nil {
		var sdkErr *sdk.Error
		if errors.As(err, &sdkErr) {
			return err
		}
		return internal(err)
	}
	return assign(output, result)
}

func (t *Transport) warmupVersion(ctx context.Context, input, output any) error {
	if t.Warmup == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "dynamic warmup executor is not configured"}
	}
	var in versionIdentityRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.ReportID) == "" || in.VersionNo <= 0 {
		return invalid(errors.New("reportId and versionNo are required"))
	}
	return t.startWarmupRun(ctx, in, output, nil)
}

func (t *Transport) invalidateVersionCache(ctx context.Context, input, output any) error {
	if t.CacheInvalidator == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "published cache administration is not configured"}
	}
	var in struct {
		versionIdentityRequest
		RoutePath string `json:"routePath"`
		View      string `json:"view"`
	}
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.ReportID) == "" || in.VersionNo < 1 || strings.TrimSpace(in.RoutePath) == "" || strings.TrimSpace(in.View) == "" {
		return invalid(errors.New("reportId, versionNo, routePath, and view are required"))
	}
	if _, err := t.getVersionValue(ctx, in.ReportID, in.VersionNo); err != nil {
		return err
	}
	items, err := t.CacheInvalidator.InvalidatePublishedCacheView(ctx, in.ReportID, in.VersionNo, in.RoutePath, in.View)
	if err != nil {
		return internal(err)
	}
	if len(items) != 1 || items[0].View != in.View || items[0].Scope != "all" || items[0].Generation == "" || items[0].Error != "" {
		return internal(errors.New("published cache invalidation returned no exact view generation"))
	}
	return assign(output, &sdk.CacheViewInvalidation{ReportID: in.ReportID, VersionNo: in.VersionNo, View: in.View, Generation: items[0].Generation})
}

type readerBuilderEditor struct {
	raw               json.RawMessage
	markAuthorization bool
}

func (t *Transport) runReaderBuilder(ctx context.Context, reportID string, version *sdk.ReportVersion, operation readerbuilder.Operation, editors ...readerBuilderEditor) (*readerbuilder.Response, error) {
	report, err := t.getReportValue(ctx, reportID)
	if err != nil {
		return nil, err
	}
	connectors, err := t.availableConnectorNames(ctx, namespaceaccess.ID(report.OwnerID, report.Namespace))
	if err != nil {
		return nil, err
	}
	if operation.Type == readerbuilder.OperationCreateReader && operation.Reader != nil {
		copy := *operation.Reader
		if strings.TrimSpace(copy.Package) == "" {
			copy.Package = strings.TrimSuffix(report.ComponentScope, "/") + "/" + strings.Trim(report.ComponentName, "/")
		}
		if strings.TrimSpace(copy.Connector) == "" {
			copy.Connector = report.DefaultConnectorName
		}
		operation.Reader = &copy
	}
	if operation.Type == readerbuilder.OperationSetPackage && operation.Package != nil {
		copy := *operation.Package
		copy.Path = t.dynamicComponentScope(report.OwnerID, report.ID) + "/reader"
		operation.Package = &copy
	}
	types, err := t.Predicates.RuntimeTypes()
	if t.RuntimeTypes != nil {
		types, err = t.RuntimeTypes.Clone()
	}
	if err != nil {
		return nil, err
	}
	policy, err := settingstore.Read(ctx, t.DB, report.OwnerID, report.Namespace)
	if err != nil {
		return nil, err
	}
	types, err = predicatepolicy.Types(types, policy, t.Predicates)
	if err != nil {
		return nil, err
	}
	if err = codeccatalog.RegisterBuiltinTypes(types); err != nil {
		return nil, err
	}
	if err = accesscontext.RegisterTypes(types); err != nil {
		return nil, err
	}
	resourceVersion := studiors.Version{ReportID: reportID, VersionNo: version.VersionNo}
	loaded, err := studiors.Load(ctx, t.DB, []studiors.Version{resourceVersion})
	if err != nil {
		return nil, internal(err)
	}
	service := readerbuilder.New(readerbuilder.Config{
		Resources:           loaded.ByVersion[resourceVersion],
		Types:               types,
		Scope:               report.ComponentScope,
		Name:                report.ComponentName,
		AvailableConnectors: connectors,
		AvailableCaches:     readerinspection.AvailableCacheNames(t.ReaderCaches),
	})
	source := versionDQL(version)
	var response readerbuilder.Response
	switch {
	case wholeValueInputEdit(operation):
		candidate, err := editWholeValueInput(source, operation.Field)
		response = compileFieldEdit(ctx, service, source, candidate, err)
	case operation.Type == "updateOutputField" || operation.Type == "removeOutputField":
		response = applyOutputField(ctx, service, source, operation)
	default:
		response = service.Apply(ctx, readerbuilder.Request{DQL: source, Operation: operation})
	}
	if len(editors) == 0 || !response.Applied || operation.Type == readerbuilder.OperationInspect {
		return &response, nil
	}
	if err := checkAuthorizationCompositionEdit(operation, response.DQL, response.Structure); err != nil {
		return nil, invalid(err)
	}
	candidate, err := editInputErrors(response.DQL, editors[0].raw)
	if err != nil {
		return nil, invalid(err)
	}
	if editors[0].markAuthorization {
		candidate, err = markReaderAuthorization(candidate, operation, response.Structure, t.Predicates)
		if err != nil {
			return nil, invalid(err)
		}
	}
	if candidate != response.DQL {
		response = service.Apply(ctx, readerbuilder.Request{DQL: candidate, Operation: readerbuilder.Operation{Type: readerbuilder.OperationInspect}})
		response.Applied = len(response.Diagnostics) == 0 && response.Structure != nil && response.Structure.Status == "complete"
	}
	return &response, nil
}

// availableConnectorNames returns the active connector catalog visible to the
// current Studio principal. Reader Builder validates authored connector names
// against this catalog; the report default is not a special second registry.
func (t *Transport) availableConnectorNames(ctx context.Context, readerNamespace string) ([]string, error) {
	var result []string
	const pageSize = 500
	for offset := 0; ; {
		items, err := t.readConnectorCatalog(ctx, connectorCatalogRequest{ReaderNamespace: readerNamespace, Permission: "run", Status: "active", Limit: pageSize, Offset: offset})
		if err != nil {
			return nil, internal(err)
		}
		for _, item := range items {
			result = append(result, item.Name)
		}
		if len(items) < pageSize {
			break
		}
		offset += len(items)
	}
	sort.Strings(result)
	return result, nil
}

func versionDQL(version *sdk.ReportVersion) string {
	if version == nil {
		return ""
	}
	for _, source := range []string{version.GeneratedDQL, version.AuthoredDQL, version.AuthoredSQL} {
		if strings.TrimSpace(source) != "" {
			return source
		}
	}
	return ""
}

func readerInspection(version *sdk.ReportVersion, response *readerbuilder.Response, capabilities sdk.ReportCapabilities) *sdk.ReaderInspection {
	return readerinspection.Project(version, response, capabilities, nil)
}

func redactVersionDQL(version *sdk.ReportVersion, allowed bool) *sdk.ReportVersion {
	return readerinspection.RedactVersion(version, allowed)
}

func hashVersion(reportID string, versionNo int, mode, authoredSQL, authoredDQL string, spec []byte) string {
	return versionidentity.Hash(reportID, versionNo, mode, authoredSQL, authoredDQL, spec)
}

func maxZero(value int) int {
	if value < 0 {
		return 0
	}
	return value
}
func ptrTime(value time.Time) *time.Time { return &value }

type publishRequest struct {
	ReportID  string           `json:"reportId"`
	VersionNo int              `json:"versionNo"`
	Input     sdk.PublishInput `json:"input"`
}

func (t *Transport) stagePublicationRow(ctx context.Context, tx *sql.Tx, in publishRequest, version *sdk.ReportVersion, generation int64, runtimeRevision string, now time.Time) (publicationState, bool, error) {
	previous, hasPrevious, err := t.publicationSnapshot(ctx, tx, in.ReportID)
	if err != nil {
		return publicationState{}, false, internal(err)
	}
	if hasPrevious && (previous.status == "pending" || previous.status == "unpublishing") {
		return publicationState{}, false, &sdk.Error{Code: sdk.ErrorConflict, Message: "another publication transition is already staged"}
	}
	if !hasPrevious {
		versionNo := in.VersionNo
		err = publicationstore.WriteInsert(ctx, t.DB, tx, &publicationinsert.StoredPublication{
			ReportId: in.ReportID, ActiveVersionNo: versionNo, DesiredVersionNo: &versionNo,
			DesiredGeneration: generation, PublicationStatus: "pending", RuntimeRevision: &runtimeRevision,
			SpecHash: version.SpecHash, PublishedBy: in.Input.RequestedBy, PublishedAt: now,
			Has: &publicationinsert.StoredPublicationHas{ReportId: true, ActiveVersionNo: true,
				DesiredVersionNo: true, DesiredGeneration: true, ActiveGeneration: true,
				PublicationStatus: true, RuntimeRevision: true, SpecHash: true,
				PublishedBy: true, PublishedAt: true, ActivatedAt: true, FailureJson: true},
		})
		if err != nil {
			return publicationState{}, false, classify(err, "publication", in.ReportID)
		}
	} else {
		expected := previous.desiredGeneration
		versionNo := in.VersionNo
		err = publicationstore.WriteStage(ctx, t.DB, tx, "publish", generation, &publicationstage.StoredPublication{
			ReportId: in.ReportID, DesiredVersionNo: &versionNo, DesiredGeneration: &expected,
			PublicationStatus: "pending", RuntimeRevision: &runtimeRevision,
			SpecHash: version.SpecHash, PublishedBy: in.Input.RequestedBy, PublishedAt: &now,
			Has: &publicationstage.StoredPublicationHas{ReportId: true, DesiredVersionNo: true,
				DesiredGeneration: true, PublicationStatus: true, RuntimeRevision: true,
				SpecHash: true, PublishedBy: true, PublishedAt: true, FailureJson: true},
		})
		if err != nil {
			var conflict *xhandler.Conflict
			if errors.As(err, &conflict) {
				return publicationState{}, false, &sdk.Error{Code: sdk.ErrorConflict, Message: "publication generation changed before restaging"}
			}
			return publicationState{}, false, internal(err)
		}
	}
	return previous, hasPrevious, nil
}

const stagedGenerationLease = 5 * time.Minute

func (t *Transport) activatePublicationRow(ctx context.Context, activated *sql.Tx, reportID string, versionNo int, generation int64, now time.Time, event publicationEventRecord) error {
	var err error
	expected := generation
	err = publicationstore.WriteActivation(ctx, t.DB, activated, versionNo, generation, &publicationactivate.StoredPublication{
		ReportId: reportID, DesiredGeneration: &expected, ActivatedAt: &now,
		Has: &publicationactivate.StoredPublicationHas{ReportId: true,
			DesiredGeneration: true, ActivatedAt: true},
	})
	if err != nil {
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "staged publication changed before activation"}
		}
		return internal(err)
	}
	if err = t.activateVersionState(ctx, activated, reportID, versionNo, now); err != nil {
		return err
	}
	if err = t.updateReportStatusTx(ctx, activated, reportID, "active", now); err != nil {
		return err
	}
	if err = t.appendPublicationEventTx(ctx, activated, event); err != nil {
		return internal(err)
	}
	return nil
}

func (t *Transport) requirePublicationVersion(ctx context.Context, tx *sql.Tx, reportID string, versionNo int, expectedRevision int64) error {
	versions, err := t.readVersionCatalogTx(ctx, tx, versionCatalogRequest{ReportID: reportID, VersionNo: versionNo, Limit: 1})
	if err != nil {
		return internal(err)
	}
	if len(versions) != 1 || versions[0].SourceRevision != expectedRevision || versions[0].CompileStatus != "valid" {
		return &sdk.Error{Code: sdk.ErrorConflict, Message: "validated version changed during publication"}
	}
	return nil
}

type publicationState struct {
	activeVersion, desiredGeneration  int64
	desiredVersion                    sql.NullInt64
	activeGeneration                  sql.NullInt64
	status, runtimeRevision, specHash string
	publishedBy                       string
	publishedAt, activatedAt          time.Time
}

func (t *Transport) publicationSnapshot(ctx context.Context, tx *sql.Tx, reportID string) (publicationState, bool, error) {
	var value publicationState
	row, err := publicationstore.ReadRow(ctx, t.DB, tx, reportID)
	if errors.Is(err, sql.ErrNoRows) {
		return value, false, nil
	}
	if err != nil {
		return value, false, err
	}
	value.activeVersion = int64(row.ActiveVersionNo)
	value.desiredGeneration = row.DesiredGeneration
	if row.DesiredVersionNo != nil {
		value.desiredVersion = sql.NullInt64{Int64: int64(*row.DesiredVersionNo), Valid: true}
	}
	if row.ActiveGeneration != nil {
		value.activeGeneration = sql.NullInt64{Int64: *row.ActiveGeneration, Valid: true}
	}
	value.status, value.specHash, value.publishedBy = row.PublicationStatus, row.SpecHash, row.PublishedBy
	if row.RuntimeRevision != nil {
		value.runtimeRevision = *row.RuntimeRevision
	}
	if row.PublishedAt != nil {
		value.publishedAt = *row.PublishedAt
	}
	if row.ActivatedAt != nil {
		value.activatedAt = *row.ActivatedAt
	}
	return value, true, nil
}

func (t *Transport) restoreFailedPublication(ctx context.Context, reportID string, generation int64, previous publicationState, hasPrevious bool, cause error) error {
	return t.restoreFailedPublications(ctx, []*publicationMember{{request: publishRequest{ReportID: reportID}, previous: previous, hadPrevious: hasPrevious}}, generation, cause)
}

func (t *Transport) restorePublicationRow(ctx context.Context, tx *sql.Tx, reportID string, generation int64, previous publicationState, hasPrevious bool, diagnostics string) error {
	current, err := publicationstore.ReadRow(ctx, t.DB, tx, reportID)
	if err != nil {
		return fmt.Errorf("read staged publication: %w", err)
	}
	if current.DesiredGeneration != generation ||
		(current.PublicationStatus != "pending" && current.PublicationStatus != "unpublishing") {
		return &sdk.Error{Code: sdk.ErrorConflict, Message: "staged publication changed before compensation"}
	}
	expected := generation
	row := &publicationrecover.StoredPublication{ReportId: reportID, DesiredGeneration: &expected,
		PublicationStatus: current.PublicationStatus, FailureJson: &diagnostics,
		Has: &publicationrecover.StoredPublicationHas{ReportId: true, DesiredGeneration: true,
			PublicationStatus: true, FailureJson: true}}
	operation, restoreStatus := "compensate_initial", ""
	if hasPrevious {
		operation, restoreStatus = "compensate_restore", previous.status
		row.ActiveVersionNo = int(previous.activeVersion)
		row.DesiredGeneration = &previous.desiredGeneration
		row.SpecHash, row.PublishedBy = previous.specHash, previous.publishedBy
		row.RuntimeRevision = &previous.runtimeRevision
		if previous.activeGeneration.Valid {
			active := previous.activeGeneration.Int64
			row.ActiveGeneration = &active
		}
		if previous.desiredVersion.Valid {
			desired := int(previous.desiredVersion.Int64)
			row.DesiredVersionNo = &desired
		}
		if !previous.publishedAt.IsZero() {
			row.PublishedAt = &previous.publishedAt
		}
		if !previous.activatedAt.IsZero() {
			row.ActivatedAt = &previous.activatedAt
		}
		row.Has.ActiveVersionNo, row.Has.DesiredVersionNo = true, true
		row.Has.ActiveGeneration, row.Has.RuntimeRevision = true, true
		row.Has.SpecHash, row.Has.PublishedBy = true, true
		row.Has.PublishedAt, row.Has.ActivatedAt = true, true
	}
	if err := publicationstore.WriteCompensation(ctx, t.DB, tx, operation, generation, restoreStatus, row); err != nil {
		return fmt.Errorf("restore publication %q: %w", reportID, err)
	}
	return nil
}

func (t *Transport) compensateActivationFailure(ctx context.Context, reportID string, generation int64, previous publicationState, hasPrevious bool, cause error) error {
	rollbackGeneration := int64(0)
	if hasPrevious && previous.activeGeneration.Valid {
		rollbackGeneration = previous.activeGeneration.Int64
	}
	rollbackErr := t.Activator.Reload(context.WithoutCancel(ctx), rollbackGeneration)
	combined := cause
	if rollbackErr != nil {
		combined = errors.Join(cause, fmt.Errorf("runtime compensation failed: %w", rollbackErr))
	}
	if restoreErr := t.restoreFailedPublication(context.WithoutCancel(ctx), reportID, generation, previous, hasPrevious, combined); restoreErr != nil {
		combined = errors.Join(combined, fmt.Errorf("restore failed publication: %w", restoreErr))
	}
	return publicationRuntimeError("runtime_activation", combined)
}

type unpublishRequest struct {
	ReportID string             `json:"reportId"`
	Input    sdk.UnpublishInput `json:"input"`
}

func (t *Transport) unpublish(ctx context.Context, input, output any) (returnErr error) {
	t.publicationMu.Lock()
	defer t.publicationMu.Unlock()
	var in unpublishRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.ReportID) == "" {
		return invalid(errors.New("reportId is required"))
	}
	if in.Input.ExpectedActiveGeneration <= 0 {
		return invalid(errors.New("expectedActiveGeneration must be positive for unpublish"))
	}
	if principal, ok := sdk.PrincipalFromContext(ctx); ok {
		if in.Input.RequestedBy != "" && in.Input.RequestedBy != principal.Subject {
			return &sdk.Error{Code: sdk.ErrorForbidden, Message: "publisher must match the Studio principal"}
		}
		in.Input.RequestedBy = principal.Subject
	}
	if strings.TrimSpace(in.Input.RequestedBy) == "" {
		return &sdk.Error{Code: sdk.ErrorForbidden, Message: "Studio principal is required"}
	}
	ownerID, err := t.publicationEventOwner(ctx, in.ReportID)
	if err != nil {
		return err
	}
	event := publicationEventRecord{ReportID: in.ReportID, OwnerID: ownerID, Operation: "unpublish", RequestedBy: in.Input.RequestedBy, Reason: boundedPublicationText(in.Input.Reason)}
	defer func() {
		if returnErr != nil {
			t.recordPublicationFailure(ctx, event, returnErr)
		}
	}()
	if t.Activator == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "dynamic runtime activator is not configured"}
	}
	tx, err := t.DB.BeginTx(ctx, nil)
	if err != nil {
		return internal(err)
	}
	defer func() { _ = tx.Rollback() }()
	previous, found, err := t.publicationSnapshot(ctx, tx, in.ReportID)
	if err != nil {
		return internal(err)
	}
	if !found {
		return &sdk.Error{Code: sdk.ErrorNotFound, Message: "publication not found"}
	}
	if !previous.activeGeneration.Valid || previous.status != "active" {
		return &sdk.Error{Code: sdk.ErrorConflict, Message: "publication is not active"}
	}
	if previous.activeGeneration.Int64 != in.Input.ExpectedActiveGeneration {
		return &sdk.Error{Code: sdk.ErrorConflict, Message: "active publication generation does not match"}
	}
	activeVersion := int(previous.activeVersion)
	event.VersionNo = &activeVersion
	now := t.now()
	if err = t.ensureNoStagedGeneration(ctx, tx, now); err != nil {
		return err
	}
	revision := fmt.Sprintf("unpublish:%s:%s", in.ReportID, rand.Text())
	generation, err := t.createBuildingGeneration(ctx, tx, revision, in.Input.RequestedBy, now)
	if err != nil {
		return classify(err, "runtime generation", fmt.Sprint(generation))
	}
	expected := previous.desiredGeneration
	err = publicationstore.WriteStage(ctx, t.DB, tx, "unpublish", generation, &publicationstage.StoredPublication{
		ReportId: in.ReportID, DesiredGeneration: &expected, PublicationStatus: "unpublishing",
		Has: &publicationstage.StoredPublicationHas{ReportId: true, DesiredVersionNo: true,
			DesiredGeneration: true, PublicationStatus: true, FailureJson: true},
	})
	if err != nil {
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "publication changed before unpublish staging"}
		}
		return internal(err)
	}
	if err = commitWithServerGuard(ctx, tx); err != nil {
		return internal(err)
	}
	event.GenerationNo = &generation
	if err = t.Activator.Reload(ctx, generation); err != nil {
		if restoreErr := t.restoreFailedPublication(context.WithoutCancel(ctx), in.ReportID, generation, previous, true, err); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore failed publication: %w", restoreErr))
		}
		return publicationRuntimeError("runtime_reload", err)
	}
	event.Status = "succeeded"
	event.OccurredAt = now
	if err = t.activateUnpublish(ctx, in.ReportID, generation, now, event); err != nil {
		return t.compensateActivationFailure(ctx, in.ReportID, generation, previous, true, err)
	}
	value := &sdk.Publication{ReportID: in.ReportID, ActiveVersionNo: int(previous.activeVersion), DesiredGeneration: generation, Status: "unpublished", PublishedAt: ptrTime(now)}
	return assign(output, value)
}

func (t *Transport) activateUnpublish(ctx context.Context, reportID string, generation int64, now time.Time, event publicationEventRecord) error {
	tx, err := t.DB.BeginTx(ctx, nil)
	if err != nil {
		return internal(err)
	}
	defer func() { _ = tx.Rollback() }()
	expected := generation
	err = publicationstore.WriteDelete(ctx, t.DB, tx, &publicationdelete.StoredPublication{
		ReportId: reportID, DesiredGeneration: &expected, ShouldDelete: true,
		Has: &publicationdelete.StoredPublicationHas{ReportId: true, DesiredGeneration: true, ShouldDelete: true},
	})
	if err != nil {
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &sdk.Error{Code: sdk.ErrorConflict, Message: "staged unpublish changed before activation"}
		}
		return internal(err)
	}
	reportCount, err := t.repointActivePublications(ctx, tx, reportID, generation)
	if err != nil {
		return err
	}
	if err = t.activateGenerationState(ctx, tx, generation, reportCount, now); err != nil {
		return err
	}
	if event.VersionNo == nil {
		return &sdk.Error{Code: sdk.ErrorConflict, Message: "active version is missing during unpublish"}
	}
	if err = t.unpublishVersionState(ctx, tx, reportID, *event.VersionNo); err != nil {
		return err
	}
	if err = t.updateReportStatusTx(ctx, tx, reportID, "disabled", now); err != nil {
		return err
	}
	if err = t.appendPublicationEventTx(ctx, tx, event); err != nil {
		return internal(err)
	}
	if err = commitWithServerGuard(ctx, tx); err != nil {
		return internal(err)
	}
	return nil
}

func (t *Transport) getPublication(ctx context.Context, reportID string, output any) error {
	if reportID == "" {
		return mapReadError(sql.ErrNoRows, "publication", reportID)
	}
	value, err := publicationstore.ReadStatus(ctx, t.DB, reportID)
	if err != nil {
		return mapReadError(err, "publication", reportID)
	}
	return assign(output, value)
}

func (t *Transport) runtimeStatus(ctx context.Context, output any) error {
	var value sdk.RuntimeStatus
	if t.ReleaseManagementAvailable || t.ReleaseNamespace != "" {
		value.ReleasesAvailable = true
		value.ReleaseNamespace = t.ReleaseNamespace
	}
	active, err := t.readActiveGeneration(ctx)
	if err != nil {
		return internal(err)
	}
	if active == nil {
		value.Status = "idle"
	} else {
		value.ActiveGeneration, value.Status, value.ReportCount = active.GenerationNo, active.Status, active.ReportCount
		value.ActivatedAt = active.ActivatedAt
		if len(active.DiagnosticsJson) > 0 {
			_ = json.Unmarshal(active.DiagnosticsJson, &value.Diagnostics)
		}
		readers, readErr := t.runtimeReaders(ctx, value.ActiveGeneration)
		if readErr != nil {
			return internal(readErr)
		}
		value.Readers = readers
	}
	checkedAt := time.Now().UTC()
	if t.Now != nil {
		checkedAt = t.Now().UTC()
	}
	if t.RuntimeProbe == nil {
		value.Host = &sdk.RuntimeHost{Status: "unknown", CheckedAt: checkedAt}
	} else if host, probeErr := t.RuntimeProbe.ProbeRuntime(ctx); probeErr != nil || host == nil {
		value.Host = &sdk.RuntimeHost{Status: "unavailable", CheckedAt: checkedAt}
		if probeErr != nil {
			value.Diagnostics = append(value.Diagnostics, runtimevalidation.Diagnostics(probeErr)...)
		}
	} else {
		if host.CheckedAt.IsZero() {
			host.CheckedAt = checkedAt
		}
		value.Host = host
		// Publication state and runtime availability are separate. A recovered
		// namespace may serve healthy readers while one published family failed
		// initialization; do not report that family as callable.
		if len(host.Diagnostics) > 0 {
			value.Diagnostics = append(value.Diagnostics, host.Diagnostics...)
			failed := make(map[string]bool, len(host.Diagnostics))
			for _, diagnostic := range host.Diagnostics {
				if diagnostic.Severity == "error" {
					failed[diagnostic.Field] = true
				}
			}
			for i := range value.Readers {
				if failed[value.Readers[i].ReportID] {
					value.Readers[i].Status = "unavailable"
				}
			}
		}
	}
	return assign(output, &value)
}

func (t *Transport) runtimeReaders(ctx context.Context, generation int64) ([]sdk.RuntimeReader, error) {
	result, err := t.readRuntimeReaderCatalog(ctx, generation)
	if err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return result, nil
	}
	for position := range result {
		version, loadErr := t.getVersionValue(ctx, result[position].ReportID, result[position].VersionNo)
		if loadErr != nil {
			return nil, loadErr
		}
		inspected, inspectErr := t.runReaderBuilder(ctx, result[position].ReportID, version, readerbuilder.Operation{Type: readerbuilder.OperationInspect})
		if inspectErr != nil {
			return nil, inspectErr
		}
		if inspected.Structure == nil || inspected.Structure.Component == nil {
			continue
		}
		seenTools := map[string]bool{}
		for _, exposure := range result[position].MCPExposures {
			seenTools[strings.ToLower(exposure.Name)] = true
		}
		for _, route := range inspected.Structure.Component.Routes {
			if route == nil {
				continue
			}
			for _, exposure := range route.MCP {
				if exposure == nil || exposure.Kind != "" && exposure.Kind != "tool" || strings.TrimSpace(exposure.Name) == "" || seenTools[strings.ToLower(exposure.Name)] {
					continue
				}
				seenTools[strings.ToLower(exposure.Name)] = true
				result[position].MCPExposures = append(result[position].MCPExposures, sdk.RuntimeMCPExposure{Kind: "tool", Name: exposure.Name, Component: inspected.Structure.Component.Name, Method: route.Method, Path: route.Path, Description: exposure.Description, Enabled: true})
			}
		}
		for _, projected := range datlyreport.ProjectedComponents(inspected.Structure.Component) {
			if seenTools[strings.ToLower(projected.Name)] {
				continue
			}
			seenTools[strings.ToLower(projected.Name)] = true
			result[position].MCPExposures = append(result[position].MCPExposures, sdk.RuntimeMCPExposure{Kind: "tool", Name: projected.Name, Component: projected.Name, Method: projected.Method, Path: projected.Path, Description: projected.Description, Enabled: projected.MCPEnabled})
		}
	}

	return result, nil
}

type previewRequest struct {
	ReportID  string           `json:"reportId"`
	VersionNo int              `json:"versionNo"`
	Input     sdk.PreviewInput `json:"input"`
}

func (t *Transport) preview(ctx context.Context, input, output any) error {
	if t.Preview == nil {
		return &sdk.Error{Code: sdk.ErrorUnavailable, Message: "preview executor is not configured"}
	}
	var in previewRequest
	if err := decode(input, &in); err != nil {
		return invalid(err)
	}
	if strings.TrimSpace(in.ReportID) == "" || in.VersionNo <= 0 {
		return invalid(errors.New("reportId and versionNo are required"))
	}
	executionCtx, cancel := context.WithTimeout(ctx, previewExecutionTimeout)
	defer cancel()
	result, err := t.Preview.Execute(executionCtx, in.ReportID, in.VersionNo, in.Input)
	if err != nil {
		var sdkErr *sdk.Error
		if errors.As(err, &sdkErr) {
			return err
		}
		return internal(err)
	}
	return assign(output, result)
}

func nullable(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}
func assign(output, value any) error {
	if output == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, output)
}
func invalid(err error) error {
	return &sdk.Error{Code: sdk.ErrorInvalidArgument, Message: err.Error(), Cause: err}
}
func internal(err error) error {
	return &sdk.Error{Code: sdk.ErrorInternal, Message: err.Error(), Cause: err}
}
func classify(err error, kind, id string) error {
	if strings.Contains(strings.ToLower(err.Error()), "constraint") || strings.Contains(strings.ToLower(err.Error()), "unique") {
		return &sdk.Error{Code: sdk.ErrorConflict, Message: fmt.Sprintf("%s %q already exists", kind, id), Cause: err}
	}
	return internal(err)
}
func mapReadError(err error, kind, id string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return &sdk.Error{Code: sdk.ErrorNotFound, Message: fmt.Sprintf("%s %q not found", kind, id), Cause: err}
	}
	return internal(err)
}
