package activate

import (
	"context"
	"reflect"

	studioauth "github.com/viant/datly-studio/studio/auth/reader"
	"github.com/viant/scy/auth/jwt"
	xhandler "github.com/viant/xdatly/handler"

	status "github.com/viant/datly-studio/studio/connectors/disable"
	rhandler "github.com/viant/datly/runtime/handler"
	"github.com/viant/datly/runtime/handler/custom"
	"github.com/viant/xdatly"
)

// Activation and disabling share the same verified identity, edit guard,
// redacted DTO, and optimistic writer. The handler chooses the server-owned
// operation; callers cannot set the store writer's operation parameter.
type Input struct {
	Jwt     *jwt.Claims        `parameter:"Jwt,kind=header,in=Authorization,dataType=string,errorCode=401,required=true" codec:"JwtClaim"`
	Auth    *studioauth.Output `parameter:"Auth,kind=component,in=GET:/v1/studio/auth/context,dataType=*studioauth.Output,required=true"`
	Name    string             `parameter:"Name,kind=body,in=name,dataType=string,required=true" json:"name"`
	ETag    int64              `parameter:"ETag,kind=body,in=etag,dataType=int64,required=true" json:"etag"`
	ScopeID *string            `parameter:"ScopeID,kind=body,in=scopeId,dataType=*string" json:"scopeId,omitempty"`
}
type Output = status.Output

type Component struct {
	Contract xdatly.Component[Input, Output] `component:"connector,path=/v1/studio/sdk/connectors.activate,method=POST,connector=studio,handler=NewConnectorActivate" mcp:"[{\"kind\":\"tool\",\"name\":\"studio.sdk.connectors.activate\",\"description\":\"Activate an authorized tested Datly Studio connector at an expected revision\"}]" caseFormat:"lc"`
}

var ConnectorDatly = new(Component)
var ConnectorDatlyLinkedType = reflect.TypeFor[Component]()

func (Component) DatlyHandler(name string) func() (rhandler.TypedHandler, error) {
	if name == "NewConnectorActivate" {
		return custom.Factory(NewConnectorActivate)
	}
	return nil
}

type handler struct{}

func NewConnectorActivate() xhandler.Contract[Input, Output] { return &handler{} }
func (*handler) Exec(ctx context.Context, session xhandler.Session, in *Input, out *Output) error {
	if in == nil {
		return status.Activate(ctx, session, nil, nil, out)
	}
	return status.Activate(ctx, session, &status.Input{Jwt: in.Jwt, Auth: in.Auth, Name: in.Name, ETag: in.ETag}, in.ScopeID, out)
}
