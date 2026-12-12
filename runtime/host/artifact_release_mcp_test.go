package host

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viant/datly-studio/sdk/artifactrelease"
	"github.com/viant/forge/backend/artifactcohort"
	contract "github.com/viant/forge/backend/artifactrelease"
	"github.com/viant/jsonrpc"
	"github.com/viant/mcp-protocol/schema"
	protoserver "github.com/viant/mcp-protocol/server"
)

type releaseManagerFixture struct {
	listed       string
	promotionErr error
}

var _ artifactrelease.Manager = (*releaseManagerFixture)(nil)

func (f *releaseManagerFixture) List(_ context.Context, in contract.ListInput) (contract.ListOutput, error) {
	f.listed = in.Namespace
	return contract.ListOutput{}, nil
}
func (*releaseManagerFixture) Candidates(context.Context, contract.CandidatesInput) (contract.CandidatesOutput, error) {
	return contract.CandidatesOutput{}, nil
}
func (*releaseManagerFixture) Publish(context.Context, contract.PublishInput) (contract.Result, error) {
	return contract.Result{}, nil
}
func (f *releaseManagerFixture) Promote(context.Context, contract.PromoteInput) (contract.Result, error) {
	return contract.Result{}, f.promotionErr
}
func (*releaseManagerFixture) History(context.Context, contract.HistoryInput) (contract.HistoryOutput, error) {
	return contract.HistoryOutput{}, nil
}

func TestArtifactReleaseToolsAreOptInAndUseTypedDTO(t *testing.T) {
	ctx := context.Background()
	base := protoserver.NewDefaultHandler(nil, nil, nil)
	s := &Service{config: Config{}}
	if err := s.registerReleaseTools(base); err != nil {
		t.Fatal(err)
	}
	if len(base.ListRegisteredTools()) != 0 {
		t.Fatal("release methods advertised without manager")
	}
	manager := &releaseManagerFixture{}
	s.config.ReleaseManagement = manager
	s.config.ArtifactCohorts = NewPublishedArtifactCatalog(artifactcohort.NewPublisher())
	if err := s.registerReleaseTools(base); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range base.ListRegisteredTools() {
		names[tool.Name] = true
	}
	for _, name := range []string{contract.MethodList, contract.MethodCandidates, contract.MethodPublish, contract.MethodPromote, contract.MethodHistory} {
		if !names[name] {
			t.Fatalf("missing %s", name)
		}
	}
	request := &jsonrpc.TypedRequest[*schema.CallToolRequest]{Request: &schema.CallToolRequest{Params: schema.CallToolRequestParams{Name: contract.MethodList, Arguments: map[string]any{"namespace": "demo"}}}}
	result, callErr := base.CallTool(ctx, request)
	if callErr != nil || result == nil || result.IsError == nil || *result.IsError || manager.listed != "demo" {
		t.Fatalf("typed management request not dispatched: %+v %v", result, callErr)
	}
	request.Request.Params.Arguments = map[string]any{"namespace": ""}
	result, callErr = base.CallTool(ctx, request)
	if callErr != nil || result == nil || result.IsError == nil || !*result.IsError || manager.listed != "demo" {
		t.Fatal("invalid namespace reached manager")
	}
	manager.promotionErr = fmt.Errorf("internal detail: %w", &artifactrelease.NamespaceReleaseRequired{Namespace: "demo"})
	request.Request.Params.Name = contract.MethodPromote
	request.Request.Params.Arguments = map[string]any{"namespace": "demo", "name": "standard", "scope": "global", "expectedRevision": 1, "bundleHash": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	result, callErr = base.CallTool(ctx, request)
	require.Nil(t, callErr)
	require.True(t, *result.IsError)
	var wire map[string]any
	require.NoError(t, json.Unmarshal([]byte(result.Content[0].(schema.TextContent).Text), &wire))
	require.Equal(t, artifactrelease.NamespaceReleaseRequiredCode, wire["code"])
	require.Equal(t, float64(409), wire["status"])
	require.Contains(t, wire["message"], `scope="namespace"`)
	require.NotContains(t, wire["message"], "internal detail")
	capabilities := schema.ServerCapabilities{}
	artifactReleaseCapability(&capabilities)
	if capabilities.Extensions[artifactReleaseCapabilityName]["schemaVersion"] != 1 {
		t.Fatal("release capability missing")
	}
}
