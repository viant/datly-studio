package datatest

import (
	"database/sql"
	"embed"
	"reflect"
	"testing"

	"github.com/viant/bindly/resource"
	authreader "github.com/viant/datly-studio/studio/auth/reader"
	"github.com/viant/datly/bootstrap"
	"github.com/viant/datly/runtime/registry"
	dsql "github.com/viant/datly/sql"
	dtag "github.com/viant/datly/tag"
	xcodec "github.com/viant/xdatly/codec"
)

func AuthRegistration(t testing.TB, db *sql.DB, factory xcodec.Factory, resources *resource.Store) *registry.RegisteredComponent {
	t.Helper()
	return ReaderRegistration(t, db, factory, resources, reflect.TypeFor[authreader.ContextComponent](), reflect.TypeFor[authreader.Input](), reflect.TypeFor[authreader.Output](), authreader.ContextDatlyResourceNamespace, authreader.ContextDatlyResources)
}

func ReaderRegistration(t testing.TB, db *sql.DB, factory xcodec.Factory, resources *resource.Store, holder, input, output reflect.Type, namespace string, files embed.FS) *registry.RegisteredComponent {
	t.Helper()
	field, ok := holder.FieldByName("Contract")
	if !ok {
		t.Fatal("missing auth context contract")
	}
	metadata, present, err := dtag.ParseComponent(field.Tag)
	if err != nil || !present {
		t.Fatal(err)
	}
	component, err := (&bootstrap.RouteSource{HolderType: holder.Name(), FieldName: field.Name, PackagePath: holder.PkgPath(), Tag: metadata}).Resolve(input, output)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := resources.Lookup(namespace); !exists {
		if err = resources.Register(namespace, files); err != nil {
			t.Fatal(err)
		}
	}
	artifact, err := bootstrap.BuildArtifact(bootstrap.ArtifactInput{Component: component, InputType: input, OutputType: output, Resources: resources, Types: StudioAuthorizationTypes(t), CodecFactory: factory})
	if err != nil {
		t.Fatal(err)
	}
	connector := &dsql.SQLComponent{DB: db}
	if err := connector.RegisterConnector("studio", db); err != nil {
		t.Fatal(err)
	}
	execution, err := artifact.ReaderCompilation().NewExecution(bootstrap.ReaderRuntimeConfig{SQL: connector})
	if err != nil {
		t.Fatal(err)
	}
	registered, err := artifact.Registration(registry.RegisteredComponent{Reader: execution})
	if err != nil {
		t.Fatal(err)
	}
	return registered
}
