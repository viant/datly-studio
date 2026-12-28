package namespacemcp

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"time"

	"github.com/viant/bindly/resource"
	"github.com/viant/datly-studio/internal/readercomponent"
	heads "github.com/viant/datly-studio/studio/namespaces/store_asset_heads"
	dexec "github.com/viant/datly/exec"
	druntime "github.com/viant/datly/runtime"
	"github.com/viant/datly/runtime/registry"
	dsql "github.com/viant/datly/sql"
)

// AssetHeads describes a single namespace generation. Maps are immutable once
// installed. Keys identify immutable publications, including version rollback.
type AssetHeads struct {
	ETag       int64
	UpdatedAt  time.Time
	Skills     map[string]int
	Components map[string]ComponentHead
}
type ComponentHead struct {
	Version        int
	SourceRevision int64
}

func (a AssetHeads) Matches(b AssetHeads) bool {
	return a.ETag == b.ETag && a.UpdatedAt.Equal(b.UpdatedAt) && maps.Equal(a.Skills, b.Skills) && maps.Equal(a.Components, b.Components)
}

// NewReconciler prepares the private publication reader once per namespace
// group. The endpoint reconciler owns scheduling and serializes all passes.
func NewReconciler(manager *Manager, definitions SQLDefinitions, index *DefinitionIndex, interval time.Duration) (*Reconciler, error) {
	if manager == nil || definitions.DB == nil || interval < 0 {
		return nil, fmt.Errorf("invalid namespace asset reconciliation configuration")
	}
	if interval == 0 {
		interval = 5 * time.Minute
	}
	resources := resource.New()
	if err := resources.Register(heads.HeadsDatlyResourceNamespace, heads.HeadsDatlyResources); err != nil {
		return nil, err
	}
	connector := &dsql.SQLComponent{DB: definitions.DB}
	if err := connector.RegisterConnector("studio", definitions.DB); err != nil {
		return nil, err
	}
	registration, target, err := readercomponent.Compile(reflect.TypeFor[heads.HeadsComponent](), "store_asset_heads", reflect.TypeFor[heads.Input](), reflect.TypeFor[heads.Output](), resources, connector)
	if err != nil {
		return nil, err
	}
	runtime, err := druntime.NewRuntime([]*registry.RegisteredComponent{registration}, druntime.WithResources(resources))
	if err != nil {
		return nil, err
	}
	return &Reconciler{Manager: manager, Definitions: definitions, Index: index, assetInterval: interval, assetRuntime: runtime, assetTarget: target}, nil
}

func (r *Reconciler) Close(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.assetRuntime == nil {
		return nil
	}
	runtime := r.assetRuntime
	r.assetRuntime = nil
	return runtime.Shutdown(ctx)
}

// Only already-running listeners need comparison. New listeners load their
// own committed heads. A present namespace with no children withdraws its assets.
func (r *Reconciler) publishedAssetHeads(ctx context.Context, ids []string) (map[string]AssetHeads, error) {
	result := make(map[string]AssetHeads, len(ids))

	const batch = 500
	for start := 0; start < len(ids); start += batch {
		input := &heads.Input{}
		input.SetNamespaceIds(ids[start:min(start+batch, len(ids))])
		value, err := r.assetRuntime.InvokeComponent(ctx, dexec.ComponentRequest{Target: r.assetTarget, Input: input})
		if err != nil {
			return nil, fmt.Errorf("read published namespace asset revisions: %w", err)
		}
		output, ok := value.(*heads.Output)
		if !ok || output == nil {
			return nil, fmt.Errorf("namespace asset revision reader returned %T", value)
		}
		for _, row := range output.Data {
			if row == nil || row.NamespaceId == "" {
				return nil, fmt.Errorf("invalid namespace publication identity")
			}
			if _, exists := result[row.NamespaceId]; exists {
				return nil, fmt.Errorf("duplicate namespace publication identity")
			}
			state := AssetHeads{ETag: row.Etag, UpdatedAt: row.UpdatedAt, Skills: make(map[string]int, len(row.Skills)), Components: make(map[string]ComponentHead, len(row.Components))}
			for _, skill := range row.Skills {
				if skill == nil || skill.NamespaceId != row.NamespaceId || skill.SkillId == "" || skill.PublishedRevision <= 0 || state.Skills[skill.SkillId] != 0 {
					return nil, fmt.Errorf("invalid namespace skill publication")
				}
				state.Skills[skill.SkillId] = skill.PublishedRevision
			}
			for _, component := range row.Components {
				if component == nil || component.ReportId == "" || component.VersionNo <= 0 || state.Components[component.ReportId].Version != 0 {
					return nil, fmt.Errorf("invalid namespace component publication")
				}
				if row.OwnerId == nil || row.Name == nil || component.OwnerId == nil || component.Namespace == nil || *row.OwnerId != *component.OwnerId || *row.Name != *component.Namespace {
					return nil, fmt.Errorf("mismatched component publication owner")
				}
				state.Components[component.ReportId] = ComponentHead{Version: component.VersionNo, SourceRevision: component.SourceRevision}
			}
			result[row.NamespaceId] = state
		}
	}
	return result, nil
}
