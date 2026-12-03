package writercomponent

import (
	"context"
	"database/sql"
	"embed"
	"reflect"

	"github.com/viant/bindly/resource"

	dexec "github.com/viant/datly/exec"
	druntime "github.com/viant/datly/runtime"
	"github.com/viant/datly/runtime/registry"
	dsql "github.com/viant/datly/sql"
)

func Invoke(ctx context.Context, db *sql.DB, holder, inputType, outputType reflect.Type, namespace string, files embed.FS, input any) (any, error) {
	resources := resource.New()
	if err := resources.Register(namespace, files); err != nil {
		return nil, err
	}
	connector := &dsql.SQLComponent{DB: db}
	if err := connector.RegisterConnector("studio", db); err != nil {
		return nil, err
	}
	registration, target, err := Compile(holder, inputType, outputType, resources, connector, db, nil)
	if err != nil {
		return nil, err
	}
	runtime, err := druntime.NewRuntime([]*registry.RegisteredComponent{registration}, druntime.WithResources(resources))
	if err != nil {
		return nil, err
	}
	defer runtime.Shutdown(context.WithoutCancel(ctx))
	return runtime.InvokeComponent(ctx, dexec.ComponentRequest{Target: target, Input: input})
}
