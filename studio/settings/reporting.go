package settings

import (
	"fmt"
	"regexp"
	"strings"
)

const ReportingKey = "reporting"

type Reporting struct {
	Enabled    bool        `json:"enabled"`
	ToolPrefix string      `json:"toolPrefix,omitempty"`
	Handler    string      `json:"handler,omitempty"`
	Tools      ReportTools `json:"tools,omitempty"`
}
type ReportTools struct {
	List     string `json:"list,omitempty"`
	Describe string `json:"describe,omitempty"`
	Run      string `json:"run,omitempty"`
}

var toolID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

func (r Reporting) Name(name string) string {
	if strings.HasPrefix(name, r.ToolPrefix) {
		return name
	}
	return r.ToolPrefix + name
}

func (r Reporting) Names() [3]string {
	names := [3]string{r.Tools.List, r.Tools.Describe, r.Tools.Run}
	for i, d := range []string{"list_reports", "describe_report", "run_report"} {
		if names[i] == "" {
			names[i] = d
		}
		names[i] = r.Name(names[i])
	}
	return names
}

func (r Reporting) Validate() error {
	if r.ToolPrefix != "" && !toolID.MatchString(r.ToolPrefix) {
		return fmt.Errorf("invalid MCP tool prefix")
	}
	seen := map[string]bool{}
	for _, name := range r.Names() {
		if !toolID.MatchString(name) || seen[strings.ToLower(name)] {
			return fmt.Errorf("report tool names must be valid and distinct after prefixing")
		}
		seen[strings.ToLower(name)] = true
	}
	return nil
}
