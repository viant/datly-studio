package store_config

import (
	context "context"
	"errors"
	"fmt"
	"github.com/viant/datly-studio/internal/connectorinit"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	xhandler "github.com/viant/xdatly/handler"
	reflect "reflect"
)

// ConnectorConfigRules customizes role Input.Connectors.
type ConnectorConfigRules struct {
	Input *Input `bind:"kind=input,required"`
}

var ErrEditDenied = errors.New("Studio authorization denied")

func ConnectorConfigRulesDatlyType() reflect.Type {
	return reflect.TypeOf((*ConnectorConfigRules)(nil)).Elem()
}

var (
	ConnectorConfigRulesHooks = new(ConnectorConfigRules)
	ConnectorConfigRulesDatly = ConnectorConfigRulesDatlyType()
)

func (hooks *ConnectorConfigRules) Init(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	if entity == nil || entity.Name == "" || entity.Etag == nil || entity.UpdatedAt == nil || state.Original == nil || !state.Original.Available() {
		return fmt.Errorf("connector config requires a complete configuration snapshot and expected etag")
	}
	for _, field := range []string{"Name", "Driver", "DsnTemplate", "SecretRef", "Description", "OptionsJson", "Etag", "UpdatedAt"} {
		if !state.Original.Has(field) {
			return fmt.Errorf("connector config snapshot missing %s", field)
		}
	}
	previous := state.Previous
	recreate := hooks.Input != nil && hooks.Input.Recreate && entity.ScopeId != ""
	if entity.ScopeId != "" && !recreate {
		in := hooks.Input
		if in == nil || in.ScopeId != entity.ScopeId || in.BindingName != entity.Name || len(in.Editors) != 1 || in.Editors[0] == nil {
			return ErrEditDenied
		}
		editor := in.Editors[0]
		if !namespacevisibility.CanManage(ctx, in.Actor, editor.OwnerId, &editor.GrantDocument) {
			return ErrEditDenied
		}
	}
	if previous == nil || (previous.DeletedAt != nil) != recreate {
		return &xhandler.Conflict{Entity: "connector", Field: "name", Reason: "connector is absent or deleted"}
	}
	if previous.Etag == nil || *previous.Etag != *entity.Etag {
		return &xhandler.Conflict{Entity: "connector", Field: "etag", Reason: "expected etag does not match"}
	}
	if recreate {
		entity.SetDeletedAt(nil)
	}
	if recreate || entity.Driver != previous.Driver || stringValue(entity.DsnTemplate) != stringValue(previous.DsnTemplate) ||
		stringValue(entity.SecretRef) != stringValue(previous.SecretRef) || !connectorinit.ConnectionOptionsEqual(entity.OptionsJson, previous.OptionsJson) {
		entity.SetStatus("draft")
		entity.SetLastTestStatus(nil)
		entity.SetLastTestErrorCode(nil)
		entity.SetLastTestedAt(nil)
	}
	next := *entity.Etag + 1
	entity.SetEtag(&next)
	return nil
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
func (hooks *ConnectorConfigRules) Validate(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ConnectorConfigRules) AfterSequence(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ConnectorConfigRules) AfterQueue(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ConnectorConfigRules) Finalize(ctx context.Context, input *Input, output *Output, outcome xhandler.Outcome) error {
	return nil
}
