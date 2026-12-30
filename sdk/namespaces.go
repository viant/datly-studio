package sdk

import (
	"context"
	"github.com/viant/datly-studio/internal/handlercontrol"
	"github.com/viant/datly-studio/studio/settings"
	"time"
)

const (
	OperationHandlerList             = "handlers.list"
	OperationHandlerActivate         = "handlers.activate"
	OperationHandlerDeactivate       = "handlers.deactivate"
	OperationHandlerRollback         = "handlers.rollback"
	OperationNamespaceSettingsGet    = "namespaces.settings_get"
	OperationNamespaceSettingsUpdate = "namespaces.settings_update"
	OperationNamespaceCreate         = "namespaces.create"
	OperationNamespaceGet            = "namespaces.get"
	OperationNamespaceList           = "namespaces.list"
	OperationNamespaceUpdate         = "namespaces.update"
	OperationNamespaceDelete         = "namespaces.delete"
)

type Namespace struct {
	CanCreateConnector *bool     `json:"canCreateConnector,omitempty"`
	CanManage          bool      `json:"canManage"`
	NamespaceID        string    `json:"namespaceId"`
	Visibility         string    `json:"visibility"`
	AllowedRoles       []string  `json:"allowedRoles"`
	ManagerRoles       []string  `json:"managerRoles"`
	AuditViewerRoles   []string  `json:"auditViewerRoles,omitempty"`
	MCPEnabled         bool      `json:"mcpEnabled"`
	MCPPort            *int      `json:"mcpPort,omitempty"`
	OwnerID            string    `json:"ownerId"`
	Name               string    `json:"name"`
	Title              string    `json:"title"`
	Description        string    `json:"description,omitempty"`
	Status             string    `json:"status"`
	ETag               int64     `json:"etag"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

type CreateNamespaceInput struct {
	Visibility       string   `json:"visibility,omitempty"`
	AllowedRoles     []string `json:"allowedRoles,omitempty"`
	ManagerRoles     []string `json:"managerRoles,omitempty"`
	AuditViewerRoles []string `json:"auditViewerRoles,omitempty"`
	MCPEnabled       bool     `json:"mcpEnabled,omitempty"`
	MCPPort          *int     `json:"mcpPort,omitempty"`
	Name             string   `json:"name"`
	Title            string   `json:"title"`
	Description      string   `json:"description,omitempty"`
	OwnerID          string   `json:"ownerId,omitempty"`
}

type UpdateNamespaceInput struct {
	Visibility       *string   `json:"visibility,omitempty"`
	AllowedRoles     *[]string `json:"allowedRoles,omitempty"`
	ManagerRoles     *[]string `json:"managerRoles,omitempty"`
	AuditViewerRoles *[]string `json:"auditViewerRoles,omitempty"`
	MCPEnabled       *bool     `json:"mcpEnabled,omitempty"`
	MCPPort          *int      `json:"mcpPort,omitempty"`
	Title            *string   `json:"title,omitempty"`
	Description      *string   `json:"description,omitempty"`
	Status           *string   `json:"status,omitempty"`
	ETag             int64     `json:"etag"`
}

type ListNamespacesInput struct {
	Query  string `json:"query,omitempty"`
	Status string `json:"status,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Offset int    `json:"offset,omitempty"`
}

type NamespacePage struct {
	CanCreate bool         `json:"canCreate"`
	Items     []*Namespace `json:"items"`
	Limit     int          `json:"limit"`
	Offset    int          `json:"offset"`
}

type NamespaceSettingsResult struct {
	ReportingManaged bool                `json:"reportingManaged,omitempty"`
	CanEdit          bool                `json:"canEdit"`
	Settings         *settings.Namespace `json:"settings"`
	ETag             int64               `json:"etag"`
}
type UpdateNamespaceSettingsInput struct {
	RemoveKeys []string           `json:"removeKeys,omitempty"`
	ETag       int64              `json:"etag"`
	Settings   settings.Namespace `json:"settings"`
}

type NamespaceService interface {
	GetSettings(context.Context, string) (*NamespaceSettingsResult, error)
	UpdateSettings(context.Context, string, UpdateNamespaceSettingsInput) (*NamespaceSettingsResult, error)
	Create(context.Context, CreateNamespaceInput) (*Namespace, error)
	Get(context.Context, string) (*Namespace, error)
	List(context.Context, ListNamespacesInput) (*NamespacePage, error)
	Update(context.Context, string, UpdateNamespaceInput) (*Namespace, error)
	Delete(context.Context, string, int64) error
}

type namespaceClient struct{ transport Transport }

func (c namespaceClient) Create(ctx context.Context, input CreateNamespaceInput) (*Namespace, error) {
	return invoke[Namespace](ctx, c.transport, OperationNamespaceCreate, input)
}
func (c namespaceClient) Get(ctx context.Context, name string) (*Namespace, error) {
	return invoke[Namespace](ctx, c.transport, OperationNamespaceGet, struct {
		Name string `json:"name"`
	}{name})
}
func (c namespaceClient) List(ctx context.Context, input ListNamespacesInput) (*NamespacePage, error) {
	return invoke[NamespacePage](ctx, c.transport, OperationNamespaceList, input)
}
func (c namespaceClient) Update(ctx context.Context, name string, input UpdateNamespaceInput) (*Namespace, error) {
	return invoke[Namespace](ctx, c.transport, OperationNamespaceUpdate, struct {
		Name  string               `json:"name"`
		Input UpdateNamespaceInput `json:"input"`
	}{name, input})
}
func (c namespaceClient) Delete(ctx context.Context, name string, etag int64) error {
	return invokeEmpty(ctx, c.transport, OperationNamespaceDelete, struct {
		Name string `json:"name"`
		ETag int64  `json:"etag"`
	}{name, etag})
}

func (c namespaceClient) GetSettings(ctx context.Context, name string) (*NamespaceSettingsResult, error) {
	return invoke[NamespaceSettingsResult](ctx, c.transport, OperationNamespaceSettingsGet, struct {
		Name string `json:"name"`
	}{name})
}
func (c namespaceClient) UpdateSettings(ctx context.Context, name string, input UpdateNamespaceSettingsInput) (*NamespaceSettingsResult, error) {
	return invoke[NamespaceSettingsResult](ctx, c.transport, OperationNamespaceSettingsUpdate, struct {
		Name  string                       `json:"name"`
		Input UpdateNamespaceSettingsInput `json:"input"`
	}{name, input})
}

// HandlerInventory is the native namespace handler control response.
type HandlerInventory struct {
	Items []handlercontrol.Row `json:"items"`
}
