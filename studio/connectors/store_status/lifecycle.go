package store_status

import (
	context "context"
	"errors"
	"fmt"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	xhandler "github.com/viant/xdatly/handler"
	reflect "reflect"
)

// ConnectorStatusRules customizes role Input.Connectors.
type ConnectorStatusRules struct {
	Input *Input `bind:"kind=input,required"`
}

var ErrProbeRequired = errors.New("connector must pass a connectivity test before activation")

func ConnectorStatusRulesDatlyType() reflect.Type {
	return reflect.TypeOf((*ConnectorStatusRules)(nil)).Elem()
}

var (
	ConnectorStatusRulesHooks = new(ConnectorStatusRules)
	ConnectorStatusRulesDatly = ConnectorStatusRulesDatlyType()
)

func (hooks *ConnectorStatusRules) Init(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	if hooks.Input == nil || entity == nil || entity.Name == "" || entity.UpdatedAt == nil || entity.Etag == nil {
		return fmt.Errorf("connector status requires operation, name, timestamp and expected etag")
	}
	previous := state.Previous
	if previous == nil || previous.DeletedAt != nil {
		return &xhandler.Conflict{Entity: "connector", Field: "name", Reason: "connector is absent or deleted"}
	}
	in := hooks.Input
	if in.ScopeId != "" {
		key, err := connectorkey.Local(in.ScopeId, in.BindingName)
		if err != nil || entity.Name != key || previous.Name != key || in.PhysicalName != key || len(in.Editors) != 1 || in.Editors[0] == nil {
			return ErrEditDenied
		}
		editor := in.Editors[0]
		if !namespacevisibility.CanManage(ctx, in.Actor, editor.OwnerId, &editor.GrantDocument) {
			return ErrEditDenied
		}
	} else if connectorkey.ValidateName(previous.Name) != nil {
		return ErrEditDenied
	}
	if previous.Etag == nil || *previous.Etag != *entity.Etag {
		return &xhandler.Conflict{Entity: "connector", Field: "etag", Reason: "expected etag does not match"}
	}
	switch hooks.Input.Operation {
	case "activate":
		if previous.LastTestStatus == nil || *previous.LastTestStatus != "passed" {
			return ErrProbeRequired
		}
		entity.SetStatus("active")
	case "disable":
		entity.SetStatus("disabled")
	case "delete":
		if in.ScopeId != "" && len(in.BlockedDefaults) > 0 {
			return &xhandler.Conflict{Entity: "connector", Field: "name", Reason: "binding is in use"}
		}
		if entity.DeletedAt == nil {
			return fmt.Errorf("connector deletion timestamp is required")
		}
		if len(in.CurrentDependent) != 0 {
			rows := make([]*StoredDefault, 0, len(in.CurrentDependent))
			for _, current := range in.CurrentDependent {
				if current == nil || current.Etag == nil || current.DefaultConnectorName != in.PhysicalName {
					return fmt.Errorf("invalid stored connector dependency")
				}
				row := &StoredDefault{}
				row.SetId(current.Id)
				row.SetDefaultConnectorName(current.DefaultConnectorName)
				row.SetEtag(current.Etag)
				row.SetUpdatedAt(entity.UpdatedAt)
				rows = append(rows, row)
			}
			entity.SetDependent(rows)
		}
		entity.SetStatus("deleted")
		entity.SetDeletedAt(entity.DeletedAt)
	case "probe":
		if entity.LastTestStatus == nil || (*entity.LastTestStatus != "passed" && *entity.LastTestStatus != "failed") ||
			entity.LastTestedAt == nil || state.Original == nil || !state.Original.Has("LastTestStatus") ||
			!state.Original.Has("LastTestErrorCode") || !state.Original.Has("LastTestedAt") {
			return fmt.Errorf("connector probe requires status, error code and tested timestamp")
		}
		// Keep the public etag unchanged while matching the version read before
		// the probe. A configuration edit during the probe must reject this write.
		return nil
	default:
		return fmt.Errorf("unsupported connector status operation %q", hooks.Input.Operation)
	}
	next := *entity.Etag + 1
	entity.SetEtag(&next)
	return nil
}
func (hooks *ConnectorStatusRules) Validate(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ConnectorStatusRules) AfterSequence(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ConnectorStatusRules) AfterQueue(ctx context.Context, entity *StoredConnector, state xhandler.LifecycleContext[StoredConnector, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ConnectorStatusRules) Finalize(ctx context.Context, input *Input, output *Output, outcome xhandler.Outcome) error {
	return nil
}
