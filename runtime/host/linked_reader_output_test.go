package host

import (
	"context"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	studiohost "github.com/viant/datly-studio/studio/host"
	"github.com/viant/datly/application"
	"github.com/viant/datly/exec"
	"github.com/viant/datly/runtime/registry"
	"github.com/viant/datly/spec"
	"github.com/viant/datly/typecatalog"
	x "github.com/viant/x"
)

type linkedRecord struct {
	Id   *int    `json:"Id" sqlx:"id"`
	Name *string `json:"Name" sqlx:"name"`
}
type incompatibleRecordOutput struct {
	Count int `json:"Count"`
}

type linkedRecordsOutput struct {
	Records []*linkedRecord `parameter:"Records,kind=output,in=view" json:"Records"`
}

// Compile the published SQLite reader twice through its ordinary source and
// artifact restore paths. Both generations must return the registered Go type.
func TestManagedReaderLinkedOutput(t *testing.T) {
	ctx := t.Context()
	f, err := newScopedHost(t, map[string]string{"records": unscopedRecordsDQL}, map[string]authz.Policy{"records": {Mode: "public"}})
	require.NoError(t, err)
	s := f.service
	def, err := s.exactDefinition(ctx, "records", 1)
	require.NoError(t, err)
	seed, err := (studiohost.Config{}).RuntimeTypes()
	require.NoError(t, err)
	named := x.NewType(reflect.TypeFor[linkedRecordsOutput]())
	require.NoError(t, seed.Register(typecatalog.TypeOriginPackage, named))
	build := func() (*application.Build, error) { return s.compileDefinitions(ctx, seed, []definition{def}) }
	initial, err := build()
	require.NoError(t, err)
	require.Len(t, initial.Components, 1)
	require.Empty(t, initial.Components[0].OutputType.Name())
	if initial.Shutdown != nil {
		require.NoError(t, initial.Shutdown(ctx))
	}
	id := ReaderIdentity{Owner: def.owner, Namespace: def.namespace, ReportID: def.reportID}
	s.config.ReaderOutputTypes = map[ReaderIdentity]string{id: named.Key()}
	for i := 0; i < 2; i++ {
		manager, err := application.New(seed)
		require.NoError(t, err)
		var child *registry.RegisteredComponent
		err = manager.Reload(ctx, application.Request{Revision: 1, Compile: func(_ context.Context, _ *typecatalog.Catalog) (*application.Build, error) {
			b, err := build()
			if err == nil {
				child = b.Components[0]
			}
			return b, err
		}})
		require.NoError(t, err)
		require.Equal(t, reflect.TypeFor[linkedRecordsOutput](), child.OutputType)
		out, err := manager.InvokeComponent(ctx, exec.ComponentRequest{Target: exec.ComponentTarget{Component: child.Component.Key, Route: spec.RouteRef{Method: "GET", Path: "/records"}}})
		require.NoError(t, err)
		require.IsType(t, (*linkedRecordsOutput)(nil), out)
		require.Len(t, out.(*linkedRecordsOutput).Records, 4)
		require.NoError(t, manager.Shutdown(ctx))
	}
	mismatch := x.NewType(reflect.TypeFor[incompatibleRecordOutput]())
	require.NoError(t, seed.Register(typecatalog.TypeOriginPackage, mismatch))
	s.config.ReaderOutputTypes[id] = mismatch.Key()
	_, err = build()
	require.ErrorContains(t, err, "response schema")
	s.config.ReaderOutputTypes[id] = "fixture/absent.Output"
	_, err = build()
	require.ErrorContains(t, err, "unavailable")
	delete(s.config.ReaderOutputTypes, id)
	id.Owner = "another-owner"
	s.config.ReaderOutputTypes[id] = named.Key()
	other, err := build()
	require.NoError(t, err)
	require.Empty(t, other.Components[0].OutputType.Name())
	if other.Shutdown != nil {
		require.NoError(t, other.Shutdown(ctx))
	}
}
