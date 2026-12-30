package authoring

import (
	"context"
	"errors"
	"github.com/viant/datly-studio/internal/handlercontrol"
	studioauth "github.com/viant/datly-studio/studio/auth/reader"
	rhandler "github.com/viant/datly/runtime/handler"
	"github.com/viant/datly/runtime/handler/custom"
	contract "github.com/viant/forge/backend/artifactrelease"
	"github.com/viant/scy/auth/jwt"
	"github.com/viant/xdatly"
	xhandler "github.com/viant/xdatly/handler"
	"reflect"
)

type HandlerInput struct {
	Jwt      *jwt.Claims        `parameter:"Jwt,kind=header,in=Authorization,dataType=string,errorCode=401,required=true" codec:"JwtClaim"`
	Auth     *studioauth.Output `parameter:"Auth,kind=component,in=GET:/v1/studio/auth/context,dataType=*studioauth.Output,required=true"`
	Name     string             `parameter:"Name,kind=body,in=name,dataType=string,required=true" json:"name"`
	Handler  string             `parameter:"Handler,kind=body,in=handler,dataType=string" json:"handler,omitempty"`
	Revision uint64             `parameter:"Revision,kind=body,in=revision,dataType=uint64" json:"revision,omitempty"`
	Expected *uint64            `parameter:"Expected,kind=body,in=expectedRevision,dataType=*uint64" json:"expectedRevision,omitempty"`
}
type HandlerOutput struct {
	Items []handlercontrol.Row `parameter:"Items,kind=output,in=body,dataType=[]handlercontrol.Row" json:"items"`
}
type handlerAction string

func (a handlerAction) Exec(ctx context.Context, session xhandler.Session, input *HandlerInput, out *HandlerOutput) error {
	if input == nil || out == nil {
		return public(400, "namespace required")
	}
	verified, _, ns, _, err := managedNamespace(ctx, session, &Input{Jwt: input.Jwt, Auth: input.Auth, Name: input.Name}, true)
	if err != nil {
		return err
	}
	if ns.Status != "active" || !ns.McpEnabled {
		return public(503, "namespace handler runtime unavailable")
	}
	req := handlercontrol.Request{NamespaceID: ns.NamespaceId, OwnerID: ns.OwnerId, Namespace: ns.Name, Actor: input.Jwt.Subject, Action: string(a), Name: input.Handler, Revision: input.Revision}
	if a != "list" {
		if req.Name == "" || input.Expected == nil || ((a == "activate" || a == "rollback") != (req.Revision > 0)) {
			return public(400, "select a handler and exact release revision with the current channel revision")
		}
		req.Expected = *input.Expected
	}
	out.Items, err = handlercontrol.Manage(verified, req)
	switch {
	case errors.Is(err, contract.ErrConflict):
		return public(409, "handler revision or reader contract changed; refresh the handler list")
	case errors.Is(err, contract.ErrInvalid):
		return public(400, "invalid or unavailable handler revision")
	case errors.Is(err, handlercontrol.ErrUnavailable):
		return public(503, "namespace handler runtime unavailable")
	}
	return err
}

type HandlersListComponent struct {
	Contract xdatly.Component[HandlerInput, HandlerOutput] `component:"handlers_list,path=/v1/studio/sdk/handlers.list,method=POST,connector=studio,handler=NewHandlersList" mcp:"[{\"kind\": \"tool\", \"name\": \"studio.sdk.handlers.list\", \"description\": \"List linked custom handlers and exact reader pins in one managed namespace\"}]" caseFormat:"lc"`
}

var HandlersListLinkedType = reflect.TypeFor[HandlersListComponent]()

func (HandlersListComponent) DatlyHandler(name string) func() (rhandler.TypedHandler, error) {
	if name == "NewHandlersList" {
		return custom.Factory(func() xhandler.Contract[HandlerInput, HandlerOutput] { return handlerAction("list") })
	}
	return nil
}

type HandlersActivateComponent struct {
	Contract xdatly.Component[HandlerInput, HandlerOutput] `component:"handlers_activate,path=/v1/studio/sdk/handlers.activate,method=POST,connector=studio,handler=NewHandlersActivate" mcp:"[{\"kind\": \"tool\", \"name\": \"studio.sdk.handlers.activate\", \"description\": \"Activate an exact linked custom handler revision after verification\"}]" caseFormat:"lc"`
}

var HandlersActivateLinkedType = reflect.TypeFor[HandlersActivateComponent]()

func (HandlersActivateComponent) DatlyHandler(name string) func() (rhandler.TypedHandler, error) {
	if name == "NewHandlersActivate" {
		return custom.Factory(func() xhandler.Contract[HandlerInput, HandlerOutput] { return handlerAction("activate") })
	}
	return nil
}

type HandlersDeactivateComponent struct {
	Contract xdatly.Component[HandlerInput, HandlerOutput] `component:"handlers_deactivate,path=/v1/studio/sdk/handlers.deactivate,method=POST,connector=studio,handler=NewHandlersDeactivate" mcp:"[{\"kind\": \"tool\", \"name\": \"studio.sdk.handlers.deactivate\", \"description\": \"Deactivate one custom handler for new calls without changing published readers\"}]" caseFormat:"lc"`
}

var HandlersDeactivateLinkedType = reflect.TypeFor[HandlersDeactivateComponent]()

func (HandlersDeactivateComponent) DatlyHandler(name string) func() (rhandler.TypedHandler, error) {
	if name == "NewHandlersDeactivate" {
		return custom.Factory(func() xhandler.Contract[HandlerInput, HandlerOutput] { return handlerAction("deactivate") })
	}
	return nil
}

type HandlersRollbackComponent struct {
	Contract xdatly.Component[HandlerInput, HandlerOutput] `component:"handlers_rollback,path=/v1/studio/sdk/handlers.rollback,method=POST,connector=studio,handler=NewHandlersRollback" mcp:"[{\"kind\": \"tool\", \"name\": \"studio.sdk.handlers.rollback\", \"description\": \"Restore a previously activated exact custom handler revision\"}]" caseFormat:"lc"`
}

var HandlersRollbackLinkedType = reflect.TypeFor[HandlersRollbackComponent]()

func (HandlersRollbackComponent) DatlyHandler(name string) func() (rhandler.TypedHandler, error) {
	if name == "NewHandlersRollback" {
		return custom.Factory(func() xhandler.Contract[HandlerInput, HandlerOutput] { return handlerAction("rollback") })
	}
	return nil
}
