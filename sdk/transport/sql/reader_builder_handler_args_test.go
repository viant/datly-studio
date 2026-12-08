package sqltransport

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/schema"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/studio/predicatecatalog"
	"github.com/viant/datly-studio/studio/settings"
	rangefilter "github.com/viant/datly/runtime/predicate"
	"github.com/viant/datly/transcribe/dql"
	"github.com/viant/datly/typecatalog"
	"github.com/viant/x"
	xpredicate "github.com/viant/xdatly/predicate"
)

// This handler supplies real method authority to the authoring compiler. The
// test verifies editing/persistence, not execution of a business predicate.
type persistedArgumentHandler struct{}

func (*persistedArgumentHandler) Compute(context.Context, any, ...any) (*xpredicate.Criteria, error) {
	return nil, nil
}

func TestReaderBuilderHandlerArgumentsPersistThroughSQLiteReload(t *testing.T) {
	ctx := sdk.WithPrincipal(context.Background(), sdk.Principal{Subject: "owner"})
	path := filepath.Join(t.TempDir(), "studio.db")
	db, err := sql.Open("sqlite", "file:"+path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, schema.ApplySQLite(ctx, db, "studio"))
	types := typecatalog.NewCatalog()
	require.NoError(t, types.Register(typecatalog.TypeOriginPackage, x.NewType(reflect.TypeFor[persistedArgumentHandler](), x.WithPkgPath("example.com/filters"), x.WithName("Scope"))))
	predicates, err := predicatecatalog.New(predicatecatalog.Package{Path: "example.com/filters", Types: []reflect.Type{reflect.TypeFor[persistedArgumentHandler]()}})
	require.NoError(t, err)
	newClient := func() sdk.Client {
		client, e := sdk.NewClient(&Transport{DB: db, Authorizer: allowAuthorizer{}, RuntimeTypes: types, Predicates: predicates})
		require.NoError(t, e)
		return client
	}
	client := newClient()
	connector, err := client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: "main", Driver: "sqlite"})
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE connectors SET status='active' WHERE name=?`, connector.Name)
	require.NoError(t, err)
	component, err := client.Components().Create(ctx, sdk.CreateComponentInput{Slug: "predicate-arguments", Title: "Predicate arguments", DefaultConnectorName: connector.Name})
	require.NoError(t, err)
	source := `#setting($_ = $route('/records','GET'))
#define($_ = $IDs<[]int>(query/ids).Optional())
SELECT records.* FROM (SELECT r.id,r.name FROM records r) records`
	version, err := client.Versions().Create(ctx, component.ID, sdk.CreateVersionInput{AuthoringMode: "dql", AuthoredDQL: source})
	require.NoError(t, err)
	operation := json.RawMessage(`{"type":"addFieldPredicate","predicate":{"field":"IDs","view":"records","group":0,"name":"handler","args":["example.com/filters.Scope"],"handlerArgs":["alias","r","enabled",false,"limit",10,"nullable",null]}}`)
	result, err := client.Versions().ApplyReaderCommand(ctx, component.ID, version.VersionNo, sdk.ReaderBuilderCommand{ExpectedSourceRevision: version.SourceRevision, Operation: operation})
	require.NoError(t, err)
	require.False(t, result.Applied, "linked external handlers must not bypass namespace package selection")
	currentSettings, err := client.Namespaces().GetSettings(ctx, component.Namespace)
	require.NoError(t, err)
	_, err = client.Namespaces().UpdateSettings(settingsAdminContext(t, ctx), component.Namespace, sdk.UpdateNamespaceSettingsInput{ETag: currentSettings.ETag, Settings: settings.Namespace{Security: &settings.Security{PredicatePackages: []string{"example.com/filters"}}}})
	require.NoError(t, err)
	result, err = client.Versions().ApplyReaderCommand(ctx, component.ID, version.VersionNo, sdk.ReaderBuilderCommand{ExpectedSourceRevision: version.SourceRevision, Operation: operation})
	require.NoError(t, err)
	require.True(t, result.Applied, "%+v", result.Inspection.Diagnostics)
	expected := []any{"alias", "r", "enabled", false, "limit", 10, "nullable", nil}
	assertArguments := func(text string, want []any) {
		t.Helper()
		declarations, e := dql.DeclarationOccurrences(text)
		require.NoError(t, e)
		require.Len(t, declarations[0].Predicates, 1)
		require.Equal(t, []string{"example.com/filters.Scope"}, declarations[0].Predicates[0].Predicate.Args)
		require.Equal(t, want, declarations[0].Predicates[0].Predicate.HandlerArgs)
	}
	assertArguments(result.Inspection.DQL, expected)
	require.NoError(t, db.Close())
	db, err = sql.Open("sqlite", "file:"+path)
	require.NoError(t, err)
	client = newClient()
	loaded, err := client.Versions().Get(ctx, component.ID, version.VersionNo)
	require.NoError(t, err)
	assertArguments(loaded.AuthoredDQL, expected)
	// Explicit [] clears persisted configuration through the same raw JSON path.
	clear := json.RawMessage(`{"type":"updateFieldPredicate","predicate":{"field":"IDs","occurrence":0,"view":"records","group":0,"name":"handler","args":["example.com/filters.Scope"],"handlerArgs":[]}}`)
	cleared, err := client.Versions().ApplyReaderCommand(ctx, component.ID, version.VersionNo, sdk.ReaderBuilderCommand{ExpectedSourceRevision: loaded.SourceRevision, Operation: clear})
	require.NoError(t, err)
	require.True(t, cleared.Applied, "%+v", cleared.Inspection.Diagnostics)
	assertArguments(cleared.Inspection.DQL, nil)
	stored, err := client.Versions().Get(ctx, component.ID, version.VersionNo)
	require.NoError(t, err)
	assertArguments(stored.AuthoredDQL, nil)
}

func TestReaderPredicateChoicesSaveLinkedFilterAndNamespaceAuthorization(t *testing.T) {
	ctx := sdk.WithPrincipal(t.Context(), sdk.Principal{Subject: "owner"})
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, schema.ApplySQLite(ctx, db, "studio"))

	const authPackage = "example.com/filters"
	const rangePackage = "github.com/viant/datly/runtime/predicate"
	catalog, err := predicatecatalog.New(
		predicatecatalog.Package{Path: authPackage, Types: []reflect.Type{reflect.TypeFor[persistedArgumentHandler]()}},
		predicatecatalog.Package{Path: rangePackage, AuthorizationTypes: []string{}, Types: []reflect.Type{reflect.TypeFor[rangefilter.DateRange](), reflect.TypeFor[rangefilter.DateRangeInput]()}},
	)
	require.NoError(t, err)
	client, err := sdk.NewClient(&Transport{DB: db, Authorizer: allowAuthorizer{}, Predicates: catalog})
	require.NoError(t, err)
	connector, err := client.Connectors().Create(ctx, sdk.CreateConnectorInput{Name: "main", Driver: "sqlite"})
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE connectors SET status='active' WHERE name=?`, connector.Name)
	require.NoError(t, err)
	component, err := client.Components().Create(ctx, sdk.CreateComponentInput{Slug: "predicate-choice", Title: "Predicate choice", DefaultConnectorName: connector.Name})
	require.NoError(t, err)
	version, err := client.Versions().Create(ctx, component.ID, sdk.CreateVersionInput{AuthoringMode: "dql", AuthoredDQL: `#setting($_ = $route('/records','GET'))
#define($_ = $TrustedScope<int>(const/scope).Value(1))
SELECT records.* FROM (SELECT
 r.id, r.event_date FROM records r) records`})
	require.NoError(t, err)
	inspection, err := client.Versions().Inspect(ctx, component.ID, version.VersionNo)
	require.NoError(t, err)
	var choices struct {
		LinkedFilters []predicatecatalog.FilterDescriptor `json:"linkedFilters"`
	}
	require.NoError(t, json.Unmarshal(inspection.Structure, &choices))
	require.Len(t, choices.LinkedFilters, 1)
	require.Equal(t, rangePackage+".DateRange", choices.LinkedFilters[0].Handler)
	require.Equal(t, "*"+rangePackage+".DateRangeInput", choices.LinkedFilters[0].InputType)

	apply := func(revision int64, command string) (*sdk.ReaderBuilderResult, error) {
		return client.Versions().ApplyReaderCommand(ctx, component.ID, version.VersionNo, sdk.ReaderBuilderCommand{ExpectedSourceRevision: revision, Operation: json.RawMessage(command)})
	}
	filter, err := apply(version.SourceRevision, `{"type":"batch","operations":[{"type":"addField","field":{"name":"Window","type":"*github.com/viant/datly/runtime/predicate.DateRangeInput","sourceKind":"body","sourceName":"window","required":true}},{"type":"addFieldPredicate","predicate":{"field":"Window","view":"records","group":0,"name":"handler","args":["github.com/viant/datly/runtime/predicate.DateRange"],"handlerArgs":["Alias","r","DateColumn","event_date"],"combineOperator":"AND","groupOperator":"AND"}}]}`)
	require.NoError(t, err)
	require.True(t, filter.Applied, "%+v", filter.Inspection.Diagnostics)
	revision := filter.Inspection.Version.SourceRevision

	authCommand := `{"type":"addFieldPredicate","predicate":{"field":"TrustedScope","view":"records","group":0,"name":"handler","args":["example.com/filters.persistedArgumentHandler"],"applyWhenAbsent":true,"combineOperator":"AND","groupOperator":"AND","auth":true}}`
	rejected, err := apply(revision, authCommand)
	require.NoError(t, err)
	require.False(t, rejected.Applied, "unselected authorization package must fail compilation")

	_, err = apply(revision, `{"type":"addFieldPredicate","predicate":{"field":"Window","view":"records","group":0,"name":"handler","args":["github.com/viant/datly/runtime/predicate.DateRange"],"applyWhenAbsent":true,"combineOperator":"AND","groupOperator":"AND","auth":true}}`)
	require.ErrorContains(t, err, "host-approved authorization predicate")

	currentSettings, err := client.Namespaces().GetSettings(ctx, component.Namespace)
	require.NoError(t, err)
	_, err = client.Namespaces().UpdateSettings(settingsAdminContext(t, ctx), component.Namespace, sdk.UpdateNamespaceSettingsInput{ETag: currentSettings.ETag, Settings: settings.Namespace{Security: &settings.Security{PredicatePackages: []string{authPackage}, RequireSecurityPredicate: true}}})
	require.NoError(t, err)
	authorized, err := apply(revision, authCommand)
	require.NoError(t, err)
	require.True(t, authorized.Applied, "%+v", authorized.Inspection.Diagnostics)
	stored, err := client.Versions().Get(ctx, component.ID, version.VersionNo)
	require.NoError(t, err)
	require.Contains(t, stored.AuthoredDQL, ".ApplyWhenAbsentAuthPredicate(0")
	require.Contains(t, stored.AuthoredDQL, ".WithPredicate(0")
	require.NotContains(t, stored.AuthoredDQL, "#import")
	declarations, err := dql.DeclarationOccurrences(stored.AuthoredDQL)
	require.NoError(t, err)
	flags := map[string]bool{}
	for _, declaration := range declarations {
		if declaration.Parameter != nil && len(declaration.Predicates) != 0 {
			flags[declaration.Parameter.Name] = declaration.Predicates[0].Predicate.Auth
		}
	}
	require.Equal(t, map[string]bool{"TrustedScope": true, "Window": false}, flags)
	require.Equal(t, 1, strings.Count(stored.AuthoredDQL, "FilterGroup(0"), "both predicates share the existing WHERE expansion")

	_, err = apply(stored.SourceRevision, `{"type":"updatePredicateGroup","predicateGroup":{"group":0,"views":["records"],"operator":"OR"}}`)
	require.ErrorContains(t, err, "must combine authorization and filters with AND")
}
