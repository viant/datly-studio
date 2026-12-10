package create

import (
	"context"
	"errors"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/internal/namespaceroles"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	"strings"
	"time"

	"github.com/viant/datly-studio/internal/namespacevalidation"
	xresponse "github.com/viant/xdatly/response"
)

// Init turns the flat SDK body into a server-owned insert row. Caller-supplied
// owner, status, etag, and timestamps cannot override verified identity/state.
func (input *NamespaceCreateInput) Init(ctx context.Context) error {
	if input == nil || input.Jwt == nil || input.Auth == nil || input.Auth.Auth == nil ||
		input.Jwt.Subject == "" || input.Auth.Auth.Subject != input.Jwt.Subject {
		return createError(403, "verified Studio owner is required")
	}
	if !namespacevisibility.CanCreate(ctx, input.Jwt.Subject) {
		return createError(403, "namespace creation requires a configured administrator role")
	}
	if input.Namespace == nil {
		return createError(400, "namespace body is required")
	}
	row := input.Namespace
	row.Name = strings.TrimSpace(row.Name)
	row.Title = strings.TrimSpace(row.Title)
	if !namespacevalidation.ValidName(row.Name) || row.Title == "" {
		return createError(400, "namespace name and title are required; name must use lowercase dot-separated segments")
	}
	if row.OwnerId != "" && row.OwnerId != input.Jwt.Subject {
		return createError(403, "cannot create another principal's namespace")
	}
	if row.Description != nil && *row.Description == "" {
		row.Description = nil
	}
	if err := namespaceaccess.Validate(row.Visibility, row.AllowedRoles, row.McpPort); err != nil {
		return createError(400, err.Error())
	}
	if row.Visibility == "" {
		row.Visibility = namespaceaccess.Private
	}
	serialized, err := (namespaceroles.Grants{View: row.AllowedRoles, Manage: row.ManagerRoles, AuditView: row.AuditViewerRoles}).Encode()
	if err != nil {
		return createError(400, err.Error())
	}
	row.NamespaceId = namespaceaccess.ID(input.Jwt.Subject, row.Name)
	row.AllowedRolesJson = &serialized
	now, etag := time.Now().UTC(), int64(1)
	row.OwnerId, row.Status = input.Jwt.Subject, "active"
	row.Etag, row.CreatedAt, row.UpdatedAt, row.DeletedAt = &etag, &now, &now, nil
	row.Has = &NamespaceRecordHas{NamespaceId: true, Visibility: true, AllowedRolesJson: true, McpEnabled: true, McpPort: true, OwnerId: true, Name: true, Title: true,
		Description: true, Status: true, Etag: true, CreatedAt: true, UpdatedAt: true}
	input.SetNamespace(row)
	return nil
}

func createError(code int, message string) error {
	return &xresponse.Error{Code: code, Cause: errors.New(message), Payload: map[string]string{"message": message}}
}
