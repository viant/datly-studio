package store_insert

import (
	context "context"
	"errors"
	"fmt"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	xhandler "github.com/viant/xdatly/handler"
	reflect "reflect"
)

var ErrDefaultUnavailable = errors.New("default connector unavailable")

// ReportInsertRules customizes role Input.Reports.
type ReportInsertRules struct {
	Input *Input `bind:"kind=input,required"`
}

func ReportInsertRulesDatlyType() reflect.Type {
	return reflect.TypeOf((*ReportInsertRules)(nil)).Elem()
}

var (
	ReportInsertRulesHooks = new(ReportInsertRules)
	ReportInsertRulesDatly = ReportInsertRulesDatlyType()
)

func (hooks *ReportInsertRules) Init(_ context.Context, entity *StoredReport, _ xhandler.LifecycleContext[StoredReport, xhandler.NoParent, Output]) error {
	if entity == nil || entity.Id == "" || entity.Namespace == "" || entity.Slug == "" ||
		entity.Title == "" || entity.OwnerId == "" || entity.DefaultConnectorName == "" ||
		entity.ComponentScope == "" || entity.ComponentName == "" || entity.Status != "draft" ||
		entity.Etag != 1 || entity.CreatedAt.IsZero() || entity.UpdatedAt.IsZero() {
		return fmt.Errorf("new report requires identity, owner, connector, draft state, timestamps and etag 1")
	}
	if hooks.Input == nil {
		return fmt.Errorf("component creation requires receipt admission")
	}
	covered := false
	for _, id := range hooks.Input.ComponentIds {
		if id == entity.Id {
			covered = true
			break
		}
	}
	if !covered {
		return fmt.Errorf("component creation requires receipt admission for its identity")
	}
	for _, receipt := range hooks.Input.Deletions {
		if receipt != nil && receipt.ComponentId == entity.Id {
			return &xhandler.Conflict{Entity: "component", Field: "id", Reason: "component identity is permanently reserved"}
		}
	}
	if entity.NamespaceId != namespaceaccess.ID(entity.OwnerId, entity.Namespace) {
		return fmt.Errorf("component namespace ownership must match its owner and namespace")
	}
	in := hooks.Input
	if in.BindingNamespace != entity.NamespaceId || in.LogicalDefault == "" || connectorkey.ValidateName(in.LogicalDefault) != nil {
		return ErrDefaultUnavailable
	}
	localKey, _ := connectorkey.Local(entity.NamespaceId, in.LogicalDefault)
	var global, local *DefaultBinding
	for _, b := range in.DefaultBindings {
		if b == nil {
			return ErrDefaultUnavailable
		}
		switch b.Name {
		case in.LogicalDefault:
			global = b
		case localKey:
			local = b
		default:
			return ErrDefaultUnavailable
		}
	}
	selected := local
	if selected == nil {
		selected = global
	}
	if selected == nil || selected.Status != "active" || selected.Etag != in.BindingEtag || selected.Name != entity.DefaultConnectorName {
		return ErrDefaultUnavailable
	}
	// Retain the logical foreign key when a live global row can anchor it.
	if global != nil && global.Status == "active" {
		entity.SetDefaultConnectorName(in.LogicalDefault)
	}
	return nil
}
func (hooks *ReportInsertRules) Validate(ctx context.Context, entity *StoredReport, state xhandler.LifecycleContext[StoredReport, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ReportInsertRules) AfterSequence(ctx context.Context, entity *StoredReport, state xhandler.LifecycleContext[StoredReport, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ReportInsertRules) AfterQueue(ctx context.Context, entity *StoredReport, state xhandler.LifecycleContext[StoredReport, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *ReportInsertRules) Finalize(ctx context.Context, input *Input, output *Output, outcome xhandler.Outcome) error {
	return nil
}
