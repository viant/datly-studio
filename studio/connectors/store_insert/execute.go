package store_insert

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"

	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/writercomponent"
	"github.com/viant/datly/exec"
)

var ErrInvalidKey = errors.New("invalid connector key")

func Insert(ctx context.Context, db *sql.DB, scope *string, row *StoredConnector) error {
	input := &Input{}
	input.SetLogicalName(row.Name)
	input.SetScopeId("")
	if scope != nil {
		key, err := connectorkey.Local(*scope, row.Name)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidKey, err)
		}
		input.SetScopeId(*scope)
		row.SetName(key)
		ctx = exec.WithTransactionIsolation(ctx, exec.IsolationSerializable)
	}
	input.SetPhysicalName(row.Name)
	input.SetConnectors([]*StoredConnector{row})
	_, err := writercomponent.Invoke(ctx, db, reflect.TypeFor[ConnectorComponent](), reflect.TypeFor[Input](), reflect.TypeFor[Output](), ConnectorDatlyResourceNamespace, ConnectorDatlyResources, input)
	return err
}
