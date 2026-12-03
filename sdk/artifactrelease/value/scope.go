package value

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	artifactrelease "github.com/viant/forge/backend/artifactrelease"
)

type Scope struct {
	Tenant, Account, Workspace, Namespace string
}

func (s Scope) Valid() bool {
	return (artifactrelease.Key{Tenant: s.Tenant, Account: s.Account, Workspace: s.Workspace, Namespace: s.Namespace, Name: "scope"}).Valid()
}

func (s Scope) ID() string {
	raw, _ := json.Marshal([]string{s.Tenant, s.Account, s.Workspace, s.Namespace})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// NamespaceChannelID is a distinct key space in the existing scope_id column.
// ID() remains the stable storage identity of pre-existing channels.
func (s Scope) NamespaceChannelID() string {
	raw, _ := json.Marshal([]string{s.Tenant, s.Account, s.Workspace, s.Namespace, artifactrelease.ScopeNamespace})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ChannelFamily verifies a persisted scope ID against its physical owner.
func (s Scope) ChannelFamily(id string) (string, bool) {
	if !s.Valid() {
		return "", false
	}
	if id == s.ID() {
		return "", true
	}
	if id == s.NamespaceChannelID() {
		return artifactrelease.ScopeNamespace, true
	}
	return "", false
}

func (s Scope) Owns(key artifactrelease.Key) bool {
	return key.Valid() && key.Tenant == s.Tenant && key.Account == s.Account && key.Workspace == s.Workspace && key.Namespace == s.Namespace
}
