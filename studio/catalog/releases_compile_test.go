package catalog

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/bindly/resource"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly/bootstrap"
	datlymcp "github.com/viant/datly/mcp"
	rhandler "github.com/viant/datly/runtime/handler"
	"github.com/viant/datly/runtime/registry"
	dtag "github.com/viant/datly/tag"
)

func TestNativeReleaseComponentsCompileWithVerifiedBodyDTO(t *testing.T) {
	jwt := datatest.NewJWTFixture(t)
	resources := resource.New()
	db := datatest.OpenSQLite(t, "release_scope_schema", "studio")
	authEntry := datatest.AuthRegistration(t, db, jwt.Factory, resources)
	for _, item := range []struct {
		holder, input, output reflect.Type
		handler               func() (rhandler.TypedHandler, error)
	}{
		{reflect.TypeFor[ReleaseListComponent](), reflect.TypeFor[ReleaseListInput](), reflect.TypeFor[ReleaseListOutput](), (ReleaseListComponent{}).DatlyHandler("NewReleaseList")},
		{reflect.TypeFor[ReleaseCandidatesComponent](), reflect.TypeFor[ReleaseCandidatesInput](), reflect.TypeFor[ReleaseCandidatesOutput](), (ReleaseCandidatesComponent{}).DatlyHandler("NewReleaseCandidates")},
		{reflect.TypeFor[ReleasePublishComponent](), reflect.TypeFor[ReleasePublishInput](), reflect.TypeFor[ReleaseResultOutput](), (ReleasePublishComponent{}).DatlyHandler("NewReleasePublish")},
		{reflect.TypeFor[ReleasePromoteComponent](), reflect.TypeFor[ReleasePromoteInput](), reflect.TypeFor[ReleaseResultOutput](), (ReleasePromoteComponent{}).DatlyHandler("NewReleasePromote")},
		{reflect.TypeFor[ReleaseHistoryComponent](), reflect.TypeFor[ReleaseHistoryInput](), reflect.TypeFor[ReleaseHistoryOutput](), (ReleaseHistoryComponent{}).DatlyHandler("NewReleaseHistory")},
	} {
		field, ok := item.holder.FieldByName("Contract")
		if !ok || item.handler == nil {
			t.Fatal("release component handler missing")
		}
		metadata, present, err := dtag.ParseComponent(field.Tag)
		if err != nil || !present {
			t.Fatalf("component metadata: %v", err)
		}
		component, err := (&bootstrap.RouteSource{HolderType: item.holder.Name(), FieldName: field.Name, PackageName: item.holder.Name(), PackagePath: item.holder.PkgPath(), Tag: metadata}).Resolve(item.input, item.output)
		if err != nil {
			t.Fatal(err)
		}
		handler, err := item.handler()
		if err != nil {
			t.Fatal(err)
		}
		artifact, err := bootstrap.BuildArtifact(bootstrap.ArtifactInput{Component: component, InputType: item.input, OutputType: item.output, Resources: resources, Types: datatest.StudioAuthorizationTypes(t), CodecFactory: jwt.Factory, Handler: handler, HandlerOwnedOutput: true})
		if err != nil {
			t.Fatalf("%s release DTO compile: %v", item.holder.Name(), err)
		}
		entry, err := artifact.Registration(registry.RegisteredComponent{})
		require.NoError(t, err)
		service, err := datlymcp.New(datlymcp.Config{Components: []*registry.RegisteredComponent{authEntry, entry}, Invoker: nativeSyncDirectory{}})
		require.NoError(t, err)
		method := "releases/" + strings.TrimPrefix(component.Key.Name, "release_")
		tool, ok := service.Catalog().Tool(method)
		require.True(t, ok, method)
		inputSchema := tool.Metadata().InputSchema
		require.Contains(t, inputSchema.Properties, "scope", method)
		require.NotContains(t, inputSchema.Required, "scope", method)
		if method == "releases/history" || method == "releases/promote" {
			require.Contains(t, inputSchema.Properties, "sourceNamespace", method)
			require.NotContains(t, inputSchema.Required, "sourceNamespace", method)
		}
	}
}
