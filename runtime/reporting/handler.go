// Package reporting defines the namespace reporting group. A handler is
// linked by the host and bound once during generation preparation.
package reporting

import (
	"context"
	"fmt"
	"reflect"

	"github.com/viant/datly-studio/studio/settings"
	"github.com/viant/jsonrpc"
	"github.com/viant/mcp-protocol/schema"
	protocol "github.com/viant/mcp-protocol/server"
)

// Source exposes an admitted native tool, never a connection or a database.
type Source interface {
	Lookup(string) *protocol.ToolEntry
}

// Handler supplies all three operations together. Linked providers can reuse
// their existing native entries, preserving their authorization and schemas.
type Handler interface {
	ListReports(Source) *protocol.ToolEntry
	DescribeReport(Source) *protocol.ToolEntry
	RunReport(Source) *protocol.ToolEntry
}

type Call = func(context.Context, *schema.CallToolRequest) (*schema.CallToolResult, *jsonrpc.Error)
type DefaultHandler struct {
	List, Describe, Run Call
}

func TypeName(v Handler) string {
	if v == nil {
		return ""
	}
	t := reflect.TypeOf(v)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || t.Name() == "" || t.PkgPath() == "" {
		return ""
	}
	return t.PkgPath() + "." + t.Name()
}

// Config is supplied by the embedding host. Linked handlers are scoped to
// their namespace; a string in a settings document cannot load arbitrary Go.
type Config struct {
	Managed map[string]settings.Reporting
	Linked  map[string][]Handler
}

func (c Config) Resolve(name string, r settings.Reporting, fallback DefaultHandler) (Handler, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if r.Handler == "" || r.Handler == TypeName(fallback) {
		return fallback, nil
	}
	for _, h := range c.Linked[name] {
		if TypeName(h) == r.Handler {
			return h, nil
		}
	}
	return nil, fmt.Errorf("reporting handler is not linked for this namespace")
}

func (c Config) ValidateChange(name string, r *settings.Reporting, remove []string) error {
	written := r != nil
	for _, key := range remove {
		written = written || key == settings.ReportingKey
	}
	if _, ok := c.Managed[name]; ok && written {
		return fmt.Errorf("reporting is managed by deployment")
	}
	if r != nil {
		_, err := c.Resolve(name, *r, DefaultHandler{})
		return err
	}
	return nil
}

func entry(description string, call Call, properties schema.ToolInputSchemaProperties, required ...string) *protocol.ToolEntry {
	return &protocol.ToolEntry{Metadata: schema.Tool{Description: &description, InputSchema: schema.ToolInputSchema{Type: "object", Properties: properties, Required: required}}, Handler: call}
}

func (h DefaultHandler) ListReports(Source) *protocol.ToolEntry {
	return entry("List available internal reader reports for this namespace.", h.List, schema.ToolInputSchemaProperties{
		"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
		"cursor": map[string]any{"type": "string"},
	})
}
func (h DefaultHandler) DescribeReport(Source) *protocol.ToolEntry {
	return entry("Describe an available report and its input and output contracts.", h.Describe, schema.ToolInputSchemaProperties{"reportId": map[string]any{"type": "string"}}, "reportId")
}
func (h DefaultHandler) RunReport(Source) *protocol.ToolEntry {
	return entry("Run an available report with its declared parameters.", h.Run, schema.ToolInputSchemaProperties{"reportId": map[string]any{"type": "string"}, "parameters": map[string]any{"type": "object"}}, "reportId")
}
