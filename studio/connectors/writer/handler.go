package writer

import (
	"context"
	"github.com/viant/datly-studio/internal/writercomponent"
	stored "github.com/viant/datly-studio/studio/connectors/store_patch"
	"github.com/viant/datly/exec"
	rhandler "github.com/viant/datly/runtime/handler"
	"github.com/viant/datly/runtime/handler/custom"
	xhandler "github.com/viant/xdatly/handler"
	"reflect"
)

func (ConnectorComponent) DatlyHandler(name string) func() (rhandler.TypedHandler, error) {
	if name == "NewConnectorPatch" {
		return custom.Factory(NewConnectorPatch)
	}
	return nil
}

type patchHandler struct{}

func NewConnectorPatch() xhandler.Contract[Input, Output] { return &patchHandler{} }
func (*patchHandler) Exec(ctx context.Context, session xhandler.Session, in *Input, out *Output) error {
	if err := in.authorize(); err != nil {
		return err
	}
	db, err := writercomponent.Database(ctx, session)
	if err != nil {
		return err
	}
	names := make([]*stored.LogicalName, 0, len(in.Connectors))
	var deleteNames []string
	for _, row := range in.Connectors {
		name := &stored.LogicalName{}
		if row != nil {
			row.SetScopeId("")
			if row.ShouldDelete && row.Name != nil {
				deleteNames = append(deleteNames, *row.Name)
			}
			name.SetName(row.Name)
		}
		name.SetBinding([]*Connector{row})
		names = append(names, name)
	}
	request := &stored.Input{}
	request.SetNames(names)
	request.SetDeleteNames(deleteNames)
	if len(deleteNames) > 0 {
		ctx = exec.WithTransactionIsolation(ctx, exec.IsolationSerializable)
	}
	_, err = writercomponent.Invoke(ctx, db, reflect.TypeFor[stored.ConnectorComponent](), reflect.TypeFor[stored.Input](), reflect.TypeFor[stored.Output](), stored.ConnectorDatlyResourceNamespace, stored.ConnectorDatlyResources, request)
	if err != nil {
		return err
	}
	out.Data = in.Connectors
	out.Status.Status = "ok"
	return nil
}
