package host

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/authz/oauth"
	release "github.com/viant/datly-studio/sdk/artifactrelease"
	"github.com/viant/datly-studio/sdk/artifactrelease/nativeruntime"
	releasevalue "github.com/viant/datly-studio/sdk/artifactrelease/value"
	"github.com/viant/forge/backend/artifactcohort"
	contract "github.com/viant/forge/backend/artifactrelease"
	window "github.com/viant/forge/backend/window/contract"
	"github.com/viant/jsonrpc"
	protoclient "github.com/viant/mcp-protocol/client"
	"github.com/viant/mcp-protocol/schema"
	mcpclient "github.com/viant/mcp/client"
)

type releaseEvents struct {
	protoclient.Handler
	count atomic.Int64
}

func (*releaseEvents) Implements(string) bool                           { return false }
func (*releaseEvents) Init(context.Context, *schema.ClientCapabilities) {}
func (r *releaseEvents) OnNotification(_ context.Context, n *jsonrpc.Notification) {
	if n != nil && n.Method == artifactcohort.NotificationListChanged {
		r.count.Add(1)
	}
}

type releaseMatrix struct {
	promoteInBrowser func(context.Context, *testing.T, string, *releaseMatrix)
	lookups          atomic.Int64
	events           releaseEvents
	direct           bool
	reporting        bool
	bounded          bool
	heads            sync.Map
	refs             map[artifactcohort.RootRef]ComponentReference
	pins             map[artifactcohort.RootRef]window.ComponentBinding
	inputs           []contract.PublishInput
}

func TestDirectComponentReleaseMCP(t *testing.T) {
	runWindowReleaseFixture(t, true, &releaseMatrix{direct: true})
}

func TestDirectComponentReleaseScopedRows(t *testing.T) {
	runWindowReleaseFixture(t, true, &releaseMatrix{direct: true, bounded: true})
}

func prepareBoundedRecords(ctx context.Context, t *testing.T, host *Service) {
	t.Helper()
	registerFixtureDriver(t)
	_, err := host.studio.ExecContext(ctx, "UPDATE connectors SET driver=? WHERE name='source'", countedSQLite)
	require.NoError(t, err)
	source, err := sql.Open("sqlite", "file:"+filepath.Join(host.config.RootDir, "source.db"))
	require.NoError(t, err)
	defer source.Close()
	_, err = source.ExecContext(ctx, "INSERT INTO records VALUES(2,'second-project')")
	require.NoError(t, err)
	const dql = `#package('example.com/runtime/read')
#import('studioaccess','github.com/viant/datly-studio/runtime/accesscontext')
#setting($_ = $connector('source'))
#setting($_ = $route('/records','GET'))
#setting($_ = $mcp('records.read','Read records'))
#define($_ = $Auth<*studioaccess.Output>(component/GET:/_studio/access/context/records/project).Required())
#define($_ = $ProjectIDs<[]string,[]int>(param/Auth.Scope.IDs).WithCodec('EntityIDs').Required().WithPredicate(0,'in','t','id'))
#define($_ = $Records<[]*Record>(output/view))
SELECT records.*, type(records,'Record')
FROM (SELECT t.id,t.name FROM records t ${predicate.Builder().CombineAnd($predicate.FilterGroup(0, "AND")).Build("WHERE")} ORDER BY t.id) records`
	_, err = host.studio.ExecContext(ctx, "UPDATE component_versions SET authored_dql=?,generated_dql=? WHERE report_id='records' AND version_no=1", dql, dql)
	require.NoError(t, err)
}

func TestFiveSimultaneousComponentReleases(t *testing.T) {
	runWindowReleaseFixture(t, true, &releaseMatrix{})
}

// Real SDK management publication, one logical window and five distinct
// validated pins of the same DQL reader. Only fixture data is inserted directly.
func (m *releaseMatrix) prepare(ctx context.Context, t *testing.T, host *Service, ref ComponentReference, ownerOnly authz.Document, artifacts map[string]*artifactcohort.Artifact, config *release.ControllerConfig) {
	t.Helper()
	var original string
	require.NoError(t, host.studio.QueryRowContext(ctx, "SELECT authored_dql FROM component_versions WHERE report_id=? AND version_no=1", ref.ID).Scan(&original))

	m.refs = map[artifactcohort.RootRef]ComponentReference{}
	m.pins = map[artifactcohort.RootRef]window.ComponentBinding{}
	for i, name := range []string{"production", "variant-a", "variant-b", "draft", "author"} {
		v := i + 1
		ref.Revision = strconv.Itoa(v)
		if v > 1 {
			src := strings.Replace(original, "SELECT records.*,", "SELECT records.*, cast(records.name AS string),", 1)
			src = strings.Replace(src, "SELECT id,name FROM records", fmt.Sprintf("SELECT id,name || '-v%d' AS name FROM records", v), 1)
			if m.bounded {
				src = strings.Replace(src, "SELECT t.id,t.name FROM records", fmt.Sprintf("SELECT t.id,t.name || '-v%d' AS name FROM records", v), 1)
			}
			require.Contains(t, src, fmt.Sprintf("'-v%d'", v))
			_, err := host.studio.ExecContext(ctx, `INSERT INTO component_versions(report_id,version_no,state,authoring_mode,authored_dql,generated_dql,component_spec_json,spec_format_version,spec_hash,type_manifest_json,compile_status,datly_version,compiler_version,source_revision,created_by,created_at)
   SELECT report_id,?,'published',authoring_mode,?,?,component_spec_json,spec_format_version,?,type_manifest_json,compile_status,datly_version,compiler_version,?,created_by,created_at FROM component_versions WHERE report_id=? AND version_no=1`, v, src, src, fmt.Sprintf("hash-%d", v), v, ref.ID)
			require.NoError(t, err)
			ownerOnly.Resource.Version = ref.Revision
			installPrivateReleaseSourcePolicy(ctx, t, host, ownerOnly)
		}
		mgr, pin, err := host.componentRuntimeWithAuthority(ctx, ref, false)
		require.NoError(t, err)
		require.NoError(t, mgr.Shutdown(ctx))
		a := releaseWindowFixture(t, pin)
		a.Root.Version = uint64(v)
		artifacts[artifactcohort.RootKey(a.Root)] = a
		m.refs[a.Root], m.pins[a.Root] = ref, pin
		resource := authz.Resource{Tenant: "team", Kind: "policy", ID: name, Version: "logical"}
		rule := &authz.Rule{Kind: "role", Value: name}
		if v == 1 {
			rule = &authz.Rule{Kind: "any", Rules: []authz.Rule{{Kind: "role", Value: "reader"}, {Kind: "role", Value: "internal"}}}
		}
		if v == 5 {
			rule = &authz.Rule{Kind: "subject", Value: "owner"}
		}
		use := authz.Policy{Mode: "protected", Rule: rule, Priority: []int{0, 200, 100, 300, 400}[i]}
		m.heads.Store(resource, authz.Document{Resource: resource, Revision: 1, Policies: map[string]authz.Policy{authz.NamedDefinitionAction: {Mode: "definition", Definition: &authz.NamedDefinition{DisplayName: name, Policies: map[string]authz.Policy{"describe": use, "execute": use}}}}})
		m.inputs = append(m.inputs, contract.PublishInput{Namespace: "demo", Name: name, Policies: []authz.NamedReference{{Resource: resource, Revision: 1}}, Roots: []artifactcohort.RootRef{a.Root}})
	}
	if m.direct {
		_, err := host.studio.ExecContext(ctx, `UPDATE component_versions SET namespace_id=? WHERE report_id='records'`, host.config.NamespaceID)
		require.NoError(t, err)
		runtime, err := nativeruntime.New(ctx, host.studio)
		require.NoError(t, err)
		source := release.ComponentSource{Invoker: runtime, NamespaceID: host.config.NamespaceID, Namespace: "demo"}
		candidates, err := source.Candidates(ctx)
		require.NoError(t, err)
		require.Len(t, candidates, 5)
		for _, c := range candidates {
			m.inputs[c.Root.Version-1].Roots = []artifactcohort.RootRef{c.Root}
		}
		configureDirectSource(config, source)
	}
	m.configureHeads(config)
}

func configureDirectSource(config *release.ControllerConfig, source release.ComponentSource) {
	config.Candidates = source.Candidates
	config.ExactCandidate = source.ExactCandidate
	config.Prepare = source.Prepare
	config.RestoreArtifacts = source.Prepare
	config.AvailableRoot = func(ctx context.Context, root artifactcohort.RootRef) error {
		_, err := source.Prepare(ctx, []artifactcohort.RootRef{root})
		return err
	}
	config.ValidateArtifact = func(_ context.Context, a *artifactcohort.Artifact) error { return artifactcohort.ValidateArtifact(a) }
	config.CompileBindings = func(context.Context, contract.Bundle, []*artifactcohort.Artifact) ([]releasevalue.ComponentBinding, error) {
		return nil, nil
	}
}

func (m *releaseMatrix) configureHeads(config *release.ControllerConfig) {
	config.NamedDocuments = func(_ context.Context, refs []authz.NamedReference) ([]authz.Document, error) {
		var result []authz.Document
		for _, r := range refs {
			doc, ok := m.heads.Load(r.Resource)
			if !ok {
				return nil, contract.ErrInvalid
			}
			result = append(result, doc.(authz.Document))
		}
		return result, nil
	}
	config.Fence = func(_ context.Context, deps []authz.NamedDependency) error {
		for _, dep := range deps {
			doc, ok := m.heads.Load(dep.Resource)
			if !ok || doc.(authz.Document).Revision != dep.Revision {
				return contract.ErrConflict
			}
		}
		return nil
	}
}

func (m *releaseMatrix) verify(ctx context.Context, t *testing.T, host *Service, f *stockOAuthFixture, client *mcpclient.Client, replica *artifactcohort.Replica, controller *release.Controller) {
	publish := func(in contract.PublishInput) contract.Result {
		t.Helper()
		raw, err := json.Marshal(in)
		require.NoError(t, err)
		var args map[string]any
		require.NoError(t, json.Unmarshal(raw, &args))
		result, err := client.CallTool(ctx, &schema.CallToolRequestParams{Name: contract.MethodPublish, Arguments: args}, mcpclient.WithNoRetry())
		require.NoError(t, err)
		require.NotNil(t, result)
		require.False(t, result.IsError != nil && *result.IsError, "publish %s: %v", in.Name, result.Content)
		var out contract.Result
		raw, err = json.Marshal(result.StructuredContent)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &out))
		require.NoError(t, out.Validate())
		require.Equal(t, in.Roots, out.Bundle.Roots)
		return out
	}
	if m.direct {
		// Read through the same management boundary as the editor and check
		// that one exact version supplies the author and the immutable root.
		picked, err := client.CallTool(ctx, &schema.CallToolRequestParams{Name: contract.MethodCandidates, Arguments: map[string]any{"namespace": "demo", "uri": "component://demo/records", "version": float64(5)}}, mcpclient.WithNoRetry())
		require.NoError(t, err)
		require.NotNil(t, picked)
		require.False(t, picked.IsError != nil && *picked.IsError)
		encoded, err := json.Marshal(picked.StructuredContent)
		require.NoError(t, err)
		var out contract.CandidatesOutput
		require.NoError(t, json.Unmarshal(encoded, &out))
		require.Len(t, out.Artifacts, 1)
		require.Equal(t, m.inputs[4].Roots[0], out.Artifacts[0].Root)
		require.Equal(t, "owner", out.Artifacts[0].RevisionAuthor)
		require.EqualValues(t, 5, out.Artifacts[0].SourceRevision)
	}
	var initial []contract.Result
	for _, in := range m.inputs {
		out := publish(in)
		require.True(t, out.Activated)
		initial = append(initial, out)
	}
	before := controller.Publisher().Generation()
	changed, err := controller.SyncOnce(ctx)
	require.NoError(t, err)
	require.False(t, changed, "no-op release sync must not emit a list-change notification")
	require.Equal(t, before, controller.Publisher().Generation(), "a no-op reconciliation must retain the publication generation")
	published, err := controller.Publisher().Snapshot()
	require.NoError(t, err)
	// The real MCP notification subscriber reconciles asynchronously. Do not
	// race its in-flight sync with an independent refresh of the same replica.
	require.Eventually(t, func() bool {
		return m.events.count.Load() >= int64(len(m.inputs)) && replica.KnownHash() == published.Hash && replica.PartitionReady(artifactcohort.PartitionKey("demo", "policy")) && replica.PartitionReady(artifactcohort.PartitionKey("demo", m.inputs[0].Roots[0].Kind))
	}, 8*time.Second, 10*time.Millisecond, "the subscriber did not receive all five releases")
	var entities []authz.Entity
	if m.bounded {
		entities = []authz.Entity{{Type: "project", ID: "1"}}
	}
	matrix := []struct {
		subject string
		roles   []string
		want    int
	}{
		{"reader", []string{"reader"}, 1}, {"operator", []string{"internal"}, 1},
		{"dual", []string{"reader", "variant-b", "variant-a"}, 2},
		{"secondary", []string{"reader", "variant-b"}, 3},
		{"tester", []string{"reader", "draft", "variant-a", "variant-b"}, 4},
		{"owner", []string{"reader", "draft", "variant-a", "variant-b"}, 5},
		{"outsider", []string{"other"}, 0},
	}
	if m.reporting {
		_, addr := host.Addresses()
		for _, tc := range matrix {
			t.Run(tc.subject, func(t *testing.T) {
				token := f.token(t, f.private, tc.subject, append(tc.roles, "studio_viewer"), time.Now().Add(5*time.Minute), entities...)
				before := m.lookups.Load()
				verifyReportTools(ctx, t, addr, token, tc.want)
				require.LessOrEqual(t, m.lookups.Load()-before, int64(6))
			})
		}
		return
	}
	for _, tc := range matrix {
		t.Run(tc.subject, func(t *testing.T) {
			token := f.token(t, f.private, tc.subject, append(tc.roles, "studio_viewer"), time.Now().Add(5*time.Minute), entities...)
			caller := context.WithValue(oauth.WithBearer(ctx, token), releaseE2ESessionKey{}, tc.subject)
			if m.direct {
				_, address := host.Addresses()
				before := m.lookups.Load()
				start := time.Now()
				verifyDirectTool(ctx, t, address, token, tc.want)
				elapsed := time.Since(start)
				checks := int64(3)
				if tc.want == 0 {
					checks = 2
				}
				require.Equal(t, checks, m.lookups.Load()-before, "one discovery lookup, one invocation lookup, and a fresh result fence only on success")
				t.Logf("signed tools/list + tools/call v%d elapsed=%s selection lookups=%d", tc.want, elapsed, checks)
			}
			err := replica.Admit(caller)
			if tc.want == 0 {
				require.ErrorIs(t, err, artifactcohort.ErrDenied)
				return
			}
			require.NoError(t, err)
			want := m.inputs[tc.want-1].Roots[0]
			view, err := replica.Open(caller, want.URI)
			require.NoError(t, err)
			require.Equal(t, want, view.Ref())
			if m.direct {
				return
			}
			pin := m.pins[view.Ref()]
			rows, err := host.ExecuteComponentJSON(caller, m.refs[view.Ref()], pin, nil)
			require.NoError(t, err)
			marker := "ready"
			if tc.want != 1 {
				marker += "-v" + strconv.Itoa(tc.want)
			}
			require.Contains(t, string(rows), `"`+marker+`"`)
			for _, other := range m.inputs {
				_, err = controller.AdmitRoot(caller, other.Roots[0])
				if other.Roots[0] == want {
					require.NoError(t, err)
				} else {
					require.Error(t, err, "lower-priority root %s still admitted", other.Name)
				}
			}
		})
	}
	if !m.direct {
		return
	}
	_, address := host.Addresses()
	t.Run("concurrent readers", func(t *testing.T) {
		for _, tc := range matrix {
			t.Run(tc.subject, func(t *testing.T) {
				t.Parallel()
				token := f.token(t, f.private, tc.subject, append(tc.roles, "studio_viewer"), time.Now().Add(5*time.Minute), entities...)
				for j := 0; j < 3; j++ {
					verifyDirectTool(ctx, t, address, token, tc.want)
				}
			})
		}
	})
	dual := f.token(t, f.private, "dual", []string{"reader", "variant-a", "variant-b", "studio_viewer"}, time.Now().Add(5*time.Minute), entities...)
	// A token for the same subject with a revoked role must never inherit an
	// earlier tool decision, even while the underlying generation stays warm.
	revoked := f.token(t, f.private, "dual", []string{"reader", "studio_viewer"}, time.Now().Add(5*time.Minute), entities...)
	verifyDirectTool(ctx, t, address, revoked, 1)
	verifyDirectTool(ctx, t, address, dual, 2)
	if m.bounded {
		_, err := host.prepareComponentVersion(ctx, release.ComponentRevision{NamespaceID: host.config.NamespaceID, ComponentID: "records", Version: 2, SourceRevision: 2, SpecHash: "stale"}, nil)
		require.ErrorIs(t, err, contract.ErrConflict)
		foreign := f.token(t, f.private, "other-namespace", []string{"reader"}, time.Now().Add(time.Minute), entities...)
		verifyDirectTool(ctx, t, address, foreign, 0)
		second := f.token(t, f.private, "dual", []string{"studio_viewer", "reader", "variant-a"}, time.Now().Add(time.Minute), authz.Entity{Type: "project", ID: "2"})
		status, data := (&scopedHost{mcpAddr: address}).callTool(t, second, "records.read", nil)
		require.Equal(t, http.StatusOK, status)
		require.Contains(t, data, `"second-project-v2"`)
		require.NotContains(t, data, "ready")
		verifyDirectTool(ctx, t, address, dual, 2)
		denied := f.token(t, f.private, "no-scope", []string{"studio_viewer", "reader"}, time.Now().Add(time.Minute))
		_, data = (&scopedHost{mcpAddr: address}).callTool(t, denied, "records.read", nil)
		require.NotContains(t, data, "ready")
		require.NotContains(t, data, "second-project")
	}
	host.componentTools.mu.RLock()
	old := host.componentTools.active
	host.componentTools.mu.RUnlock()
	prior := m.inputs[1].Roots[0]
	actor := oauth.WithBearer(ctx, dual)
	hash, err := controller.AdmitRoot(actor, prior)
	require.NoError(t, err)
	// Change only one existing named head. Adopt it through native refresh.
	setPriority := func(index, priority int) {
		key := m.inputs[index].Policies[0].Resource
		raw, ok := m.heads.Load(key)
		require.True(t, ok)
		doc := raw.(authz.Document)
		doc.Revision++
		doc.Policies = maps.Clone(doc.Policies)
		body := doc.Policies[authz.NamedDefinitionAction]
		def := *body.Definition
		def.Policies = maps.Clone(def.Policies)
		execute := def.Policies["execute"]
		execute.Priority = priority
		def.Policies["execute"] = execute
		body.Definition = &def
		doc.Policies[authz.NamedDefinitionAction] = body
		m.heads.Store(key, doc)
		require.NoError(t, controller.RefreshPolicies(ctx, key))
	}
	setPriority(2, 250)
	verifyDirectTool(ctx, t, address, dual, 3)
	require.ErrorIs(t, controller.FenceRoot(actor, prior, hash), contract.ErrConflict)
	host.componentTools.mu.RLock()
	refreshed := host.componentTools.active
	host.componentTools.mu.RUnlock()
	for root, manager := range old.versions {
		require.Same(t, manager, refreshed.versions[root], "a changed policy must not recompile the component")
	}
	setPriority(2, 200)
	_, _, err = controller.SelectRoot(actor, prior.URI)
	require.ErrorIs(t, err, contract.ErrConflict)
	verifyDirectTool(ctx, t, address, revoked, 1)
	setPriority(2, 100)
	verifyDirectTool(ctx, t, address, dual, 2)
	canceled, cancel := context.WithCancel(actor)
	cancel()
	_, _, err = controller.SelectRoot(canceled, prior.URI)
	require.ErrorIs(t, err, context.Canceled)
	// Direct MCP callers cannot publish an ambiguous tie behind the editor.
	conflict := m.inputs[1]
	conflict.ExpectedRevision = initial[1].Channel.Revision
	conflict.Policies = m.inputs[0].Policies
	encoded, err := json.Marshal(conflict)
	require.NoError(t, err)
	var arguments map[string]any
	require.NoError(t, json.Unmarshal(encoded, &arguments))
	blocked, err := client.CallTool(ctx, &schema.CallToolRequestParams{Name: contract.MethodPublish, Arguments: arguments}, mcpclient.WithNoRetry())
	require.NoError(t, err)
	require.NotNil(t, blocked)
	require.True(t, blocked.IsError != nil && *blocked.IsError)
	require.Contains(t, fmt.Sprint(blocked.Content), "release_priority_conflict")
	verifyDirectTool(ctx, t, address, dual, 2)
	// Promote only the tested revision and explicitly empty the draft.
	draft, production := m.inputs[3], m.inputs[0]
	production.ExpectedRevision = initial[0].Channel.Revision
	production.Roots = draft.Roots
	promoted := publish(production)
	require.Equal(t, initial[3].Bundle.Hash, promoted.Bundle.Hash)
	require.Equal(t, initial[0].Channel.Policies, promoted.Channel.Policies)
	draft.ExpectedRevision = initial[3].Channel.Revision
	draft.Inactive = true
	draft.Roots = []artifactcohort.RootRef{}
	inactive := publish(draft)
	require.False(t, inactive.Activated)
	require.Equal(t, contract.StatusInactive, inactive.Status)
	require.Equal(t, initial[3].Channel.Policies, inactive.Channel.Policies)
	// A stale request must never reactivate or overwrite the newer state.
	owner := oauth.WithBearer(ctx, f.token(t, f.private, "owner", []string{"publisher"}, time.Now().Add(5*time.Minute), entities...))
	_, err = controller.Publish(owner, production)
	require.ErrorIs(t, err, contract.ErrConflict)
	listing, err := controller.List(owner, contract.ListInput{Namespace: "demo"})
	require.NoError(t, err)
	require.Len(t, listing.Channels, 5)
	seen := false
	for _, item := range listing.Channels {
		if item.Channel.Key.Name == "draft" {
			seen = true
			require.Equal(t, contract.StatusInactive, item.Status)
			require.Equal(t, inactive.Channel.Policies, item.Channel.Policies)
		}
	}
	require.True(t, seen)
	tester := f.token(t, f.private, "tester", []string{"studio_viewer", "draft"}, time.Now().Add(5*time.Minute), entities...)
	viewer := f.token(t, f.private, "both", []string{"studio_viewer", "draft", "reader"}, time.Now().Add(5*time.Minute), entities...)
	verifyDirectTool(ctx, t, address, tester, 0)
	verifyDirectTool(ctx, t, address, viewer, 4)
	verifyDirectTool(ctx, t, address, dual, 2)
	_, err = controller.Promote(owner, contract.PromoteInput{Namespace: "demo", Name: "production", BundleHash: initial[0].Bundle.Hash, ExpectedRevision: promoted.Channel.Revision})
	require.NoError(t, err)
	verifyDirectTool(ctx, t, address, viewer, 1)
	draft.Inactive = false
	draft.Roots = m.inputs[3].Roots
	draft.ExpectedRevision = inactive.Channel.Revision
	reactivated := publish(draft)
	require.True(t, reactivated.Activated)
	require.Equal(t, initial[3].Bundle.Hash, reactivated.Bundle.Hash)
	verifyDirectTool(ctx, t, address, tester, 4)
	verifyDirectTool(ctx, t, address, viewer, 4)
	var count int
	require.NoError(t, host.studio.QueryRowContext(ctx, "SELECT COUNT(*) FROM component_versions WHERE report_id='records'").Scan(&count))
	require.Equal(t, 5, count)
	// The component-scoped management read uses the same indexed selector,
	// and must not return the contents of unrelated releases.
	info, err := controller.List(owner, contract.ListInput{Namespace: "demo", ComponentID: "records"})
	require.NoError(t, err)
	require.Equal(t, "records", info.ComponentID)
	require.Empty(t, info.Channels)
	require.Len(t, info.ComponentAudiences, 5)
	require.True(t, info.ComponentAudiences[0].Selected)
	require.Equal(t, 400, info.ComponentAudiences[0].Priority)
	require.EqualValues(t, 5, info.ComponentAudiences[0].Version)
	require.NoError(t, controller.Recover(owner))
	require.NoError(t, host.Reload(ctx, 0))
	verifyDirectTool(ctx, t, address, viewer, 4)
	verifyDirectTool(ctx, t, address, dual, 2)
	if m.bounded {
		m.verifyFreshProcess(t, host.config.RootDir)
	}
	if m.promoteInBrowser != nil {
		m.promoteInBrowser(owner, t, address, m)
		verifyDirectTool(ctx, t, address, revoked, 4)
		verifyDirectTool(ctx, t, address, tester, 0)
		verifyDirectTool(ctx, t, address, dual, 2)
		require.NoError(t, host.studio.QueryRowContext(ctx, "SELECT COUNT(*) FROM component_versions WHERE report_id='records'").Scan(&count))
		require.Equal(t, 5, count)
	}
}

func verifyDirectTool(ctx context.Context, t *testing.T, address, token string, want int) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": schema.MethodToolsList, "params": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": schema.LatestProtocolVersion, "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}})
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(ctx, "POST", "http://"+address+"/mcp", bytes.NewReader(payload))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set(schema.HeaderProtocolVersion, schema.LatestProtocolVersion)
	request.Header.Set(schema.HeaderMethod, schema.MethodToolsList)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.NotContains(t, string(body), `"error":`, "an empty catalog is not an authorization or transport error")
	require.Contains(t, string(body), `"tools":`)
	status, data := (&scopedHost{mcpAddr: address}).callTool(t, token, "records.read", nil)
	require.NotContains(t, data, "second-project")
	if want == 0 {
		require.NotContains(t, string(body), "records.read")
		require.NotContains(t, data, "ready")
		require.True(t, status == 403 || strings.Contains(data, `"error":`) || strings.Contains(data, `"isError":true`))
		return
	}
	var discovery struct {
		Tools []schema.Tool `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(decodeHostRPC(t, string(body))["result"], &discovery))
	matches := 0
	for _, tool := range discovery.Tools {
		if tool.Name != "records.read" {
			continue
		}
		matches++
		identity, ok := componentIdentity(tool)
		require.True(t, ok)
		require.Equal(t, "records", identity.ReportID)
		require.EqualValues(t, want, identity.Version)
	}
	require.Equal(t, 1, matches)
	require.Equal(t, http.StatusOK, status)
	marker := "ready"
	if want > 1 {
		marker += "-v" + strconv.Itoa(want)
	}
	var result struct {
		IsError           bool `json:"isError"`
		StructuredContent struct {
			Records []struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
			} `json:"records"`
		} `json:"structuredContent"`
	}
	require.NoError(t, json.Unmarshal(decodeHostRPC(t, data)["result"], &result))
	require.False(t, result.IsError)
	require.Len(t, result.StructuredContent.Records, 1)
	require.Equal(t, 1, result.StructuredContent.Records[0].ID)
	require.Equal(t, marker, result.StructuredContent.Records[0].Name)
}
