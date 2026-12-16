// Package reportcapability invokes the server-only transcribed Datly reader
// shared by SDK capability responses and the SDK authorization boundary.
package reportcapability

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"

	"github.com/viant/authz/oauth"
	"github.com/viant/bindly/resource"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	"github.com/viant/datly-studio/internal/readercomponent"
	stored "github.com/viant/datly-studio/studio/reports/store_capabilities"
	dexec "github.com/viant/datly/exec"
	druntime "github.com/viant/datly/runtime"
	"github.com/viant/datly/runtime/registry"
	"github.com/viant/datly/spec"
	dsql "github.com/viant/datly/sql"
	xhandler "github.com/viant/xdatly/handler"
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
	row, err := read(ctx, reader.runtime, reader.target, reportID, subject, "")
	if err != nil {
		return nil, err
	}
	applyNamespaceManager(ctx, subject, row)
	return row, nil
}

// ReadAuthoring uses the private capability reader within an existing Datly invocation.
func ReadAuthoring(ctx context.Context, session xhandler.Session, invoker dexec.ComponentInvoker, reportID, subject, owner string) (*stored.ReportCapability, error) {
	row, err := read(ctx, invoker, dexec.ComponentTarget{
		Component: spec.Key{Kind: spec.KindComponent, Scope: reflect.TypeFor[stored.CapabilityComponent]().PkgPath(), Name: "capability"},
		Route:     spec.RouteRef{Method: "GET", Path: "/_studio/report-capabilities"},
	}, reportID, subject, owner)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("report capability reader returned no matching report: %w", err)
		}
		return nil, err
	}
	if row.NamespaceRoles == nil || row.OwnerId == subject {
		return row, nil
	}
	if oauth.Bearer(ctx) == "" {
		var header struct {
			Authorization string `bind:"kind=header,in=Authorization"`
		}
		if err := session.Binder().Bind(ctx, &header); err != nil {
			return nil, err
		}
		ctx = oauth.WithBearer(ctx, strings.TrimPrefix(header.Authorization, "Bearer "))
	}
	applyNamespaceManager(ctx, subject, row)
	return row, nil
}

func read(ctx context.Context, invoker dexec.ComponentInvoker, target dexec.ComponentTarget, reportID, subject, owner string) (*stored.ReportCapability, error) {
	input := &stored.Input{}
	input.SetReportId(reportID)
	input.SetSubject(subject)
	value, err := invoker.InvokeComponent(ctx, dexec.ComponentRequest{Target: target, Input: input})
	if err != nil {
		return nil, err
	}
	output, ok := value.(*stored.Output)
	if !ok || output == nil {
		return nil, fmt.Errorf("report capability reader returned %T", value)
	}
	if len(output.Capabilities) == 0 {
		return nil, sql.ErrNoRows
	}
	if len(output.Capabilities) != 1 || output.Capabilities[0] == nil || output.Capabilities[0].ReportId != reportID ||
		(owner != "" && output.Capabilities[0].OwnerId != owner) {
		return nil, fmt.Errorf("report capability reader returned an ambiguous or mismatched report")
	}
	row := *output.Capabilities[0]
	return &row, nil
}

// applyNamespaceManager applies the stored component namespace's management
// grant to an already identity-checked capability row.
func applyNamespaceManager(ctx context.Context, subject string, row *stored.ReportCapability) {
	// The capability reader joins only active namespaces. A missing join
	// cannot supply authoring rights, even to an administrator.
	if row.NamespaceRoles == nil || row.OwnerId == subject {
		return
	}
	if namespacevisibility.IsManager(ctx, subject, row.NamespaceRoles) {
		row.CanRun, row.CanPublish = true, true
	} else if !namespacevisibility.IsAdministrator(ctx, subject) {
		return
	}
	row.CanView, row.CanEdit, row.CanUseDql = true, true, true
}

func (reader *Reader) Close(ctx context.Context) error {
	if reader == nil || reader.runtime == nil {
		return nil
	}
	return reader.runtime.Shutdown(ctx)
}
