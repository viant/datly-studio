// Package handlers is a synthetic linked package used only by the local MCP fixture.
package handlers

import (
	"context"
	"github.com/viant/datly/runtime/handler"
	"github.com/viant/datly/runtime/handler/custom"
	"github.com/viant/xdatly"
	xhandler "github.com/viant/xdatly/handler"
	"reflect"
)

type Input struct{}
type Output struct {
	Answer string `parameter:"Answer,kind=output,in=body,dataType=string" json:"answer"`
}
type Tools struct {
	One xdatly.Component[Input, Output] `component:"one,path=/one,method=POST,handler=First" mcp:"[{\"kind\":\"tool\",\"name\":\"fixture.first\",\"description\":\"First custom tool\"}]"`
	Two xdatly.Component[Input, Output] `component:"two,path=/two,method=POST,handler=Second" mcp:"[{\"kind\":\"tool\",\"name\":\"fixture.second\",\"description\":\"Second custom tool\"}]"`
}

var Package = reflect.TypeFor[Tools]().PkgPath()

func (Tools) DatlyHandler(name string) func() (handler.TypedHandler, error) {
	if name != "First" && name != "Second" {
		return nil
	}
	return func() (handler.TypedHandler, error) {
		return custom.New(xhandler.ContractFunc[Input, Output](func(ctx context.Context, _ xhandler.Session, _ *Input, out *Output) error {
			out.Answer = name
			return ctx.Err()
		})), nil
	}
}
