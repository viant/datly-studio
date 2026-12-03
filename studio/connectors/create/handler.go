package create

import (
	"context"
	"errors"

	"github.com/viant/datly-studio/internal/writercomponent"
	stored "github.com/viant/datly-studio/studio/connectors/store_insert"
	rhandler "github.com/viant/datly/runtime/handler"
	"github.com/viant/datly/runtime/handler/custom"

	xhandler "github.com/viant/xdatly/handler"
	xresponse "github.com/viant/xdatly/response"
)

func (ConnectorComponent) DatlyHandler(name string) func() (rhandler.TypedHandler, error) {
	if name == "NewConnectorCreate" {
		return custom.Factory(NewConnectorCreate)
	}
	return nil
}

type createHandler struct{}

func NewConnectorCreate() xhandler.Contract[ConnectorCreateInput, ConnectorCreateOutput] {
	return &createHandler{}
}

func (*createHandler) Exec(ctx context.Context, session xhandler.Session, input *ConnectorCreateInput, output *ConnectorCreateOutput) error {
	if err := input.prepare(); err != nil {
		return err
	}
	row := input.Connector
	binding := &stored.StoredConnector{
		Name: row.Name, Driver: row.Driver, DsnTemplate: row.DsnTemplate,
		SecretRef: row.SecretRef, Description: row.Description, OwnerId: row.OwnerId,
		Status: row.Status, OptionsJson: row.OptionsJson, Etag: row.Etag,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		Has: &stored.StoredConnectorHas{
			Name: true, Driver: true, DsnTemplate: true, SecretRef: true, Description: true, OwnerId: true,
			Status: true, OptionsJson: true, Etag: true, CreatedAt: true, UpdatedAt: true,
		},
	}
	db, err := writercomponent.Database(ctx, session)
	if err != nil {
		return err
	}
	err = stored.Insert(ctx, db, binding)
	if err != nil {
		var conflict *xhandler.Conflict
		if errors.As(err, &conflict) {
			return &xresponse.Error{Code: 409, Cause: errors.New("connector already exists")}
		}
		return err
	}
	output.Data = row
	return nil
}
