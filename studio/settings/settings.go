// Package settings defines typed namespace policies stored independently of DQL.
package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const SecurityKey = "security"
const ResourceLimitsKey = "resourceLimits"

// PredicateException applies to one reader source in the owning namespace.
type PredicateException struct {
	ComponentID    string `json:"componentId"`
	VersionNo      int    `json:"versionNo"`
	SourceRevision int64  `json:"sourceRevision"`
}

type Security struct {
	// Restricts namespace-authored components; host-owned components are outside this policy.
	RequireInternalComponents bool `json:"requireInternalComponents"`
	// Nil and empty lists select no external packages; each package is opt-in.
	PredicatePackages []string `json:"predicatePackages"`
	// Authoring admission only. Accepted revisions retain their executable predicates;
	// changing this requirement does not revoke or revalidate published components.
	RequireSecurityPredicate bool                 `json:"requireSecurityPredicate"`
	PredicateExceptions      []PredicateException `json:"predicateExceptions,omitempty"`
	// Prepared only when the stored namespace policy is decoded.
	predicateIndex map[PredicateException]struct{}
}

type ResourceLimits struct {
	MaxBytesProcessed   *int64 `json:"maxBytesProcessed,omitempty"`
	MaxReferencedTables *int   `json:"maxReferencedTables,omitempty"`
	MaxReturnedRows     *int64 `json:"maxReturnedRows,omitempty"`
}

type Namespace struct {
	Reporting      *Reporting      `json:"reporting,omitempty"`
	Security       *Security       `json:"security,omitempty"`
	ResourceLimits *ResourceLimits `json:"resourceLimits,omitempty"`
}

// ForReader resolves authoring admission using the stored reader identity.
// Leave the shared policy, package restrictions and internal exposure checks intact.
func (n *Namespace) ForReader(id string, version int, sourceRevision int64) *Namespace {
	if n == nil || n.Security == nil || !n.Security.RequireSecurityPredicate {
		return n
	}
	if _, ok := n.Security.predicateIndex[PredicateException{id, version, sourceRevision}]; !ok {
		return n
	}
	result, security := *n, *n.Security
	security.RequireSecurityPredicate = false
	result.Security = &security
	return &result
}

// Decode rejects unknown policy keys and malformed values rather than ignoring them.
func Decode(key string, data json.RawMessage) (any, error) {
	var value any
	switch key {
	case ReportingKey:
		value = &Reporting{}
	case SecurityKey:
		value = &Security{}
	case ResourceLimitsKey:
		value = &ResourceLimits{}
	default:
		return nil, fmt.Errorf("unsupported namespace setting %q", key)
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil, fmt.Errorf("setting %s must be an object", key)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("setting must contain exactly one JSON value")
	}
	switch v := value.(type) {
	case *Reporting:
		if err := v.Validate(); err != nil {
			return nil, err
		}
	case *Security:
		if len(v.PredicateExceptions) > 0 {
			v.predicateIndex = make(map[PredicateException]struct{}, len(v.PredicateExceptions))
			for _, entry := range v.PredicateExceptions {
				if entry.ComponentID == "" || strings.TrimSpace(entry.ComponentID) != entry.ComponentID || strings.ContainsAny(entry.ComponentID, "*?") || entry.VersionNo <= 0 || entry.SourceRevision <= 0 {
					return nil, fmt.Errorf("reader predicate exceptions require an exact componentId, positive versionNo and positive sourceRevision")
				}
				if _, exists := v.predicateIndex[entry]; exists {
					return nil, fmt.Errorf("duplicate reader predicate exception")
				}
				v.predicateIndex[entry] = struct{}{}
			}
		}
		seen := map[string]bool{}
		for _, p := range v.PredicatePackages {
			if p == "" || strings.TrimSpace(p) != p || seen[p] {
				return nil, fmt.Errorf("predicate packages must be distinct nonempty package paths")
			}
			seen[p] = true
		}
		if v.RequireSecurityPredicate && len(v.PredicatePackages) == 0 {
			return nil, fmt.Errorf("required security predicates need an eligible package")
		}
	case *ResourceLimits:
		if v.MaxBytesProcessed != nil && *v.MaxBytesProcessed < 0 || v.MaxReferencedTables != nil && *v.MaxReferencedTables < 0 || v.MaxReturnedRows != nil && *v.MaxReturnedRows < 0 {
			return nil, fmt.Errorf("resource thresholds must be nonnegative")
		}
	}
	return value, nil
}

// ResourceCheckEnabled requires explicit true or false, preserving sparse semantics.
func ResourceCheckEnabled(data json.RawMessage) (bool, error) {
	var value struct {
		Enabled *bool `json:"resourceCheckEnabled"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return false, err
	}
	if value.Enabled == nil {
		return false, fmt.Errorf("resourceCheckEnabled must be explicitly supplied")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return false, fmt.Errorf("resource check command must contain one JSON value")
	}
	return *value.Enabled, nil
}
