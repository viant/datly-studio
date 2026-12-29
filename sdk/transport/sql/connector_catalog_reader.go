package sqltransport

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/viant/bindly/resource"

	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	"github.com/viant/datly-studio/internal/readercomponent"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly-studio/studio/connectors/accesspredicate"
	stored "github.com/viant/datly-studio/studio/connectors/store_catalog"
	dexec "github.com/viant/datly/exec"
	druntime "github.com/viant/datly/runtime"
	"github.com/viant/datly/runtime/registry"
	dsql "github.com/viant/datly/sql"
)

type connectorCatalogRequest struct {
	ReaderNamespace, ScopeID, Name, Query, Status, OwnerID, Driver string
	// Permission is the owning operation, never a request-supplied grant.
	IncludeScoped bool
	Permission    string
	Limit, Offset int
}

func (t *Transport) readConnectorCatalog(ctx context.Context, request connectorCatalogRequest) (items []*sdk.Connector, err error) {
	resources := resource.New()
	if err := resources.Register(stored.ConnectorDatlyResourceNamespace, stored.ConnectorDatlyResources); err != nil {
		return nil, err
	}
	connector := &dsql.SQLComponent{DB: t.DB}
	if err := connector.RegisterConnector("studio", t.DB); err != nil {
		return nil, err
	}
	types, err := accesspredicate.RuntimeTypes()
	if err != nil {
		return nil, err
	}
	registration, target, err := readercomponent.Compile(reflect.TypeOf(stored.ConnectorComponent{}), "store_catalog",
		reflect.TypeOf(stored.Input{}), reflect.TypeOf(stored.Output{}), resources, connector, types)
	if err != nil {
		return nil, err
	}
	runtime, err := druntime.NewRuntime([]*registry.RegisteredComponent{registration}, druntime.WithResources(resources))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, runtime.Shutdown(context.Background())) }()
	principal, scoped := sdk.PrincipalFromContext(ctx)
	exactGlobal := request.Name != "" && request.ScopeID == "" && request.ReaderNamespace == "" && !request.IncludeScoped
	if scoped && exactGlobal && (request.Permission == "edit" || request.Permission == "view") &&
		namespacevisibility.IsConnectorAdministrator(ctx, principal.Subject) {
		scoped = false
	}
	if scoped && (request.Permission == "view" || request.Permission == "run") && namespacevisibility.IsAdministrator(ctx, principal.Subject) {
		scoped = false
	}

	if request.ReaderNamespace != "" && request.Name != "" {
		var row *stored.StoredConnector
		var err error
		if request.ScopeID != "" {
			row, err = stored.LocalForExplorer(ctx, runtime, principal.Subject, request.ScopeID, request.Name)
		} else {
			row, err = stored.ReaderDefault(ctx, runtime, principal.Subject, scoped, request.ReaderNamespace, request.Name)
		}
		if err != nil || row == nil {
			return nil, err
		}
		return []*sdk.Connector{stored.Describe(row)}, nil
	}
	if request.ScopeID != "" && request.Permission == "edit" {
		row, err := stored.LocalForEdit(ctx, runtime, principal.Subject, request.ScopeID, request.Name)
		if err != nil {
			return nil, err
		}
		return []*sdk.Connector{stored.Describe(row)}, nil
	}
	physicalName := request.Name
	if request.ScopeID != "" {
		physicalName, err = connectorkey.Local(request.ScopeID, request.Name)
		if err != nil {
			return nil, stored.ErrLocalEditDenied
		}
	}
	includeScoped := request.IncludeScoped && request.Permission == "view" && principal.Subject != ""
	search := ""
	if query := strings.TrimSpace(request.Query); query != "" {
		search = "%" + strings.ToLower(query) + "%"
	}
	value, err := runtime.InvokeComponent(ctx, dexec.ComponentRequest{Target: target,
		Input: &stored.Input{ReaderNamespace: request.ReaderNamespace, IncludeScoped: includeScoped, ScopeId: request.ScopeID, ForView: request.Permission == "view" || request.ReaderNamespace != "", Name: physicalName, LogicalName: request.Name, Query: search, Status: request.Status,
			OwnerId: request.OwnerID, Driver: request.Driver, Subject: principal.Subject, Scoped: scoped,
			PageLimit: request.Limit, PageOffset: request.Offset,
			Has: &stored.InputHas{ReaderNamespace: true, IncludeScoped: true, LogicalName: true, ScopeId: true, ForView: true, Name: true, Query: true, Status: true, OwnerId: true,
				Driver: true, Subject: true, Scoped: true, PageLimit: true, PageOffset: true}}})
	if err != nil {
		return nil, err
	}
	output, ok := value.(*stored.Output)
	if !ok || len(output.Connectors) > request.Limit {
		return nil, fmt.Errorf("connector catalog returned %T with unexpected rows", value)
	}
	items = make([]*sdk.Connector, 0, len(output.Connectors))
	for _, row := range output.Connectors {
		if row == nil || (!includeScoped && row.ScopeId != request.ScopeID && (request.ReaderNamespace == "" || row.ScopeId != request.ReaderNamespace)) || request.Name != "" && row.Name != request.Name {
			return nil, errors.New("connector catalog returned a mismatched row")
		}
		item := stored.Describe(row)
		if (includeScoped || request.ReaderNamespace != "") && row.NamespaceName != nil {
			item.NamespaceName = *row.NamespaceName
		}
		items = append(items, item)
	}
	return items, nil
}
