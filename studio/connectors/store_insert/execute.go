package store_insert

import (
	"context"
	"database/sql"
	"github.com/viant/datly-studio/internal/writercomponent"
	"reflect"
)

func Insert(ctx context.Context, db *sql.DB, row *StoredConnector) error {
	_, err := writercomponent.Invoke(ctx, db, reflect.TypeFor[ConnectorComponent](), reflect.TypeFor[Input](), reflect.TypeFor[Output](), ConnectorDatlyResourceNamespace, ConnectorDatlyResources, NewBindingInsert(row))
	return err
}
