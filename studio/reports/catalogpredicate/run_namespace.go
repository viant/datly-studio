package catalogpredicate

import (
	"context"
	"strings"

	"github.com/viant/authz/oauth"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	"github.com/viant/xdatly/connector"
	xpredicate "github.com/viant/xdatly/predicate"
)

// RunNamespaceRead checks run access and the selected authoring namespace.
type RunNamespaceRead struct {
	Input         any                `bind:"kind=input,required"`
	NamespaceID   *string            `bind:"kind=header,in=X-Studio-Namespace"`
	Authorization string             `bind:"kind=header,in=Authorization"`
	Connectors    connector.Provider `bind:"kind=connector"`
}

func (p *RunNamespaceRead) Compute(ctx context.Context, _ any) (*xpredicate.Criteria, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	input, ok := p.Input.(interface{ NamespaceRunSubject() string })
	if !ok {
		return nil, forbidden("namespace run scope is unavailable")
	}
	subject := input.NamespaceRunSubject()
	criteria := &xpredicate.Criteria{Expression: `(r.owner_id = ? OR EXISTS (
    SELECT 1 FROM component_acl acl
    WHERE acl.report_id = r.id
      AND acl.subject_type = 'user'
      AND acl.subject_id = ?
      AND acl.can_run = TRUE
  ))`, Placeholders: []any{subject, subject}}
	// The published runtime's unscoped fallback keeps its direct run grants.
	if p.NamespaceID == nil {
		return criteria, nil
	}
	if p.Authorization != "" {
		ctx = oauth.WithBearer(ctx, strings.TrimPrefix(p.Authorization, "Bearer "))
	}
	scope, err := namespacevisibility.ComponentCriteria(ctx, p.Connectors, subject, p.NamespaceID, "r.id")
	if err != nil {
		return nil, err
	}
	criteria, err = namespacevisibility.AddComponentManagers(ctx, p.Connectors, subject, "r.id", criteria, false)
	if err != nil {
		return nil, err
	}
	criteria.Expression = "(" + criteria.Expression + ") AND (" + scope.Expression + ")"
	criteria.Placeholders = append(criteria.Placeholders, scope.Placeholders...)
	return criteria, nil
}
