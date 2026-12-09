// Package reportcapability invokes the server-only transcribed Datly reader
// shared by SDK capability responses and the SDK authorization boundary.
package reportcapability

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	"reflect"

	"github.com/viant/bindly/resource"
	"github.com/viant/datly-studio/internal/readercomponent"
	stored "github.com/viant/datly-studio/studio/reports/store_capabilities"
	dexec "github.com/viant/datly/exec"
	druntime "github.com/viant/datly/runtime"
	"github.com/viant/datly/runtime/registry"
	dsql "github.com/viant/datly/sql"
)

type Reader struct {
	runtime *druntime.Runtime
	target  dexec.ComponentTarget
}

func New(db *sql.DB) (*Reader, error) {
	if db == nil {
		return nil, fmt.Errorf("report capability database is unavailable")
	}
	resources := resource.New()
	if err := resources.Register(stored.CapabilityDatlyResourceNamespace, stored.CapabilityDatlyResources); err != nil {
		return nil, err
	}
	connector := &dsql.SQLComponent{DB: db}
	if err := connector.RegisterConnector("studio", db); err != nil {
		return nil, err
	}
	registration, target, err := readercomponent.Compile(reflect.TypeOf(stored.CapabilityComponent{}), "store_capabilities",
		reflect.TypeOf(stored.Input{}), reflect.TypeOf(stored.Output{}), resources, connector)
	if err != nil {
		return nil, err
	}
	runtime, err := druntime.NewRuntime([]*registry.RegisteredComponent{registration}, druntime.WithResources(resources))
	if err != nil {
		return nil, err
	}
	return &Reader{runtime: runtime, target: target}, nil
}

func (reader *Reader) Read(ctx context.Context, reportID, subject string) (*stored.ReportCapability, error) {
	if reader == nil || reader.runtime == nil {
		return nil, fmt.Errorf("report capability reader is unavailable")
	}
	input := &stored.Input{ReportId: reportID, Subject: subject,
		Has: &stored.InputHas{ReportId: true, Subject: true}}
	value, err := reader.runtime.InvokeComponent(ctx, dexec.ComponentRequest{Target: reader.target, Input: input})
	if err != nil {
		return nil, err
	}
	output, ok := value.(*stored.Output)
	if !ok {
		return nil, fmt.Errorf("report capability reader returned %T", value)
	}
	if len(output.Capabilities) == 0 {
		return nil, sql.ErrNoRows
	}
	if len(output.Capabilities) != 1 || output.Capabilities[0] == nil || output.Capabilities[0].ReportId != reportID {
		return nil, fmt.Errorf("report capability reader returned an ambiguous or mismatched report")
	}
	row := output.Capabilities[0]
	ApplyNamespaceManager(ctx, subject, row)
	return row, nil
}

// ApplyNamespaceManager applies the stored component namespace's management
// grant to an already identity-checked capability row.
func ApplyNamespaceManager(ctx context.Context, subject string, row *stored.ReportCapability) {
	if namespacevisibility.IsManager(ctx, subject, row.NamespaceRoles) {
		row.CanView, row.CanRun, row.CanEdit, row.CanPublish, row.CanUseDql = true, true, true, true, true
	}
}

func (reader *Reader) Close(ctx context.Context) error {
	if reader == nil || reader.runtime == nil {
		return nil
	}
	return reader.runtime.Shutdown(ctx)
}
