package store_read

import (
	"context"
	"fmt"
	"reflect"

	"github.com/viant/datly/exec"
	"github.com/viant/datly/spec"
)

// VisibleActive reads an exact namespace through the directory's visibility predicate.
func VisibleActive(ctx context.Context, invoker exec.ComponentInvoker, subject, id string) (*StoredNamespace, error) {
	if invoker == nil {
		return nil, fmt.Errorf("namespace directory is unavailable")
	}
	in := &Input{NamespaceId: id}
	in.SetStatus("active")
	in.SetScoped(true)
	in.SetSubject(subject)
	in.SetPageLimit(2)
	in.SetPageOffset(0)
	in.Has.NamespaceId = true
	target := exec.ComponentTarget{Component: spec.Key{Kind: spec.KindComponent, Scope: reflect.TypeFor[NamespaceComponent]().PkgPath(), Name: "namespace"}, Route: spec.RouteRef{Method: "GET", Path: "/_studio/namespace-store/read"}}
	value, err := invoker.InvokeComponent(ctx, exec.ComponentRequest{Target: target, Input: in})
	if err != nil {
		return nil, err
	}
	page, ok := value.(*Output)
	if !ok || page == nil || len(page.Namespaces) > 1 {
		return nil, fmt.Errorf("unexpected exact namespace directory result %T", value)
	}
	if len(page.Namespaces) == 0 {
		return nil, nil
	}
	row := page.Namespaces[0]
	if row == nil || row.NamespaceId != id {
		return nil, fmt.Errorf("namespace directory returned a mismatched namespace")
	}
	return row, nil
}
