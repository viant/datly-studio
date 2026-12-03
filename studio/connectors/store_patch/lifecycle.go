package store_patch

import (
	context "context"
	xhandler "github.com/viant/xdatly/handler"
	reflect "reflect"
)

// RemovalGuard customizes role Input.Names.
type RemovalGuard struct {
	Input *Input `bind:"kind=input,required"`
}

func RemovalGuardDatlyType() reflect.Type {
	return reflect.TypeOf((*RemovalGuard)(nil)).Elem()
}

var (
	RemovalGuardHooks = new(RemovalGuard)
	RemovalGuardDatly = RemovalGuardDatlyType()
)

func (hooks *RemovalGuard) Init(ctx context.Context, entity *LogicalName, state xhandler.LifecycleContext[LogicalName, xhandler.NoParent, Output]) error {
	if len(hooks.Input.DeleteNames) > 0 && len(hooks.Input.UsedBindings) > 0 {
		return &xhandler.Conflict{Entity: "connector", Field: "name", Reason: "connector is referenced by a report"}
	}
	return nil
}
func (hooks *RemovalGuard) Validate(ctx context.Context, entity *LogicalName, state xhandler.LifecycleContext[LogicalName, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *RemovalGuard) AfterSequence(ctx context.Context, entity *LogicalName, state xhandler.LifecycleContext[LogicalName, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *RemovalGuard) AfterQueue(ctx context.Context, entity *LogicalName, state xhandler.LifecycleContext[LogicalName, xhandler.NoParent, Output]) error {
	return nil
}
func (hooks *RemovalGuard) Finalize(ctx context.Context, input *Input, output *Output, outcome xhandler.Outcome) error {
	return nil
}
