package artifactrelease

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"

	versions "github.com/viant/datly-studio/studio/artifact_release/component_versions"
	"github.com/viant/datly/exec"
	"github.com/viant/datly/spec"
	"github.com/viant/forge/backend/artifactcohort"
	contract "github.com/viant/forge/backend/artifactrelease"
	identity "github.com/viant/forge/backend/resource"
)

// ComponentSource is scoped by the trusted release controller. Candidate
// metadata and exact preparation share the same native version graph.
type ComponentSource struct {
	Invoker     exec.ComponentInvoker
	NamespaceID string
	Namespace   string
}

// ComponentRevision is a content pin, never an execution grant. Keep source,
// connector details and the author's identity out of the published payload.
type ComponentRevision struct {
	NamespaceID    string `json:"namespaceId"`
	ComponentID    string `json:"componentId"`
	Version        int    `json:"version"`
	SourceRevision int64  `json:"sourceRevision"`
	SpecHash       string `json:"specHash"`
}

func ComponentURI(namespace, id string) (string, error) {
	uri := identity.ResourceURI{Kind: "component", Namespace: namespace, Name: id}
	if !uri.Valid() || strings.Contains(id, "/") {
		return "", contract.ErrInvalid
	}
	return uri.String(), nil
}

func (s ComponentSource) read(ctx context.Context, ids []string, version int) ([]*versions.ComponentVersion, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.Invoker == nil || s.NamespaceID == "" || s.Namespace == "" {
		return nil, contract.ErrInvalid
	}
	input := &versions.Input{}
	input.SetNamespaceId(s.NamespaceID)
	input.SetNamespace(s.Namespace)
	if len(ids) > 0 {
		input.SetComponentIds(ids)
	}
	if version > 0 {
		input.SetVersionNo(version)
	}
	target := exec.ComponentTarget{Component: spec.Key{Kind: spec.KindComponent, Scope: reflect.TypeFor[versions.VersionsComponent]().PkgPath(), Name: "versions"}, Route: spec.RouteRef{Method: "GET", Path: "/_studio/artifact-release-store/component-versions"}}
	value, err := s.Invoker.InvokeComponent(ctx, exec.ComponentRequest{Target: target, Input: input})
	if err != nil {
		return nil, fmt.Errorf("release component inventory: %w", err)
	}
	out, ok := value.(*versions.Output)
	if !ok || out == nil {
		return nil, contract.ErrInvalid
	}
	return out.Data, nil
}

func (s ComponentSource) build(ctx context.Context, row *versions.ComponentVersion) (*artifactcohort.Artifact, error) {
	if row == nil || row.NamespaceId == nil || *row.NamespaceId != s.NamespaceID || row.Namespace == nil || *row.Namespace != s.Namespace || row.ComponentId == nil || row.VersionNo <= 0 || row.SourceRevision <= 0 || row.SpecHash == nil || *row.SpecHash == "" {
		return nil, contract.ErrInvalid
	}
	uri, err := ComponentURI(s.Namespace, *row.ComponentId)
	if err != nil {
		return nil, err
	}
	ref := artifactcohort.RootRef{URI: uri, Kind: "component", Version: uint64(row.VersionNo)}
	value := ComponentRevision{NamespaceID: s.NamespaceID, ComponentID: *row.ComponentId, Version: row.VersionNo, SourceRevision: row.SourceRevision, SpecHash: *row.SpecHash}
	return (artifactcohort.ArtifactBuilder[ComponentRevision]{}).Build(ctx, ref, value)
}

func (s ComponentSource) Candidates(ctx context.Context) ([]contract.Candidate, error) {
	rows, err := s.read(ctx, nil, 0)
	if err != nil {
		return nil, err
	}
	result := make([]contract.Candidate, 0, len(rows))
	for _, row := range rows {
		artifact, err := s.build(ctx, row)
		if err != nil {
			return nil, err
		}
		c := contract.Candidate{Root: artifact.Root}
		if row.Title != nil {
			c.Title = *row.Title
		}
		result = append(result, c)
	}
	return result, nil
}

// Prepare preserves selection order and exact hashes. A missing or changed
// version invalidates the entire requested batch instead of substituting latest.
func (s ComponentSource) Prepare(ctx context.Context, refs []artifactcohort.RootRef) ([]*artifactcohort.Artifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(refs) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(refs))
	index := make(map[string]int, len(refs))
	for i, ref := range refs {
		uri, err := identity.ParseResourceURI(ref.URI)
		if err != nil || uri.Kind != "component" || ref.Kind != uri.Kind || uri.Namespace != s.Namespace || ref.Version == 0 || ref.Version > math.MaxInt || ref.Hash == "" || strings.Contains(uri.Name, "/") {
			return nil, contract.ErrInvalid
		}
		if _, ok := index[artifactcohort.RootKey(ref)]; ok {
			return nil, contract.ErrConflict
		}
		index[artifactcohort.RootKey(ref)] = i
		ids = append(ids, uri.Name)
	}
	version := 0
	if len(refs) == 1 {
		version = int(refs[0].Version)
	}
	rows, err := s.read(ctx, ids, version)
	if err != nil {
		return nil, err
	}
	result := make([]*artifactcohort.Artifact, len(refs))
	count := 0
	for _, row := range rows {
		artifact, err := s.build(ctx, row)
		if err != nil {
			return nil, err
		}
		i, ok := index[artifactcohort.RootKey(artifact.Root)]
		if !ok {
			continue
		}
		if artifact.Root != refs[i] || result[i] != nil {
			return nil, contract.ErrConflict
		}
		result[i] = artifact
		count++
	}
	if count != len(refs) {
		return nil, artifactcohort.ErrDenied
	}
	return result, nil
}

// ExactCandidate uses the same generated graph as the release inventory, with
// both the namespace and full version key bound by the native reader.
func (s ComponentSource) ExactCandidate(ctx context.Context, uri identity.ResourceURI, version uint64) (contract.Candidate, error) {
	var result contract.Candidate
	if uri.Kind != "component" || uri.Namespace != s.Namespace || version == 0 || version > math.MaxInt || !uri.Valid() || strings.Contains(uri.Name, "/") {
		return result, contract.ErrInvalid
	}
	rows, err := s.read(ctx, []string{uri.Name}, int(version))
	if err != nil {
		return result, err
	}
	if len(rows) == 0 {
		return result, artifactcohort.ErrDenied
	}
	if len(rows) != 1 {
		return result, contract.ErrConflict
	}
	row := rows[0]
	artifact, err := s.build(ctx, row)
	if err != nil {
		return result, err
	}
	if artifact.Root.URI != uri.String() || artifact.Root.Version != version {
		return result, contract.ErrConflict
	}
	result.Root = artifact.Root
	result.SourceRevision = row.SourceRevision
	if row.CreatedBy != nil {
		result.RevisionAuthor = *row.CreatedBy
	}
	if row.Title != nil {
		result.Title = *row.Title
	}
	return result, nil
}
