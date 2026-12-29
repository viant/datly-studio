// Package accesspredicate owns the server-only connector authorization scope.
package accesspredicate

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/viant/datly-studio/internal/namespacevisibility"
	"github.com/viant/datly-studio/studio/predicatecatalog"
	"github.com/viant/datly/typecatalog"
	"github.com/viant/xdatly/connector"
	xpredicate "github.com/viant/xdatly/predicate"
	xresponse "github.com/viant/xdatly/response"
)

type ConnectorAccess struct {
	Input      any                `bind:"kind=input,required"`
	Connectors connector.Provider `bind:"kind=connector"`
}

func RuntimeTypes() (*typecatalog.Catalog, error) {
	handler := reflect.TypeFor[ConnectorAccess]()
	catalog, err := predicatecatalog.New(predicatecatalog.Package{Path: handler.PkgPath(), Types: []reflect.Type{handler}})
	if err != nil {
		return nil, err
	}
	return catalog.RuntimeTypes()
}

func (p *ConnectorAccess) Compute(ctx context.Context, _ any) (*xpredicate.Criteria, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if input, ok := p.Input.(interface {
		ConnectorNamespaceGrant() (subject, namespace string, catalog, includeScoped bool)
	}); ok {
		subject, namespace, catalog, includeScoped := input.ConnectorNamespaceGrant()
		if subject == "" || (namespace == "" && !catalog) {
			return &xpredicate.Criteria{Expression: "1=0"}, nil
		}
		if catalog && !includeScoped {
			return &xpredicate.Criteria{Expression: "c.scope_id = ''"}, nil
		}
		return NamespaceGrant(ctx, p.Connectors, subject, namespace, "c.scope_id")
	}
	input, ok := p.Input.(interface {
		ConnectorAccessScope() (string, string, string)
	})
	if !ok {
		return nil, forbidden("connector access scope is unavailable")
	}
	subject, name, permission := input.ConnectorAccessScope()
	subject, name = strings.TrimSpace(subject), strings.TrimSpace(name)
	if subject == "" || name == "" {
		return nil, forbidden("connector access identity is required")
	}
	permission = strings.TrimSpace(permission)
	if ((permission == "view" || permission == "run") && namespacevisibility.IsAdministrator(ctx, subject)) ||
		((permission == "manage" || permission == "view") && namespacevisibility.IsConnectorAdministrator(ctx, subject)) {
		return &xpredicate.Criteria{Expression: "c.name = ?", Placeholders: []any{name}}, nil
	}
	column := "can_view"
	switch permission {
	case "run":
		column = "can_run"
	case "edit", "manage":
		column = "can_edit"
	case "publish":
		column = "can_publish"
	case "dql":
		column = "can_use_dql"
	}
	return &xpredicate.Criteria{Expression: `c.name = ? AND (c.owner_id = ? OR EXISTS (
SELECT 1 FROM components r JOIN component_acl acl ON acl.report_id = r.id
WHERE r.default_connector_name = c.name AND r.deleted_at IS NULL
  AND acl.subject_type = 'user' AND acl.subject_id = ? AND acl.` + column + ` = TRUE))`,
		Placeholders: []any{name, subject, subject}}, nil
}

// NamespaceGrant uses the existing namespace management policy. A catalog
// request can also show global metadata. An effective request checks one
// server-selected namespace after the reader has resolved connector inheritance.
func NamespaceGrant(ctx context.Context, connectors connector.Provider, subject, namespace, scopeColumn string) (*xpredicate.Criteria, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	managed, err := namespacevisibility.ManagementCriteria(ctx, connectors, subject, "n")
	if err != nil {
		return nil, err
	}
	match := "n.namespace_id = " + scopeColumn
	if namespace != "" {
		match = "n.namespace_id = ?"
		managed.Placeholders = append([]any{namespace}, managed.Placeholders...)
	}
	managed.Expression = "EXISTS (SELECT 1 FROM namespaces n WHERE " + match +
		" AND n.deleted_at IS NULL AND n.status='active' AND " + managed.Expression + ")"
	if namespace == "" {
		managed.Expression = "(" + scopeColumn + " = '' OR " + managed.Expression + ")"
	}
	return managed, nil
}

func forbidden(message string) error { return &xresponse.Error{Code: 403, Cause: errors.New(message)} }
