package audit

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/viant/authz"
	"github.com/viant/authz/oauth"
	"github.com/viant/datly-studio/internal/auditstore"
	"github.com/viant/datly-studio/internal/namespaceroles"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	controlread "github.com/viant/datly-studio/studio/tool_call_audit/control_read"
	controlwrite "github.com/viant/datly-studio/studio/tool_call_audit/control_write"
	storedread "github.com/viant/datly-studio/studio/tool_call_audit/store_read"
)

// Service owns the audit infrastructure and its trusted identity provider.
// No global toggle is exposed: management is always scoped to a resource.
type Service struct {
	DB       *sql.DB
	Provider authz.Provider
	// WorkspaceAdmin resolves workspace.manageAccess for the stored namespace ID.
	WorkspaceAdmin        func(context.Context, authz.Facts, string) (bool, error)
	ViewerRole            string
	AdditionalViewerRoles []string
	Logger                *Logger
	mu                    sync.Mutex
	queryOnce             sync.Once
	queryStore            *auditstore.Store
	queryErr              error
}
type serviceKey struct{}

func WithService(ctx context.Context, s *Service) context.Context {
	return context.WithValue(ctx, serviceKey{}, s)
}
func FromContext(ctx context.Context) *Service { s, _ := ctx.Value(serviceKey{}).(*Service); return s }

type Scope struct {
	NamespaceID string `json:"namespaceId"`
	ComponentID string `json:"componentId,omitempty"`
	ToolName    string `json:"toolName,omitempty"`
}
type Setting struct {
	snapshot      *controlread.AuditScope
	parentEnabled bool
	Scope
	Enabled    bool   `json:"enabled"`
	Effective  bool   `json:"effective"`
	CanManage  bool   `json:"canManage"`
	CanView    bool   `json:"canView"`
	ViewerRole string `json:"viewerRole"`
}
type Filter struct {
	NamespaceID string `json:"namespaceId,omitempty"`
	ToolName    string `json:"toolName,omitempty"`
	Subject     string `json:"subject,omitempty"`
	Status      string `json:"status,omitempty"`
	From        string `json:"from,omitempty"`
	To          string `json:"to,omitempty"`
	BeforeID    int64  `json:"beforeId,omitempty"`
	Limit       int    `json:"limit,omitempty"`
	ID          int64  `json:"id,omitempty"`
}
type Event struct {
	ID                int64     `json:"id"`
	NamespaceID       string    `json:"namespaceId"`
	ComponentID       string    `json:"componentId,omitempty"`
	ToolName          string    `json:"toolName"`
	StartedAt         time.Time `json:"startedAt"`
	DurationMS        int64     `json:"durationMs"`
	Status            string    `json:"status"`
	Subject           string    `json:"subject"`
	ClientIP          string    `json:"clientIp"`
	ResponseTruncated bool      `json:"responseTruncated"`
	Request           string    `json:"request,omitempty"`
	Response          string    `json:"response,omitempty"`
}
type Page struct {
	Items   []Event `json:"items"`
	NextID  int64   `json:"nextId,omitempty"`
	Dropped uint64  `json:"dropped"`
	Failed  uint64  `json:"failed"`
}

var ErrForbidden = errors.New("audit access denied")
var ErrInvalid = errors.New("invalid audit scope or filter")

func (s *Service) facts(ctx context.Context) (authz.Facts, error) {
	if err := ctx.Err(); err != nil {
		return authz.Facts{}, err
	}
	if s.Provider == nil {
		return authz.Facts{}, authz.ErrUnavailable
	}
	facts, err := s.Provider.Resolve(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return authz.Facts{}, ctxErr
	}
	if err != nil {
		if errors.Is(err, authz.ErrDenied) {
			return authz.Facts{}, errors.Join(ErrForbidden, err)
		}
		return authz.Facts{}, err
	}
	if facts.Subject == "" || facts.Issuer == "" || !facts.ValidUntil.After(time.Now()) {
		return authz.Facts{}, ErrForbidden
	}
	return facts, nil
}
func (s *Service) deploymentViewerRoles() []string {
	if s.ViewerRole == "" {
		return s.AdditionalViewerRoles
	}
	return append([]string{s.ViewerRole}, s.AdditionalViewerRoles...)
}

func matchesAuditViewer(roles []string, facts authz.Facts) bool {
	for _, role := range roles {
		if role != "*" && namespaceroles.Matches([]string{role}, facts.Roles) {
			return true
		}
	}
	return false
}

// Identity uses verified provider facts, never unverified JWT payloads.
func (s *Service) Identity(r *http.Request) Identity {
	ctx := oauth.WithBearer(r.Context(), strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
	facts, err := s.facts(ctx)
	if err != nil {
		return Identity{}
	}
	return Identity{Subject: facts.Subject}
}

// Policy failures preserve auditing. A forged or unknown resource cannot disable capture.
func (s *Service) Policy(r *http.Request, tool string, identity *Identity) bool {
	namespace := identity.NamespaceID
	if namespace == "" {
		namespace = r.Header.Get("X-Studio-Namespace")
	}
	identity.NamespaceID = namespace
	if namespace == "" {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	scope, err := s.control(ctx, Scope{NamespaceID: namespace, ToolName: tool})
	if err != nil {
		return true
	}
	if !scope.AuditEnabled {
		return false
	}
	for _, component := range scope.Components {
		if component.MatchesTool {
			identity.ComponentID = stringValue(component.Id)
			if !component.AuditEnabled {
				return false
			}
		}
	}
	return scope.ToolSetting == nil || scope.ToolSetting.Enabled
}

func (s *Service) control(ctx context.Context, scope Scope) (*controlread.AuditScope, error) {
	s.queryOnce.Do(func() { s.queryStore, s.queryErr = auditstore.New(s.DB) })
	if s.queryErr != nil {
		return nil, s.queryErr
	}
	return s.queryStore.Control(ctx, scope.NamespaceID, scope.ComponentID, scope.ToolName)
}

func (s *Service) setting(ctx context.Context, scope Scope, facts authz.Facts) (Setting, error) {
	result := Setting{Scope: scope, Enabled: true, Effective: true, parentEnabled: true}
	if scope.NamespaceID == "" || len(scope.ToolName) > 255 || len(scope.ComponentID) > 64 {
		return result, ErrInvalid
	}
	data, err := s.control(ctx, scope)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrForbidden
	}
	if err != nil {
		return result, err
	}
	if stringValue(data.Status) != "active" {
		return result, ErrForbidden
	}
	result.snapshot = data
	roles := ""
	if data.AllowedRolesJson != nil {
		roles = string(*data.AllowedRolesJson)
	}
	grants, err := namespaceroles.Decode(&roles)
	if err != nil {
		return result, ErrForbidden
	}
	namespaceAdmin := namespacevisibility.HasAdministratorRole(facts) || facts.Subject == stringValue(data.OwnerId) || namespaceroles.Matches(grants.Manage, facts.Roles)
	if !namespaceAdmin && s.WorkspaceAdmin != nil {
		namespaceAdmin, err = s.WorkspaceAdmin(ctx, facts, scope.NamespaceID)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return result, ctxErr
		}
		if errors.Is(err, authz.ErrDenied) {
			return result, errors.Join(ErrForbidden, err)
		}
		if err != nil {
			return result, err
		}
	}
	result.CanManage = namespaceAdmin
	visible := result.CanManage || stringValue(data.Visibility) == "public" || namespaceroles.Matches(grants.View, facts.Roles)
	result.Enabled = data.AuditEnabled
	result.Effective = data.AuditEnabled
	componentID := scope.ComponentID
	if scope.ToolName != "" {
		var matched *controlread.AuditComponent
		for _, component := range data.Components {
			if component.MatchesTool {
				if matched != nil {
					return result, ErrForbidden
				}
				matched = component
			}
		}
		if matched == nil {
			if !strings.HasPrefix(scope.ToolName, "studio.sdk.") || !result.CanManage {
				return result, ErrForbidden
			}
		} else {
			if componentID != "" && componentID != stringValue(matched.Id) {
				return result, ErrInvalid
			}
			componentID = stringValue(matched.Id)
		}
	}
	if componentID != "" {
		var selected *controlread.AuditComponent
		for _, component := range data.Components {
			if stringValue(component.Id) == componentID {
				selected = component
				break
			}
		}
		if selected == nil {
			return result, ErrForbidden
		}
		result.ComponentID = componentID
		result.CanManage = result.CanManage || stringValue(selected.OwnerId) == facts.Subject
		for _, grant := range selected.Grants {
			kind, id := stringValue(grant.SubjectType), stringValue(grant.SubjectId)
			if kind == "user" && id == facts.Subject || kind == "role" && namespaceroles.Matches([]string{id}, facts.Roles) {
				result.CanManage = true
			}
		}
		result.Enabled = selected.AuditEnabled
		result.parentEnabled = data.AuditEnabled
		result.Effective = result.Effective && selected.AuditEnabled
	}
	if !visible && !result.CanManage {
		return result, ErrForbidden
	}
	viewerRoles := grants.AuditView
	if len(viewerRoles) == 0 {
		viewerRoles = s.deploymentViewerRoles()
	}
	result.ViewerRole = strings.Join(viewerRoles, " or ")
	result.CanView = namespaceAdmin || visible && matchesAuditViewer(viewerRoles, facts)
	if scope.ToolName != "" {
		result.parentEnabled = result.Effective
		result.Enabled = data.ToolSetting == nil || data.ToolSetting.Enabled
		result.Effective = result.Effective && result.Enabled
	}
	return result, nil
}
func (s *Service) Status(ctx context.Context, scope Scope) (Setting, error) {
	f, e := s.facts(ctx)
	if e != nil {
		return Setting{}, e
	}
	return s.setting(ctx, scope, f)
}
func (s *Service) Configure(ctx context.Context, scope Scope, enabled bool) (Setting, error) {
	facts, err := s.facts(ctx)
	if err != nil {
		return Setting{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.setting(ctx, scope, facts)
	if err != nil {
		return current, err
	}
	if !current.CanManage {
		return current, ErrForbidden
	}
	now := time.Now().UTC()
	row := &controlwrite.AuditScope{}
	row.SetOwnerId(current.snapshot.OwnerId)
	row.SetName(current.snapshot.Name)
	row.NamespaceId = current.snapshot.NamespaceId
	row.SetEtag(current.snapshot.Etag)
	switch {
	case scope.ToolName != "":
		setting := &controlwrite.ToolSetting{}
		setting.SetNamespaceId(current.snapshot.NamespaceId)
		setting.SetToolName(&scope.ToolName)
		setting.SetEnabled(enabled)
		setting.SetUpdatedAt(now)
		setting.SetUpdatedBy(&facts.Subject)
		row.SetToolSettings([]*controlwrite.ToolSetting{setting})
	case scope.ComponentID != "":
		var selected *controlread.AuditComponent
		for _, component := range current.snapshot.Components {
			if stringValue(component.Id) == scope.ComponentID {
				selected = component
				break
			}
		}
		if selected == nil {
			return current, ErrForbidden
		}
		component := &controlwrite.AuditComponent{}
		component.SetId(selected.Id)
		component.SetOwnerId(current.snapshot.OwnerId)
		component.SetNamespace(current.snapshot.Name)
		component.SetEtag(selected.Etag)
		component.SetAuditEnabled(enabled)
		component.SetUpdatedAt(now)
		row.SetComponents([]*controlwrite.AuditComponent{component})
	default:
		row.SetAuditEnabled(enabled)
		row.SetUpdatedAt(now)
	}
	if err = s.queryStore.Configure(ctx, row); err != nil {
		return current, err
	}
	// Control changes remain auditable even when they disable their own scope.
	if s.Logger != nil {
		s.Logger.enqueue(Record{Identity: Identity{Subject: facts.Subject, NamespaceID: scope.NamespaceID, ComponentID: current.ComponentID}, ToolName: "audit.configuration", StartedAt: now, Status: fmt.Sprintf("enabled=%t", enabled), RequestBody: []byte(fmt.Sprintf(`{"toolName":%q,"enabled":%t}`, scope.ToolName, enabled))})
	}
	// Return the successful write with the already checked parent scope.
	// A repeat read in this invocation can still observe the pre-write value.
	current.Enabled = enabled
	current.Effective = current.parentEnabled && enabled
	return current, nil
}
func (s *Service) List(ctx context.Context, filter Filter) (Page, error) {
	page := Page{Items: []Event{}}
	facts, err := s.facts(ctx)
	if err != nil {
		return page, err
	}
	if filter.NamespaceID == "" {
		// Unscoped reads can only see unscoped events.
		if !namespacevisibility.HasAdministratorRole(facts) && !matchesAuditViewer(s.deploymentViewerRoles(), facts) {
			return page, ErrForbidden
		}
	} else {
		setting, err := s.setting(ctx, Scope{NamespaceID: filter.NamespaceID}, facts)
		if err != nil {
			return page, err
		}
		if !setting.CanView {
			return page, ErrForbidden
		}
	}
	if filter.From != "" && filter.To != "" {
		from, e1 := time.Parse(time.RFC3339, filter.From)
		to, e2 := time.Parse(time.RFC3339, filter.To)
		if e1 != nil || e2 != nil || from.After(to) {
			return page, ErrInvalid
		}
	}
	if filter.Limit <= 0 || filter.Limit > 100 {
		filter.Limit = 50
	}
	input := &storedread.Input{}
	input.SetNamespaceId(filter.NamespaceID)
	input.SetIncludeBodies(filter.ID > 0)

	if filter.ToolName != "" {
		input.SetToolName(filter.ToolName)
	}
	if filter.Subject != "" {
		input.SetSubject(filter.Subject)
	}
	if filter.Status != "" {
		input.SetStatus(filter.Status)
	}
	if filter.ID > 0 {
		input.SetId(filter.ID)
	}
	if filter.BeforeID > 0 {
		input.SetBeforeId(filter.BeforeID)
	}
	if filter.From != "" {
		value, err := time.Parse(time.RFC3339, filter.From)
		if err != nil {
			return page, ErrInvalid
		}
		input.SetFrom(value.UTC())
	}
	if filter.To != "" {
		value, err := time.Parse(time.RFC3339, filter.To)
		if err != nil {
			return page, ErrInvalid
		}
		input.SetTo(value.UTC())
	}
	s.queryOnce.Do(func() { s.queryStore, s.queryErr = auditstore.New(s.DB) })
	if s.queryErr != nil {
		return page, s.queryErr
	}
	rows, err := s.queryStore.Read(ctx, input)
	if err != nil {
		return page, err
	}
	for _, row := range rows {
		if len(page.Items) == filter.Limit {
			page.NextID = page.Items[len(page.Items)-1].ID
			break
		}
		event := Event{ID: row.Id, NamespaceID: stringValue(row.NamespaceId), ComponentID: stringValue(row.ComponentId), ToolName: stringValue(row.ToolName), StartedAt: row.StartedAt, Status: stringValue(row.Status), Subject: stringValue(row.JwtSub), ClientIP: stringValue(row.ClientIp), ResponseTruncated: row.ResponseTruncated}
		if row.DurationMs != nil {
			event.DurationMS = int64(*row.DurationMs)
		}
		if filter.ID > 0 {
			event.Request = decodeBody(row.RequestBody, stringValue(row.RequestCompression), 1<<20)
			event.Response = decodeBody(row.ResponseBody, stringValue(row.ResponseCompression), ResponseLimit)
		}
		page.Items = append(page.Items, event)
	}

	if s.Logger != nil {
		page.Dropped, page.Failed = s.Logger.Losses()
	}
	return page, nil
}
func decodeBody(body []byte, compression string, limit int) string {
	var reader io.Reader = bytes.NewReader(body)
	if compression == "gzip" {
		z, err := gzip.NewReader(reader)
		if err != nil {
			return "[unavailable]"
		}
		defer z.Close()
		reader = z
	}
	result, err := io.ReadAll(io.LimitReader(reader, int64(limit)))
	if err != nil {
		return "[unavailable]"
	}
	return string(result)
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
func (s *Service) Close(ctx context.Context) error { return s.queryStore.Close(ctx) }
