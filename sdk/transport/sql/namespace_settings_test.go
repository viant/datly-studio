package sqltransport

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/settingstore"
	"github.com/viant/datly-studio/runtime/accessprovider"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/studio/predicatecatalog"
	"github.com/viant/datly-studio/studio/settings"
	"reflect"
	"testing"
	"time"
)

func TestNamespaceSettingsAuthorizationCASAndSourcePreservation(t *testing.T) {
	f := newImportFixture(t)
	adminCtx := settingsAdminContext(t, f.ctx)
	before, err := f.client.Namespaces().GetSettings(f.ctx, f.report.Namespace)
	require.NoError(t, err)
	bytes := int64(100)
	saved, err := f.client.Namespaces().UpdateSettings(adminCtx, f.report.Namespace, sdk.UpdateNamespaceSettingsInput{ETag: before.ETag, Settings: settings.Namespace{ResourceLimits: &settings.ResourceLimits{MaxBytesProcessed: &bytes}}})
	require.NoError(t, err)
	require.Equal(t, before.ETag+1, saved.ETag)
	_, err = f.client.Namespaces().UpdateSettings(adminCtx, f.report.Namespace, sdk.UpdateNamespaceSettingsInput{ETag: before.ETag, Settings: settings.Namespace{Security: &settings.Security{}}})
	require.Error(t, err)
	other := sdk.WithPrincipal(context.Background(), sdk.Principal{Subject: "other"})
	_, err = f.client.Namespaces().GetSettings(other, f.report.Namespace)
	require.Error(t, err)
	// Ordinary namespace edits preserve policy rows.
	title := "Updated namespace"
	_, err = f.client.Namespaces().Update(adminCtx, f.report.Namespace, sdk.UpdateNamespaceInput{ETag: saved.ETag, Title: &title})
	require.NoError(t, err)
	got, err := f.client.Namespaces().GetSettings(f.ctx, f.report.Namespace)
	require.NoError(t, err)
	require.EqualValues(t, 100, *got.Settings.ResourceLimits.MaxBytesProcessed)
}
func TestResourceCheckEditInvalidatesValidationAndPreservesSource(t *testing.T) {
	f := newImportFixture(t)
	v, err := f.client.Versions().Create(f.ctx, f.report.ID, sdk.CreateVersionInput{AuthoringMode: "dql", AuthoredDQL: "SELECT 1"})
	require.NoError(t, err)
	require.False(t, v.ResourceCheckEnabled)
	result, err := f.client.Versions().Apply(f.ctx, f.report.ID, v.VersionNo, sdk.EditCommand{Kind: "set_resource_check", ExpectedSourceRevision: v.SourceRevision, Payload: json.RawMessage(`{"resourceCheckEnabled":true}`)})
	require.NoError(t, err)
	require.True(t, result.Version.ResourceCheckEnabled)
	require.Equal(t, v.SourceRevision+1, result.Version.SourceRevision)
	require.Equal(t, "pending", result.Version.CompileStatus)
	require.Nil(t, result.Version.ValidatedAt)
	require.Equal(t, v.AuthoredDQL, result.Version.AuthoredDQL)
	_, err = f.client.Versions().Apply(f.ctx, f.report.ID, v.VersionNo, sdk.EditCommand{Kind: "set_resource_check", ExpectedSourceRevision: v.SourceRevision, Payload: json.RawMessage(`{"resourceCheckEnabled":false}`)})
	require.Error(t, err)
	result, err = f.client.Versions().Apply(f.ctx, f.report.ID, v.VersionNo, sdk.EditCommand{Kind: "set_resource_check", ExpectedSourceRevision: result.Version.SourceRevision, Payload: json.RawMessage(`{"resourceCheckEnabled":false}`)})
	require.NoError(t, err)
	require.False(t, result.Version.ResourceCheckEnabled)
}

func TestPredicateDiscoveryUsesTheRequestedNamespacePackages(t *testing.T) {
	f := newImportFixture(t)
	adminCtx := settingsAdminContext(t, f.ctx)
	catalog, err := predicatecatalog.New(predicatecatalog.Package{Path: "example.com/security/alpha", Types: []reflect.Type{reflect.TypeFor[dynamicPredicateFixture]()}}, predicatecatalog.Package{Path: "example.com/security/beta", Types: []reflect.Type{reflect.TypeFor[dynamicPredicateFixture]()}})
	require.NoError(t, err)
	f.transport.Predicates = catalog
	current, err := f.client.Namespaces().GetSettings(f.ctx, f.report.Namespace)
	require.NoError(t, err)
	_, err = f.client.Namespaces().UpdateSettings(adminCtx, f.report.Namespace, sdk.UpdateNamespaceSettingsInput{ETag: current.ETag, Settings: settings.Namespace{Security: &settings.Security{PredicatePackages: []string{"example.com/security/alpha"}}}})
	require.NoError(t, err)
	namespace, err := f.client.Namespaces().Get(f.ctx, f.report.Namespace)
	require.NoError(t, err)
	page, err := f.client.AuthorizationPredicates().Types(sdk.WithNamespaceSelection(f.ctx, namespace.NamespaceID))
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, "example.com/security/alpha", page.Items[0].PackagePath)
	global, err := f.client.AuthorizationPredicates().Types(f.ctx)
	require.NoError(t, err)
	require.Len(t, global.Items, 2)
	other := sdk.WithPrincipal(context.Background(), sdk.Principal{Subject: "other"})
	_, err = f.client.AuthorizationPredicates().Types(sdk.WithNamespaceSelection(other, namespace.NamespaceID))
	require.Error(t, err)
}

func TestPredicateRequirementAppliesToValidationNotAcceptedPublication(t *testing.T) {
	f := newImportFixture(t)
	v, err := f.client.Versions().Create(f.ctx, f.report.ID, sdk.CreateVersionInput{AuthoringMode: "dql", AuthoredDQL: "SELECT 1"})
	require.NoError(t, err)
	validation, err := f.client.Versions().Validate(f.ctx, f.report.ID, v.VersionNo, v.SourceRevision)
	require.NoError(t, err)
	require.True(t, validation.Valid)
	current, err := f.client.Namespaces().GetSettings(f.ctx, f.report.Namespace)
	require.NoError(t, err)
	require.NoError(t, settingstore.Write(f.ctx, f.db, f.report.OwnerID, f.report.Namespace, current.ETag, "owner", map[string]json.RawMessage{"security": json.RawMessage(`{"predicatePackages":["example.com/security"],"requireSecurityPredicate":true}`)}))
	_, err = f.client.Publications().Publish(f.ctx, f.report.ID, v.VersionNo, sdk.PublishInput{ExpectedSourceRevision: v.SourceRevision})
	require.ErrorContains(t, err, "dynamic runtime activator is not configured", "accepted source must reach activation without retroactive authoring rejection")
	var count int
	require.NoError(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM runtime_generations").Scan(&count))
	require.Zero(t, count)
	require.NoError(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM component_publications").Scan(&count))
	require.Zero(t, count)
	validation, err = f.client.Versions().Validate(f.ctx, f.report.ID, v.VersionNo, v.SourceRevision)
	require.NoError(t, err)
	require.False(t, validation.Valid, "explicit authoring validation must enforce the current requirement")
	require.Contains(t, string(validation.Version.CompileDiagnostics), "namespace_security_predicate_required")
	// The owning namespace flag is independent; another namespace's reader is not blocked by it.
	other, err := f.client.Namespaces().Create(f.ctx, sdk.CreateNamespaceInput{Name: "beta", Title: "Beta"})
	require.NoError(t, err)
	otherComponent, err := f.client.Components().Create(f.ctx, sdk.CreateComponentInput{Namespace: other.Name, Slug: "other", Title: "Other", DefaultConnectorName: f.report.DefaultConnectorName})
	require.NoError(t, err)
	otherVersion, err := f.client.Versions().Create(f.ctx, otherComponent.ID, sdk.CreateVersionInput{AuthoringMode: "dql", AuthoredDQL: "SELECT 1"})
	require.NoError(t, err)
	require.NoError(t, f.transport.requireNamespaceAuthorizationPredicate(f.ctx, otherComponent.ID, otherVersion))
}

type settingsAdminProvider struct {
	subject string
	roles   []string
}

func (p settingsAdminProvider) Resolve(context.Context) (authz.Facts, error) {
	return authz.Facts{Subject: p.subject, Issuer: "settings-test", Tenant: "settings-test", Roles: p.roles, ValidUntil: time.Now().Add(time.Minute)}, nil
}
func settingsAdminContext(t *testing.T, ctx context.Context) context.Context {
	t.Helper()
	t.Setenv("STUDIO_NAMESPACE_ADMIN_ROLE", "NAMESPACE_ADMIN")
	return accessprovider.WithProvider(ctx, settingsAdminProvider{subject: "owner", roles: []string{"NAMESPACE_ADMIN"}})
}

func TestNamespaceSettingsRequireAdministratorWhenNoManagerIsAssigned(t *testing.T) {
	f := newImportFixture(t)
	admin := settingsAdminContext(t, f.ctx)
	current, err := f.client.Namespaces().GetSettings(f.ctx, f.report.Namespace)
	require.NoError(t, err)
	require.False(t, current.CanEdit)
	limit := int64(100)
	update := sdk.UpdateNamespaceSettingsInput{ETag: current.ETag, Settings: settings.Namespace{ResourceLimits: &settings.ResourceLimits{MaxBytesProcessed: &limit}}}
	_, err = f.client.Namespaces().UpdateSettings(f.ctx, f.report.Namespace, update)
	require.ErrorContains(t, err, "administrator")
	saved, err := f.client.Namespaces().UpdateSettings(admin, f.report.Namespace, update)
	require.NoError(t, err)
	require.True(t, saved.CanEdit)
	_, err = f.client.Namespaces().UpdateSettings(f.ctx, f.report.Namespace, sdk.UpdateNamespaceSettingsInput{ETag: saved.ETag, RemoveKeys: []string{"resourceLimits"}})
	require.ErrorContains(t, err, "administrator")
	removed, err := f.client.Namespaces().UpdateSettings(admin, f.report.Namespace, sdk.UpdateNamespaceSettingsInput{ETag: saved.ETag, RemoveKeys: []string{"resourceLimits"}})
	require.NoError(t, err)
	require.Nil(t, removed.Settings.ResourceLimits)
	var count int
	require.NoError(t, f.db.QueryRowContext(f.ctx, "SELECT COUNT(*) FROM namespace_settings").Scan(&count))
	require.Zero(t, count)
}

func TestExplicitNamespaceManagerConfiguresOnlyTheStoredGrant(t *testing.T) {
	f := newImportFixture(t)
	admin := settingsAdminContext(t, f.ctx)
	t.Setenv("STUDIO_NAMESPACE_CREATE_ROLES", "NAMESPACE_ADMIN")
	client := f.client.Namespaces()
	team, err := client.Create(admin, sdk.CreateNamespaceInput{
		Name: "team", Title: "Team", ManagerRoles: []string{"TEAM_MANAGER"}, AllowedRoles: []string{"READER"},
	})
	require.NoError(t, err)
	as := func(role string) context.Context {
		ctx := sdk.WithPrincipal(f.ctx, sdk.Principal{Subject: "delegate"})
		return accessprovider.WithProvider(ctx, settingsAdminProvider{subject: "delegate", roles: []string{role}})
	}
	manager, reader := as("TEAM_MANAGER"), as("READER")
	before, err := client.GetSettings(manager, team.Name)
	require.NoError(t, err)
	require.True(t, before.CanEdit)
	limit := int64(100)
	update := sdk.UpdateNamespaceSettingsInput{ETag: before.ETag, Settings: settings.Namespace{ResourceLimits: &settings.ResourceLimits{MaxBytesProcessed: &limit}}}
	_, err = client.UpdateSettings(reader, team.Name, update)
	require.True(t, namespaceCode(err, sdk.ErrorForbidden))
	saved, err := client.UpdateSettings(manager, team.Name, update)
	require.NoError(t, err)
	require.Equal(t, before.ETag+1, saved.ETag)
	_, err = client.UpdateSettings(manager, team.Name, update)
	require.True(t, namespaceCode(err, sdk.ErrorConflict))
	proposed := []string{"READER"}
	_, err = client.Update(reader, team.Name, sdk.UpdateNamespaceInput{ETag: saved.ETag, ManagerRoles: &proposed})
	require.True(t, namespaceCode(err, sdk.ErrorForbidden))
	title := "Updated"
	after, err := client.Update(manager, team.Name, sdk.UpdateNamespaceInput{ETag: saved.ETag, Title: &title})
	require.NoError(t, err)
	require.Equal(t, title, after.Title)
	_, err = client.Create(manager, sdk.CreateNamespaceInput{Name: "another", Title: "Another"})
	require.True(t, namespaceCode(err, sdk.ErrorForbidden))
	_, err = client.UpdateSettings(manager, f.report.Namespace, update)
	require.Error(t, err)
	_, err = client.Update(admin, team.Name, sdk.UpdateNamespaceInput{ETag: after.ETag, ManagerRoles: &[]string{}, AllowedRoles: &[]string{"TEAM_MANAGER"}})
	require.NoError(t, err)
	current, err := client.GetSettings(manager, team.Name)
	require.NoError(t, err)
	require.False(t, current.CanEdit)
	update.ETag = current.ETag
	_, err = client.UpdateSettings(manager, team.Name, update)
	require.True(t, namespaceCode(err, sdk.ErrorForbidden))
}

func TestReportingSettingsRoundTrip(t *testing.T) {
	f := newImportFixture(t)
	ctx := settingsAdminContext(t, f.ctx)
	ns := f.report.Namespace
	initial, err := f.client.Namespaces().GetSettings(ctx, ns)
	require.NoError(t, err)
	payload := sdk.UpdateNamespaceSettingsInput{ETag: initial.ETag, Settings: settings.Namespace{Reporting: &settings.Reporting{Enabled: true, ToolPrefix: "demo_", Tools: settings.ReportTools{Run: "demo_run"}}}}
	saved, err := f.client.Namespaces().UpdateSettings(ctx, ns, payload)
	require.NoError(t, err)
	require.Equal(t, payload.Settings.Reporting, saved.Settings.Reporting)
	require.Equal(t, initial.Settings.Security, saved.Settings.Security)
	_, err = f.client.Namespaces().UpdateSettings(ctx, ns, payload)
	require.Error(t, err)
	payload.ETag = saved.ETag
	payload.Settings.Reporting.Tools.Run = "list_reports"
	_, err = f.client.Namespaces().UpdateSettings(ctx, ns, payload)
	require.Error(t, err)
	payload.Settings.Reporting.Tools.Run = "run"
	payload.Settings.Reporting.Handler = "example.org/unlinked.Handler"
	_, err = f.client.Namespaces().UpdateSettings(ctx, ns, payload)
	require.Error(t, err)
}

func TestManagedReportingLockedOnSDK(t *testing.T) {
	f := newImportFixture(t)
	ctx := settingsAdminContext(t, f.ctx)
	ns := f.report.Namespace
	cfg := settings.Reporting{Enabled: true, ToolPrefix: "alpha_"}
	f.transport.Reporting.Managed = map[string]settings.Reporting{ns: cfg}
	value, err := f.client.Namespaces().GetSettings(ctx, ns)
	require.NoError(t, err)
	require.True(t, value.ReportingManaged)
	require.Equal(t, &cfg, value.Settings.Reporting)
	for _, input := range []sdk.UpdateNamespaceSettingsInput{
		{ETag: value.ETag, Settings: settings.Namespace{Reporting: &settings.Reporting{}}},
		{ETag: value.ETag, RemoveKeys: []string{"reporting"}},
	} {
		_, err = f.client.Namespaces().UpdateSettings(ctx, ns, input)
		require.ErrorContains(t, err, "managed by deployment")
	}
	after, err := f.client.Namespaces().GetSettings(ctx, ns)
	require.NoError(t, err)
	require.Equal(t, value, after)
}

func TestReaderPredicateExceptionAdmission(t *testing.T) {
	f := newImportFixture(t)
	ctx := settingsAdminContext(t, f.ctx)
	const pkg = "example.com/security/alpha"
	catalog, err := predicatecatalog.New(predicatecatalog.Package{Path: pkg, Types: []reflect.Type{reflect.TypeFor[dynamicPredicateFixture]()}})
	require.NoError(t, err)
	f.transport.Predicates = catalog
	v, err := f.client.Versions().Create(f.ctx, f.report.ID, sdk.CreateVersionInput{AuthoringMode: "dql", AuthoredDQL: "SELECT 1"})
	require.NoError(t, err)
	current, err := f.client.Namespaces().GetSettings(f.ctx, f.report.Namespace)
	require.NoError(t, err)
	key := settings.PredicateException{ComponentID: f.report.ID, VersionNo: v.VersionNo, SourceRevision: v.SourceRevision}
	configure := func(entries ...settings.PredicateException) {
		t.Helper()
		input := sdk.UpdateNamespaceSettingsInput{ETag: current.ETag, Settings: settings.Namespace{Security: &settings.Security{RequireSecurityPredicate: true, PredicatePackages: []string{pkg}, PredicateExceptions: entries}}}
		_, err := f.client.Namespaces().UpdateSettings(f.ctx, f.report.Namespace, input)
		require.True(t, namespaceCode(err, sdk.ErrorForbidden))
		current, err = f.client.Namespaces().UpdateSettings(ctx, f.report.Namespace, input)
		require.NoError(t, err)
		require.Equal(t, entries, current.Settings.Security.PredicateExceptions)
		_, err = f.client.Namespaces().UpdateSettings(ctx, f.report.Namespace, input)
		require.True(t, namespaceCode(err, sdk.ErrorConflict))
	}
	validate := func(rev int64, want bool) {
		t.Helper()
		check, err := f.client.Versions().Validate(f.ctx, f.report.ID, v.VersionNo, rev)
		require.NoError(t, err)
		require.Equal(t, want, check.Valid, string(check.Version.CompileDiagnostics))
		if !want {
			require.Contains(t, string(check.Version.CompileDiagnostics), "namespace_security_predicate_required")
		}
	}
	configure()
	validate(v.SourceRevision, false)
	configure(key)
	validate(v.SourceRevision, true)
	validate(v.SourceRevision, true)
	configure()
	validate(v.SourceRevision, false)
	configure(key)
	edited, err := f.client.Versions().Apply(f.ctx, f.report.ID, v.VersionNo, sdk.EditCommand{Kind: "set_resource_check", ExpectedSourceRevision: v.SourceRevision, Payload: json.RawMessage(`{"resourceCheckEnabled":true}`)})
	require.NoError(t, err)
	require.Greater(t, edited.Version.SourceRevision, v.SourceRevision)
	validate(edited.Version.SourceRevision, false)
}
