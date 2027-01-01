package store_read

import (
	time "time"
)

// StoredNamespace is generated canonical view metadata for namespace.
type StoredNamespace struct {
	RowId            uint64     `sqlx:"row_id" json:"-"`
	AuditEnabled     bool       `sqlx:"audit_enabled" json:"-"`
	DeletedAt        *time.Time `sqlx:"deleted_at" json:"-"`
	NamespaceId      string     `sqlx:"namespace_id" json:"namespaceId"`
	Visibility       string     `sqlx:"visibility" json:"visibility"`
	AllowedRolesJson *string    `sqlx:"allowed_roles_json" json:"-"`
	McpEnabled       bool       `sqlx:"mcp_enabled" json:"mcpEnabled"`
	McpPort          *int       `sqlx:"mcp_port" json:"mcpPort,omitempty"`
	OwnerId          string     `sqlx:"owner_id"`
	Name             string     `sqlx:"name"`
	Title            string     `sqlx:"title"`
	Description      *string    `sqlx:"description"`
	Status           string     `sqlx:"status"`
	Etag             int64      `sqlx:"etag"`
	CreatedAt        time.Time  `sqlx:"created_at"`
	UpdatedAt        time.Time  `sqlx:"updated_at"`
}
