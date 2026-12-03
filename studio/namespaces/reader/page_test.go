package reader

import (
	"context"
	"encoding/json"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"reflect"
	"testing"
	"time"

	"github.com/viant/authz"
	"github.com/viant/datly-studio/runtime/accessprovider"
	"github.com/viant/scy/auth/jwt"
)

func TestNamespacePageCarriesSettings(t *testing.T) {
	roles := `["analyst"]`
	input := &NamespaceQueryInput{Limit: 25, Offset: 10}
	ctx := context.WithValue(context.Background(), reflect.TypeFor[*NamespaceQueryInput](), input)
	output := &NamespaceQueryOutput{Items: []*NamespaceRecord{{OwnerId: "alice", Name: "forecasting", AllowedRolesJson: &roles}}}
	if err := output.Finalize(ctx); err != nil {
		t.Fatal(err)
	}
	row := output.Items[0]
	if row.NamespaceId != namespaceaccess.ID("alice", "forecasting") || row.Visibility != "private" || !reflect.DeepEqual(row.AllowedRoles, []string{"analyst"}) || output.PageLimit != 25 || output.PageOffset != 10 {
		t.Fatalf("incomplete namespace page: %+v", output)
	}
	payload, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Items []struct {
			Roles []string `json:"allowedRoles"`
		} `json:"items"`
	}
	if err := json.Unmarshal(payload, &wire); err != nil || len(wire.Items) != 1 || !reflect.DeepEqual(wire.Items[0].Roles, []string{"analyst"}) {
		t.Fatalf("namespace roles missing from wire: %s err=%v", payload, err)
	}
	roles = `invalid`
	if err := output.Finalize(ctx); err == nil {
		t.Fatal("malformed assigned roles accepted")
	}
}

type pickerFacts struct{ facts authz.Facts }

func (p pickerFacts) Resolve(context.Context) (authz.Facts, error) { return p.facts, nil }

func TestNamespaceListDistinguishesSettingsFromConnectorCreation(t *testing.T) {
	t.Setenv("STUDIO_NAMESPACE_CREATE_ROLES", "creator")
	t.Setenv("STUDIO_NAMESPACE_ADMIN_ROLE", "admin")
	input := &NamespaceQueryInput{Jwt: &jwt.Claims{}}
	input.Jwt.Subject = "operator"
	grants := `{"manage":["manager"]}`
	for _, tc := range []struct {
		role, status string
		want         bool
	}{
		{"creator", "active", false}, {"manager", "active", true}, {"admin", "active", true}, {"admin", "archived", false},
	} {
		t.Run(tc.role+"-"+tc.status, func(t *testing.T) {
			facts := pickerFacts{authz.Facts{Subject: "operator", Issuer: "fixture", Tenant: "fixture", Roles: []string{tc.role}, ValidUntil: time.Now().Add(time.Minute)}}
			ctx := context.WithValue(accessprovider.WithProvider(t.Context(), facts), reflect.TypeFor[*NamespaceQueryInput](), input)
			row := &NamespaceRecord{NamespaceId: "east", Name: "east", OwnerId: "owner", Status: tc.status, AllowedRolesJson: &grants}
			page := NamespaceQueryOutput{Items: []*NamespaceRecord{row}}
			if err := page.Finalize(ctx); err != nil {
				t.Fatal(err)
			}
			if !row.CanManage || row.CanCreateConnector != tc.want {
				t.Fatalf("canManage=%t canCreateConnector=%t want %t", row.CanManage, row.CanCreateConnector, tc.want)
			}
		})
	}
}
