package writercomponent

import (
	"context"
	"database/sql"
	"fmt"
	rhandler "github.com/viant/datly/runtime/handler"
	xconnector "github.com/viant/xdatly/connector"
	xhandler "github.com/viant/xdatly/handler"
)

func Database(ctx context.Context, session xhandler.Session) (*sql.DB, error) {
	value, _, err := session.Binder().Lookup(ctx, rhandler.ConnectorCapabilityKey)
	if err != nil {
		return nil, err
	}
	provider, ok := value.(xconnector.Provider)
	if !ok {
		return nil, fmt.Errorf("Studio connector capability is unavailable")
	}
	db, err := provider.Connector(ctx, "studio")
	if err != nil {
		return nil, err
	}
	return db, nil
}
