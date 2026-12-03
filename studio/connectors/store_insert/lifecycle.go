package store_insert

import (
	context "context"
	"errors"
	"fmt"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	xhandler "github.com/viant/xdatly/handler"
	reflect "reflect"
)

// ConnectorInsertRules customizes role Input.Connectors.
type ConnectorInsertRules struct {
	Input *Input `bind:"kind=input,required"`
}

var ErrManagementDenied = errors.New("namespace management denied")

func ConnectorInsertRulesDatlyType() reflect.Type {
	return reflect.TypeOf((*ConnectorInsertRules)(nil)).Elem()
}

var (
	ConnectorInsertRulesHooks = new(ConnectorInsertRules)
	ConnectorInsertRulesDatly = ConnectorInsertRulesDatlyType()
)

func (hooks *ConnectorInsertRules) Init(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, LogicalName, Output]) error {
	if entity != nil && entity.ScopeId != "" {
		in := hooks.Input
		if in == nil || in.ScopeId != entity.ScopeId || len(in.Managers) != 1 || in.Managers[0] == nil {
			return ErrManagementDenied
		}
		ns := in.Managers[0]
		if !namespacevisibility.CanManage(ctx, entity.OwnerId, ns.OwnerId, &ns.GrantDocument) {
			return ErrManagementDenied
		}
	}
	if state.Previous != nil {
		return &xhandler.Conflict{Entity: "connector", Field: "name", Reason: "connector already exists"}
	}
	if entity == nil || entity.Name == "" || entity.Driver == "" || entity.OwnerId == "" ||
		entity.Status != "draft" || entity.Etag != 1 || entity.CreatedAt.IsZero() ||
		entity.UpdatedAt.IsZero() {
		return fmt.Errorf("new connector requires name, driver, owner, draft state, timestamps and etag 1")
	}
	return nil
}
func (hooks *ConnectorInsertRules) Validate(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, LogicalName, Output]) error {
	return nil
}
func (hooks *ConnectorInsertRules) AfterSequence(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, LogicalName, Output]) error {
	return nil
}
func (hooks *ConnectorInsertRules) AfterQueue(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, LogicalName, Output]) error {
	return nil
}
func (hooks *ConnectorInsertRules) Finalize(ctx context.Context, input *Input, output *Output, outcome xhandler.Outcome) error {
	return nil
}
