// Package reader supplies a linked handler for the publication integration test.
package reader

import (
	"context"
	"fmt"
	"reflect"

	"github.com/viant/datly/exec"
	rhandler "github.com/viant/datly/runtime/handler"
	"github.com/viant/datly/runtime/handler/custom"
	"github.com/viant/xdatly"
	"github.com/viant/xdatly/handler"
)

type Record struct {
	Id   *int    `json:"Id" sqlx:"id"`
	Name *string `json:"Name" sqlx:"name"`
}
type RecordsOutput struct {
	Records []*Record `parameter:"Records,kind=output,in=view" json:"Records"`
}
type Input struct{}
type Output struct {
	Count int `json:"count"`
}
type Tools struct {
	Read xdatly.Component[Input, Output] `component:"read,path=/count,method=POST,handler=Count" mcp:"[{\"kind\":\"tool\",\"name\":\"fixture.read\"}]"`
}

var Package = reflect.TypeFor[Tools]().PkgPath()

const ReaderTarget handler.ValueKey = "fixture.reader.target"

func (Tools) DatlyHandler(name string) func() (rhandler.TypedHandler, error) {
	if name != "Count" {
		return nil
	}
	return func() (rhandler.TypedHandler, error) {
		return custom.New(handler.ContractFunc[Input, Output](count)), nil
	}
}
func count(ctx context.Context, session handler.Session, _ *Input, out *Output) error {
	target, found, err := session.Binder().Lookup(ctx, ReaderTarget)
	if err != nil {
		return err
	}
	ref, ok := target.(exec.ComponentTarget)
	if !found || !ok {
		return fmt.Errorf("published reader binding is unavailable")
	}
	value, found, err := session.Binder().Lookup(ctx, exec.ComponentInvokerKey)
	if err != nil {
		return err
	}
	invoker, ok := value.(exec.ComponentInvoker)
	if !found || !ok {
		return fmt.Errorf("native component invoker is unavailable")
	}
	value, err = invoker.InvokeComponent(ctx, exec.ComponentRequest{Target: ref})
	if err != nil {
		return err
	}
	rows, ok := value.(*RecordsOutput)
	if !ok {
		return fmt.Errorf("unexpected published output %T", value)
	}
	out.Count = len(rows.Records)
	return nil
}
