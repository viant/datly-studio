package writer

import (
	"reflect"

	xdatly "github.com/viant/xdatly"
)

func init() {}

// Component is the generated component scaffold for connector.
type ConnectorComponent struct {
	Contract xdatly.Component[Input, Output] "component:\"connector,path=/v1/studio/connectors,method=PATCH,connector=studio,handler=NewConnectorPatch\" routeName:\"connector\" caseFormat:\"lc\" output:\"{\\\"exclude\\\":[\\\"Data.DsnTemplate\\\",\\\"Data.SecretRef\\\"]}\""
}

// ConnectorDatlyType keeps the public component type linked for blank-import discovery.
func ConnectorDatlyType() reflect.Type { return reflect.TypeOf((*ConnectorComponent)(nil)).Elem() }

// Datly anchors this package's public component contract.
var ConnectorDatly = new(ConnectorComponent)
var ConnectorDatlyLinkedType = ConnectorDatlyType()
