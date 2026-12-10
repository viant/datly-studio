package store_catalog

import (
	"context"
	"fmt"
	"reflect"

	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	"github.com/viant/datly/exec"
	"github.com/viant/datly/spec"
)

// LocalForExplorer resolves the exact selected local binding. A component grant
// may authorize a reader, while ad hoc SQL and browsing require namespace management.
func LocalForExplorer(ctx context.Context, invoker exec.ComponentInvoker, subject, namespace, name string) (*StoredConnector, error) {
	row, err := ReaderDefault(ctx, invoker, subject, true, namespace, name)
	if err != nil {
		return nil, err
	}
	if row == nil || row.ScopeId != namespace || row.NamespaceOwner == nil ||
		!namespacevisibility.CanManage(ctx, subject, *row.NamespaceOwner, row.NamespaceGrants) {
		return nil, nil
	}
	return row, nil
}

// ReaderDefault resolves one logical name through the reader's namespace and
// applies the catalog's existing connector-use permissions before returning it.
func ReaderDefault(ctx context.Context, invoker exec.ComponentInvoker, subject string, scoped bool, namespace, name string) (*StoredConnector, error) {
	if namespace == "" || name == "" || connectorkey.ValidateName(name) != nil {
		return nil, nil
	}
	in := &Input{}
	in.SetReaderNamespace(namespace)
	in.SetName(name)
	in.SetLogicalName(name)
	in.SetScopeId("")
	in.SetQuery("")
	in.SetStatus("")
	in.SetOwnerId("")
	in.SetDriver("")
	in.SetSubject(subject)
	in.SetScoped(scoped)
	in.SetForView(true)
	in.SetPageLimit(2)
	in.SetPageOffset(0)
	target := exec.ComponentTarget{Component: spec.Key{Kind: spec.KindComponent, Scope: reflect.TypeFor[ConnectorComponent]().PkgPath(), Name: "connector"}, Route: spec.RouteRef{Method: "GET", Path: "/_studio/connector-store/catalog"}}
	value, err := invoker.InvokeComponent(ctx, exec.ComponentRequest{Target: target, Input: in})
	if err != nil {
		return nil, err
	}
	out, ok := value.(*Output)
	if !ok || out == nil || len(out.Connectors) > 1 {
		return nil, fmt.Errorf("unexpected effective connector catalog result %T", value)
	}
	if len(out.Connectors) == 0 {
		return nil, nil
	}
	row := out.Connectors[0]
	if row == nil || row.Name != name || (row.ScopeId != "" && row.ScopeId != namespace) {
		return nil, fmt.Errorf("connector catalog returned a mismatched default")
	}
	if row.ScopeId != "" && subject == "" {
		return nil, nil
	}
	return row, nil
}
