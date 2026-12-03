package store_insert

import (
	"context"
	"database/sql"
	"github.com/viant/datly-studio/internal/writercomponent"
	"github.com/viant/datly/exec"
	"reflect"
)

func Insert(ctx context.Context, db *sql.DB, row *StoredConnector) error {
	if row.ScopeId != "" {
		ctx = exec.WithTransactionIsolation(ctx, exec.IsolationSerializable)
	}
	_, err := writercomponent.Invoke(ctx, db, reflect.TypeFor[ConnectorComponent](), reflect.TypeFor[Input](), reflect.TypeFor[Output](), ConnectorDatlyResourceNamespace, ConnectorDatlyResources, NewBindingInsert(row))
	return err
}
