package accesspredicate

import (
	"context"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/runtime/accessprovider"
	"strings"
	"testing"
	"time"
)

type scope struct{ subject, name, permission string }

func (value scope) ConnectorAccessScope() (string, string, string) {
	return value.subject, value.name, value.permission
}

func TestConnectorAccessUsesDeclaredPermissionColumns(t *testing.T) {
	for _, test := range []struct{ permission, column string }{
		{"view", "can_view"}, {"run", "can_run"}, {"edit", "can_edit"},
		{"publish", "can_publish"}, {"dql", "can_use_dql"},
	} {
		criteria, err := (&ConnectorAccess{Input: scope{subject: "alice", name: "main", permission: test.permission}}).Compute(context.Background(), nil)
		if err != nil || !strings.Contains(criteria.Expression, test.column) || len(criteria.Placeholders) != 3 {
			t.Fatalf("%s criteria=%+v err=%v", test.permission, criteria, err)
		}
	}
	if _, err := (&ConnectorAccess{Input: scope{name: "main", permission: "view"}}).Compute(context.Background(), nil); err == nil {
		t.Fatal("empty subject accepted")
	}
}

// Only the existing verified provider can grant administration; mutation and
// unknown permission branches retain the original owner/shared predicates.
func TestAdministratorConnectorReadUseOnly(t *testing.T) {
	t.Setenv("STUDIO_NAMESPACE_ADMIN_ROLE", "DATA_ADMIN")
	provider := &administratorFacts{facts: authz.Facts{Subject: "operator", Issuer: "fixture", Tenant: "fixture", Roles: []string{"DATA_ADMIN"}, ValidUntil: time.Now().Add(time.Minute)}}
	ctx := accessprovider.WithProvider(t.Context(), provider)
	for _, permission := range []string{"view", "run", "edit", "publish", "dql", "unknown"} {
		criteria, err := (&ConnectorAccess{Input: scope{subject: "operator", name: "foreign", permission: permission}}).Compute(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		granted := criteria.Expression == "c.name = ?"
		if granted != (permission == "view" || permission == "run") {
			t.Fatalf("%s: %+v", permission, criteria)
		}
	}
	provider.facts.Subject = "other"
	criteria, err := (&ConnectorAccess{Input: scope{subject: "operator", name: "foreign", permission: "run"}}).Compute(ctx, nil)
	if err != nil || criteria.Expression == "c.name = ?" {
		t.Fatal("provider subject mismatch elevated access", err)
	}
}

type administratorFacts struct{ facts authz.Facts }

func (p *administratorFacts) Resolve(context.Context) (authz.Facts, error) { return p.facts, nil }
