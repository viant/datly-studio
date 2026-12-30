package managementcatalog

import (
	"bytes"
	"encoding/json"
	"testing"

	ds "github.com/viant/forge/backend/datasource/contract"
	"github.com/viant/forge/backend/types"
)

func TestNamespaceWindowPortableContract(t *testing.T) {
	for _, namespace := range []string{"dstudio", "operations"} {
		t.Run(namespace, func(t *testing.T) {
			config := Config{Namespace: namespace, ProviderIdentity: "studio-provider", MCPService: "configured-management"}
			definitions, err := NamespaceWindow(config)
			if err != nil {
				t.Fatal(err)
			}
			byURI := map[string]Definition{}
			for _, definition := range definitions {
				byURI[definition.URI] = definition
			}
			// Includes two component deletion bindings, two catalog deletion
			// datasources, the workbench version-deletion datasource, and three
			// warmup-schedule datasources (get, save, delete), plus the two
			// namespace picker datasources used during connector creation.
			// Five access reads and four revision operations augment 279 definitions.
			// Reader exceptions add three SDK bindings and two local option lists.
			// Four handler control operations and two local selectors.
			if len(definitions) != 299 || definitions[1].URI != "window://"+namespace+"/namespaces" {
				t.Fatalf("unexpected resource count: %d", len(definitions))
			}
			var envelope types.WindowResourceEnvelope
			for _, definition := range definitions {
				var transport map[string]any
				if err := json.Unmarshal(definition.JSON, &transport); err != nil {
					t.Fatal(err)
				}
				roundtrip, err := json.Marshal(transport)
				if err != nil || !bytes.Equal(roundtrip, definition.JSON) {
					t.Fatal("MCP object roundtrip changed resource content")
				}
			}
			if err := json.Unmarshal(byURI["window://"+namespace+"/namespaces"].JSON, &envelope); err != nil {
				t.Fatal(err)
			}
			if err := envelope.Validate(); err != nil {
				t.Fatal(err)
			}
			var datasource struct {
				SchemaVersion int           `json:"schemaVersion"`
				DataSource    ds.DataSource `json:"dataSource"`
			}
			if err := json.Unmarshal(byURI["datasource://"+namespace+"/namespaces"].JSON, &datasource); err != nil {
				t.Fatal(err)
			}
			value := datasource.DataSource
			if datasource.SchemaVersion != 1 || value.ID != "namespaces" || value.Backend.Service != config.MCPService || value.Backend.Kind != ds.BackendMCPTool || value.Backend.Method != "studio.sdk.namespaces.list" || value.Selectors.Data != "items" {
				t.Fatalf("incorrect management datasource: %+v", value)
			}
			if value.Cache == nil || value.Cache.Enabled == nil || *value.Cache.Enabled || value.Service != nil {
				t.Fatal("management datasource must use the MCP backend without caching or a host-specific HTTP route")
			}
			if value.Paging == nil || value.Paging.Parameters.Page != "offset" || value.Paging.Parameters.Size != "limit" || !value.Paging.OpenEnded {
				t.Fatal("management datasource must preserve the list tool pagination contract")
			}
			for _, variant := range envelope.Variants {
				ref := variant.DataSourceResources["namespaces"]
				if ref.Resource.URI != "datasource://"+namespace+"/namespaces" || ref.ProviderIdentity != config.ProviderIdentity || ref.Resource.Revision != "working" {
					t.Fatal("window does not bind the exact reusable datasource")
				}
				if variant.Window.Namespace != namespace || len(variant.Window.View.Content.Containers) != 3 {
					t.Fatal("window lost its namespace or table definition")
				}
			}
			again, err := NamespaceWindow(config)
			if err != nil || !bytes.Equal(again[0].JSON, definitions[0].JSON) || !bytes.Equal(again[1].JSON, definitions[1].JSON) {
				t.Fatal("resource output is nondeterministic")
			}
		})
	}
}

func TestNamespaceWindowRejectsInvalidIdentity(t *testing.T) {
	for _, config := range []Config{
		{},
		{Namespace: "dstudio", MCPService: "management"},
		{Namespace: "dstudio", ProviderIdentity: "provider"},
		{Namespace: "dstudio/foreign", ProviderIdentity: "provider", MCPService: "management"},
	} {
		if _, err := NamespaceWindow(config); err == nil {
			t.Fatalf("invalid configuration accepted: %+v", config)
		}
	}
}

// The published action bundle must contain the same behavior module imported by
// the native UI, rather than a separately maintained copy of its rules.
func TestConnectorActionsIncludeCanonicalBehavior(t *testing.T) {
	definitions, err := managementWindow(Config{Namespace: "datastudio", ProviderIdentity: "studio", MCPService: "admin"}, "connectors")
	if err != nil {
		t.Fatal(err)
	}
	var envelope types.WindowResourceEnvelope
	if err := json.Unmarshal(definitions[0].JSON, &envelope); err != nil {
		t.Fatal(err)
	}
	behavior, err := windowSources.ReadFile("windows/connectors/shared/behavior.js")
	if err != nil {
		t.Fatal(err)
	}
	executable := bytes.Replace(behavior, []byte("export default "), nil, 1)
	for _, variant := range envelope.Variants {
		if !bytes.Contains([]byte(variant.Window.Actions.Code), executable) {
			t.Fatal("published actions lost the canonical connector behavior")
		}
	}
}

func TestConnectorCatalogPresentationAndRowActions(t *testing.T) {
	definitions, err := managementWindow(Config{Namespace: "datastudio", ProviderIdentity: "studio", MCPService: "admin"}, "connectors")
	if err != nil {
		t.Fatal(err)
	}
	var envelope types.WindowResourceEnvelope
	if err = json.Unmarshal(definitions[0].JSON, &envelope); err != nil {
		t.Fatal(err)
	}
	for _, variant := range envelope.Variants {
		found := false
		for _, container := range variant.Window.View.Content.Containers {
			if container.ID != "connector-list" {
				continue
			}
			found = true
			if container.Table == nil || container.Table.Presentation != "catalog" || container.Table.FullWidth == nil || !*container.Table.FullWidth {
				t.Fatal("catalog must fill available width")
			}
			actions := map[string]bool{}
			for _, column := range container.Table.Columns {
				if column.Type == "button" && len(column.On) > 0 {
					actions[column.ID] = true
				}
			}
			for _, id := range []string{"test", "edit", "toggle", "delete"} {
				if !actions[id] {
					t.Fatalf("missing row action %s", id)
				}
			}
		}
		if !found {
			t.Fatal("missing connector catalog")
		}
	}
}

func TestSchemaWindowKeepsSharedPreviewAndMutationCloseGuards(t *testing.T) {
	definitions, err := managementWindow(Config{Namespace: "datastudio", ProviderIdentity: "studio", MCPService: "admin"}, "schema")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(definitions[0].JSON, []byte(`"resultPreview"`)) {
		t.Fatal("compiled schema window lost its shared result preview")
	}
	if !bytes.Contains(definitions[0].JSON, []byte(`"closeDisabledWhen"`)) {
		t.Fatal("compiled schema window lost its mutation close guard")
	}
}

func TestPortableWorkbenchBindsChildWindowsToProducerNamespace(t *testing.T) {
	definitions, err := managementWindow(Config{Namespace: "custom-admin", ProviderIdentity: "studio", MCPService: "admin"}, "reader-workbench")
	if err != nil {
		t.Fatal(err)
	}
	var envelope types.WindowResourceEnvelope
	if err = json.Unmarshal(definitions[0].JSON, &envelope); err != nil {
		t.Fatal(err)
	}
	for _, variant := range envelope.Variants {
		spec := variant.Window.View.Content.ReaderWorkbench
		if spec == nil || spec.ResourceNamespace != "custom-admin" || len(spec.Operations) == 0 {
			t.Fatal("workbench lost its authored bindings or child resource namespace")
		}
		for name, ref := range map[string]string{
			"getNamespace": "workbench_namespace", "getResourceAccess": "workbench_policy",
			"checkCurrentAccess": "workbench_authorization", "listReleasePolicies": "workbench_release_policies",
			"listReleaseChannels": "workbench_release_channels",
		} {
			op, ok := spec.Operations[name]
			if !ok || op.Mutation || op.DataSourceRef != ref {
				t.Fatalf("incorrect read-only access binding %s: %+v", name, op)
			}
		}
		for _, name := range []string{"publishRevisionAssignment", "createNamedPolicy"} {
			op, ok := spec.Operations[name]
			if !ok || !op.Mutation {
				t.Fatalf("missing managed revision mutation %s", name)
			}
		}
		edit, ok := spec.Operations["applyVersionEdit"]
		if !ok || !edit.Mutation || edit.DataSourceRef != "workbench_apply_version_edit" {
			t.Fatalf("workbench lost its DQL draft edit binding: %+v", edit)
		}
	}
}

func TestWorkbenchWarmupScheduleBindings(t *testing.T) {
	definitions, err := managementWindow(Config{Namespace: "custom-admin", ProviderIdentity: "studio", MCPService: "admin"}, "reader-workbench")
	if err != nil {
		t.Fatal(err)
	}
	var envelope types.WindowResourceEnvelope
	if err = json.Unmarshal(definitions[0].JSON, &envelope); err != nil {
		t.Fatal(err)
	}
	for _, variant := range envelope.Variants {
		spec := variant.Window.View.Content.ReaderWorkbench
		for name, operation := range map[string]string{"getWarmupSchedule": "get", "saveWarmupSchedule": "save", "deleteWarmupSchedule": "delete"} {
			binding, ok := spec.Operations[name]
			if !ok {
				t.Fatalf("missing %s", name)
			}
			raw, _ := json.Marshal(binding)
			var value map[string]any
			if err = json.Unmarshal(raw, &value); err != nil {
				t.Fatal(err)
			}
			if value["responseSelector"] != nil || value["responseDefault"] != nil {
				t.Fatalf("schedule envelope was projected: %s", raw)
			}
			parameters := value["parameters"].(map[string]any)
			if parameters["reportId"].(map[string]any)["arg"] != float64(0) || parameters["versionNo"].(map[string]any)["arg"] != float64(1) {
				t.Fatalf("wrong identity arguments: %s", raw)
			}
			if operation != "get" && (value["mutation"] != true || parameters["input"].(map[string]any)["arg"] != float64(2)) {
				t.Fatalf("mutation input is incomplete: %s", raw)
			}
		}
	}
	found := 0
	for _, definition := range definitions {
		var value struct {
			DataSource ds.DataSource `json:"dataSource"`
		}
		if err = json.Unmarshal(definition.JSON, &value); err != nil {
			t.Fatal(err)
		}
		for _, operation := range []string{"get", "save", "delete"} {
			if value.DataSource.ID != "workbench_"+operation+"_warmup_schedule" {
				continue
			}
			found++
			if value.DataSource.Backend.Method != "studio.sdk.versions.warmup_schedule_"+operation || value.DataSource.Backend.Service != "admin" || value.DataSource.Cache == nil || value.DataSource.Cache.Enabled == nil || *value.DataSource.Cache.Enabled {
				t.Fatalf("incorrect native schedule datasource: %+v", value.DataSource)
			}
		}
	}
	if found != 3 {
		t.Fatalf("found %d schedule datasources", found)
	}
}
