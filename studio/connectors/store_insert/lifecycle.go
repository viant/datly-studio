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
var ErrMissingGlobal = errors.New("a matching global connector is required")

func ConnectorInsertRulesDatlyType() reflect.Type {
	return reflect.TypeOf((*ConnectorInsertRules)(nil)).Elem()
}

var (
	ConnectorInsertRulesHooks = new(ConnectorInsertRules)
	ConnectorInsertRulesDatly = ConnectorInsertRulesDatlyType()
)

func (hooks *ConnectorInsertRules) Init(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	if entity == nil || entity.Name == "" || entity.Driver == "" || entity.OwnerId == "" ||
		entity.Status != "draft" || entity.Etag != 1 || entity.CreatedAt.IsZero() ||
		entity.UpdatedAt.IsZero() {
		return fmt.Errorf("new connector requires name, driver, owner, draft state, timestamps and etag 1")
	}
	in := hooks.Input
	if in == nil {
		return errors.New("connector writer input is required")
	}
	if in.ScopeId != "" {
		if len(in.Managers) != 1 || in.Managers[0] == nil || !namespacevisibility.CanManage(ctx, entity.OwnerId, in.Managers[0].OwnerId, &in.Managers[0].GrantDocument) {
			return ErrManagementDenied
		}
		if len(in.Globals) != 1 || in.Globals[0] == nil || in.Globals[0].Name != in.LogicalName {
			return ErrMissingGlobal
		}
	}
	if len(in.CurrentConnector) > 0 {
		previous := state.Previous
		if previous == nil || in.ScopeId == "" || previous.Name != entity.Name || previous.DeletedAt == nil || previous.Status != "deleted" {
			return &xhandler.Conflict{Entity: "connector", Field: "name", Reason: "connector already exists"}
		}
		entity.SetDeletedAt(nil)
		entity.SetLastTestStatus(nil)
		entity.SetLastTestErrorCode(nil)
		entity.SetLastTestedAt(nil)
		entity.SetEtag(previous.Etag + 1)
	}
	return nil
}
func (hooks *ConnectorInsertRules) Validate(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ConnectorInsertRules) AfterSequence(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ConnectorInsertRules) AfterQueue(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ConnectorInsertRules) Finalize(ctx context.Context, input *Input, output *Output, outcome xhandler.Outcome) error {
	return nil
}
