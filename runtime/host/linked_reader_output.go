package host

import (
	"fmt"
	"reflect"

	"github.com/viant/datly/runtime/output"
)

// Compare the native transport schemas before a linked output can become active.
func validateLinkedReaderOutput(dynamic, linked reflect.Type) error {
	schema := func(typ reflect.Type) (map[string]any, error) {
		plan, err := (output.Compiler{}).Compile(output.CompileInput{Type: typ})
		if err != nil {
			return nil, err
		}
		return plan.JSONSchema()
	}
	dynamicSchema, err := schema(dynamic)
	if err != nil {
		return err
	}
	linkedSchema, err := schema(linked)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(dynamicSchema, linkedSchema) {
		return fmt.Errorf("linked output %s changes the managed reader's response schema", linked)
	}
	return nil
}
