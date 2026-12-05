package store_status

import (
	"context"
	xhandler "github.com/viant/xdatly/handler"
	"reflect"
)

type DefaultRules struct {
	Input *Input `bind:"kind=input,required"`
}

func DefaultRulesDatlyType() reflect.Type { return reflect.TypeFor[DefaultRules]() }

var DefaultRulesDatly = DefaultRulesDatlyType()

func (hooks *DefaultRules) Init(ctx context.Context, row *StoredDefault, state xhandler.LifecycleContext[StoredDefault, StoredConnector, Output]) error {
	in := hooks.Input
	if in == nil || in.Operation != "delete" || in.ScopeId == "" || row == nil || row.Etag == nil || state.Previous == nil || state.Previous.Etag == nil || *row.Etag != *state.Previous.Etag || state.Previous.DefaultConnectorName != in.PhysicalName {
		return &xhandler.Conflict{Entity: "component", Field: "etag", Reason: "component default changed"}
	}
	next := *row.Etag + 1
	row.SetEtag(&next)
	row.SetDefaultConnectorName(in.BindingName)
	return nil
}
func (hooks *DefaultRules) Validate(ctx context.Context, entity *StoredDefault, state xhandler.LifecycleContext[StoredDefault, StoredConnector, Output]) error {
	return nil
}
func (hooks *DefaultRules) AfterSequence(ctx context.Context, entity *StoredDefault, state xhandler.LifecycleContext[StoredDefault, StoredConnector, Output]) error {
	return nil
}
func (hooks *DefaultRules) AfterQueue(ctx context.Context, entity *StoredDefault, state xhandler.LifecycleContext[StoredDefault, StoredConnector, Output]) error {
	return nil
}
func (hooks *DefaultRules) Finalize(ctx context.Context, input *Input, output *Output, outcome xhandler.Outcome) error {
	return nil
}
