package host

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
)

// One component identity, five immutable publication fixtures. Use the actual
// signed MCP listener and published DQL, including its row scope. Publication
// fixture setup is isolated from the client, which never supplies a revision.
func TestFiveRevisionsThroughMCP(t *testing.T) {
	ctx := t.Context()
	source := func(v int) string {
		return strings.Replace(strings.Replace(scopedTasksDQL, "SELECT tasks.*,", "SELECT tasks.*, cast(tasks.name AS string),", 1), "t.name FROM", fmt.Sprintf("t.name || '-v%d' AS name FROM", v), 1)
	}
	host, err := newScopedHost(t, map[string]string{"tasks": source(1)}, nil)
	require.NoError(t, err)
	token := func(subject string, roles ...string) string {
		jwtToken, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
			"iss": scopeTestIssuer, "aud": scopeTestAudience, "sub": subject, "tenant": scopeTestTenant,
			"exp": time.Now().Add(5 * time.Minute).Unix(), "iat": time.Now().Add(-time.Second).Unix(),
			"roles": roles, "allowedEntities": []authz.Entity{{Type: "project", ID: "101"}},
		}).SignedString(host.key)
		require.NoError(t, err)
		return jwtToken
	}
	callers := map[string]string{
		"author": token("owner", "author"), "tester": token("tester", "tester"),
		"reader": token("reader", "reader"), "both": token("both", "reader", "tester"),
		"outside": token("outside", "other"),
	}
	for v := 1; v <= 5; v++ {
		if v > 1 {
			_, err = host.service.studio.ExecContext(ctx, `INSERT INTO component_versions(report_id,version_no,state,authoring_mode,authored_dql,generated_dql,component_spec_json,spec_format_version,spec_hash,type_manifest_json,compile_status,datly_version,compiler_version,source_revision,created_by,created_at)
   SELECT report_id,?,'published',authoring_mode,?,?,component_spec_json,spec_format_version,?,type_manifest_json,compile_status,datly_version,compiler_version,?,created_by,created_at FROM component_versions WHERE report_id='tasks' AND version_no=1`, v, source(v), source(v), fmt.Sprintf("hash-%d", v), v)
			require.NoError(t, err)
		}
		rules := []authz.Rule{{Kind: "subject", Value: "owner"}}
		test := v == 2 || v == 4
		if test {
			rules = append(rules, authz.Rule{Kind: "role", Value: "tester"})
		} else if v != 3 {
			rules = append(rules, authz.Rule{Kind: "role", Value: "reader"})
		}
		policy := authz.Policy{Mode: "protected", Rule: &authz.Rule{Kind: "any", Rules: rules}, EntityType: "project"}
		_, err = host.store.Provision(ctx, authz.Document{Resource: authz.Resource{Kind: "component", ID: "tasks", Version: strconv.Itoa(v), Tenant: scopeTestTenant}, Policies: map[string]authz.Policy{"discover": policy, "describe": policy, "execute": policy}}, "fixture")
		require.NoError(t, err)
		_, err = host.service.studio.ExecContext(ctx, `UPDATE component_publications SET active_version_no=? WHERE report_id='tasks'`, v)
		require.NoError(t, err)
		require.NoError(t, host.service.Reload(ctx, 0))
		for _, name := range []string{"reader", "tester", "both", "outside", "author", "both", "reader"} {
			status, body := host.callTool(t, callers[name], "tasks.list", nil)
			allowed := name == "author" || v != 3 && (name == "both" || test && name == "tester" || !test && name == "reader")
			if !allowed {
				require.NotContains(t, body, "alpha-101")
				require.True(t, status == http.StatusForbidden || strings.Contains(body, `"isError":true`) || strings.Contains(body, `"error":`), "expected rejection of %s on v%d: %d %s", name, v, status, body)
				continue
			}
			require.Equal(t, http.StatusOK, status)
			require.Contains(t, body, fmt.Sprintf("alpha-101-v%d", v), "%s opened wrong revision", name)
			require.NotContains(t, body, "beta-102")
			require.NotContains(t, body, "gamma-103")
		}
	}
}
