package store_config

import (
	context "context"
	"fmt"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	xhandler "github.com/viant/xdatly/handler"
	reflect "reflect"
)

// ReportConfigRules customizes role Input.Reports.
type ReportConfigRules struct {
	Input *Input `bind:"kind=input,required"`
}

func ReportConfigRulesDatlyType() reflect.Type {
	return reflect.TypeOf((*ReportConfigRules)(nil)).Elem()
}

var (
	ReportConfigRulesHooks = new(ReportConfigRules)
	ReportConfigRulesDatly = ReportConfigRulesDatlyType()
)

func (hooks *ReportConfigRules) Init(_ context.Context, entity *StoredReport, state xhandler.LifecycleContext[StoredReport, xhandler.NoParent, Output]) error {
	if entity == nil || entity.Id == "" || entity.Etag == nil || entity.UpdatedAt == nil || state.Original == nil || !state.Original.Available() {
		return fmt.Errorf("report config requires a complete snapshot and expected etag")
	}
	for _, field := range []string{"Id", "Namespace", "Slug", "Title", "Description", "OwnerId", "Status", "DefaultConnectorName", "ComponentScope", "ComponentName", "CurrentDraftVersion", "Etag", "UpdatedAt"} {
		if !state.Original.Has(field) {
			return fmt.Errorf("report config snapshot missing %s", field)
		}
	}
	previous := state.Previous
	if previous == nil || previous.DeletedAt != nil {
		return &xhandler.Conflict{Entity: "report", Field: "id", Reason: "report is absent or deleted"}
	}
	if previous.Etag == nil || *previous.Etag != *entity.Etag {
		return &xhandler.Conflict{Entity: "report", Field: "etag", Reason: "expected etag does not match"}
	}
	if previous.OwnerId != entity.OwnerId {
		return &xhandler.Conflict{Entity: "report", Field: "owner_id", Reason: "report owner cannot change"}
	}
	if previous.Namespace != entity.Namespace {
		return &xhandler.Conflict{Entity: "report", Field: "namespace", Reason: "component namespace ownership cannot change through configuration"}
	}
	if entity.DefaultConnectorName != previous.DefaultConnectorName && connectorkey.ValidateName(entity.DefaultConnectorName) != nil {
		scope := namespaceaccess.ID(previous.OwnerId, previous.Namespace)
		name := connectorkey.Logical(scope, entity.DefaultConnectorName)
		key, err := connectorkey.Local(scope, name)
		in := hooks.Input
		if err != nil || key != entity.DefaultConnectorName || in == nil || in.ScopedDefault != key || len(in.ActiveBinding) != 1 || in.ActiveBinding[0] == nil || in.ActiveBinding[0].Name != key {
			return &xhandler.Conflict{Entity: "connector", Field: "name", Reason: "default connector unavailable"}
		}
	}
	next := *entity.Etag + 1
	entity.SetEtag(&next)
	return nil
}
func (hooks *ReportConfigRules) Validate(ctx context.Context, entity *StoredReport, state xhandler.LifecycleContext[StoredReport, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ReportConfigRules) AfterSequence(ctx context.Context, entity *StoredReport, state xhandler.LifecycleContext[StoredReport, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ReportConfigRules) AfterQueue(ctx context.Context, entity *StoredReport, state xhandler.LifecycleContext[StoredReport, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ReportConfigRules) Finalize(ctx context.Context, input *Input, output *Output, outcome xhandler.Outcome) error {
	return nil
}
