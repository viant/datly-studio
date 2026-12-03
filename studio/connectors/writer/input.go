package writer

import (
	stored "github.com/viant/datly-studio/studio/connectors/store_patch"
	jwt "github.com/viant/scy/auth/jwt"
)

type Connector = stored.Connector
type Input struct {
	Jwt        *jwt.Claims  `parameter:"Jwt,kind=header,in=Authorization,dataType=string,errorCode=401,required=true" codec:"JwtClaim"`
	Connectors []*Connector `parameter:"Connectors,kind=body,in=data,dataType=[]*Connector"`
}
