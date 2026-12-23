//go:build releasebrowser

package host

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/authz/oauth"
)

// Uses the same real, isolated listener, version sources and policy fixtures
// as TestDirectComponentReleaseMCP. Requires the Studio UI dependencies.
func TestDirectComponentReleaseBrowser(t *testing.T) {
	runWindowReleaseFixture(t, true, &releaseMatrix{direct: true, promoteInBrowser: promoteInBrowser})
}

func promoteInBrowser(ctx context.Context, t *testing.T, address string, m *releaseMatrix) {
	t.Helper()
	var heads []authz.NamedPolicy
	m.heads.Range(func(_, v any) bool {
		doc := v.(authz.Document)
		def, err := authz.Definition(doc)
		require.NoError(t, err)
		heads = append(heads, authz.NamedPolicy{Resource: doc.Resource, Revision: doc.Revision, DisplayName: def.DisplayName, Policies: def.Policies})
		return true
	})
	body, err := json.Marshal(map[string]any{"token": oauth.Bearer(ctx), "address": address, "heads": heads})
	require.NoError(t, err)
	cmd := exec.CommandContext(ctx, "node", "scripts/release-revision-browser.cjs")
	cmd.Dir, err = filepath.Abs("../../ui")
	require.NoError(t, err)
	cmd.Stdin = bytes.NewReader(body)
	log, err := cmd.CombinedOutput()
	t.Logf("release browser %s", log)
	require.NoError(t, err)
}
