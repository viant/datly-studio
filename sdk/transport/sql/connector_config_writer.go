package sqltransport

import (
	"context"
	"github.com/viant/datly-studio/internal/writercomponent"
	"github.com/viant/datly-studio/sdk"
	stored "github.com/viant/datly-studio/studio/connectors/store_config"
	"github.com/viant/datly/exec"
	"reflect"
)

func (t *Transport) writeConnectorConfig(ctx context.Context, scope string, row *stored.StoredConnector) error {
	in := &stored.Input{}

	if scope != "" {
		principal, ok := sdk.PrincipalFromContext(ctx)
		if !ok {
			return stored.ErrEditDenied
		}
		if err := in.SetLocalTarget(scope, row.Name, principal.Subject, row); err != nil {
			return err
		}
		ctx = exec.WithTransactionIsolation(ctx, exec.IsolationSerializable)
	}
	in.SetConnectors([]*stored.StoredConnector{row})
	_, err := writercomponent.Invoke(ctx, t.DB, reflect.TypeFor[stored.ConnectorComponent](), reflect.TypeFor[stored.Input](), reflect.TypeFor[stored.Output](), stored.ConnectorDatlyResourceNamespace, stored.ConnectorDatlyResources, in)
	return err
}
