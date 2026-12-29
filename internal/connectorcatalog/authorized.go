package connectorcatalog

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/viant/authz/oauth"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	"github.com/viant/datly-studio/internal/namespacevisibility"
	"github.com/viant/datly-studio/internal/publisherguard"
	"github.com/viant/datly-studio/sdk"
	studioauth "github.com/viant/datly-studio/studio/auth/reader"
	connectorget "github.com/viant/datly-studio/studio/connectors/get"
	access "github.com/viant/datly-studio/studio/connectors/store_access"
	stored "github.com/viant/datly-studio/studio/connectors/store_catalog"
	namespaces "github.com/viant/datly-studio/studio/namespaces/store_read"
	"github.com/viant/datly/exec"
	"github.com/viant/datly/spec"
	"github.com/viant/scy/auth/jwt"
	xhandler "github.com/viant/xdatly/handler"
)

type connectorOperation uint8

const (
	browseSchema connectorOperation = iota
	testConnectivity
	executeSQL
)

// Authorized loads server-only connection material only after the exact
// public connector read authorizes the verified principal. The private
// catalog is independently scoped to that principal.
func Authorized(ctx context.Context, session xhandler.Session, claims *jwt.Claims, auth *studioauth.Output, name string, scopeID *string) (*sdk.Connector, error) {
	return resolve(ctx, session, claims, auth, name, browseSchema, nil, scopeID)
}

// ForProbe additionally requires connector edit permission and permits draft
// connectors so a successful test can precede activation.
func ForProbe(ctx context.Context, session xhandler.Session, claims *jwt.Claims, auth *studioauth.Output, name string) (*sdk.Connector, error) {
	return resolve(ctx, session, claims, auth, name, testConnectivity, nil, nil)
}

// ForSQL uses the selected binding and the catalog's existing grants.
func ForSQL(ctx context.Context, session xhandler.Session, claims *jwt.Claims, auth *studioauth.Output, name string, namespaceID, scopeID *string) (*sdk.Connector, error) {
	return resolve(ctx, session, claims, auth, name, executeSQL, namespaceID, scopeID)
}

func resolve(ctx context.Context, session xhandler.Session, claims *jwt.Claims, auth *studioauth.Output, name string, operation connectorOperation, namespaceID, scopeID *string) (*sdk.Connector, error) {
	if claims == nil || auth == nil || auth.Auth == nil || claims.Subject == "" || auth.Auth.Subject != claims.Subject {
		return nil, publisherguard.PublicError(403, "verified Studio principal is required")
	}
	if strings.TrimSpace(name) == "" {
		return nil, publisherguard.PublicError(400, "connector name is required")
	}
	if session == nil || session.Binder() == nil {
		return nil, fmt.Errorf("connector catalog session is required")
	}
	value, found, err := session.Binder().Lookup(ctx, exec.ComponentInvokerKey)
	if err != nil {
		return nil, err
	}
	invoker, ok := value.(exec.ComponentInvoker)
	if !found || !ok {
		return nil, fmt.Errorf("Datly component invoker is unavailable")
	}
	if scopeID != nil {
		if namespaceID != nil && *namespaceID != *scopeID {
			return nil, publisherguard.PublicError(403, "Connector scope does not match the selected namespace")
		}
		ctx, err = ScopedContext(ctx, session, *scopeID)
		if err != nil {
			return nil, err
		}
		row, err := stored.LocalForExplorer(ctx, invoker, claims.Subject, *scopeID, name)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, publisherguard.PublicError(403, "Studio authorization denied")
		}
		if row.Status != "active" {
			return nil, publisherguard.PublicError(400, "Connector must be active before use")
		}
		return stored.Describe(row), nil
	}
	if operation == testConnectivity || operation == executeSQL {
		ctx, err = WithBearer(ctx, session)
		if err != nil {
			return nil, err
		}
	}
	allowGlobalSQL := false
	if operation == executeSQL {
		if namespaceID != nil && namespaceaccess.ValidateResourceOwnership(*namespaceID, "") != nil {
			return nil, publisherguard.PublicError(400, "A valid namespace selection is required")
		}
		allowGlobalSQL = namespacevisibility.IsAdministrator(ctx, claims.Subject)
		if !allowGlobalSQL && namespaceID != nil {
			row, err := namespaces.VisibleActive(ctx, invoker, claims.Subject, *namespaceID)
			if err != nil {
				return nil, err
			}
			allowGlobalSQL = row != nil && namespacevisibility.CanManage(ctx, claims.Subject, row.OwnerId, row.AllowedRolesJson)
		}
	}
	if operation == testConnectivity || (operation == executeSQL && !allowGlobalSQL) {
		guard := &access.Input{}
		guard.SetName(name)
		guard.SetSubject(claims.Subject)
		if operation == testConnectivity {
			guard.SetPermission("manage")
		} else {
			guard.SetPermission("edit")
		}
		value, err = invoker.InvokeComponent(ctx, exec.ComponentRequest{Target: target(reflect.TypeFor[access.ConnectorComponent](), "connector", "GET", "/_studio/connector-store/access"), Input: guard})
		if err != nil {
			return nil, err
		}
		allowed, ok := value.(*access.Output)
		if !ok || allowed == nil || len(allowed.Connectors) != 1 || allowed.Connectors[0] == nil || allowed.Connectors[0].Name != name {
			return nil, publisherguard.PublicError(403, "Studio authorization denied")
		}
	}
	var visible *connectorget.Connector
	if allowGlobalSQL {
		if connectorkey.ValidateName(name) != nil {
			return nil, publisherguard.PublicError(404, "connector not found")
		}
	} else {
		read := &connectorget.ConnectorGetInput{}
		read.SetJwt(claims)
		read.SetAuth(auth)
		read.SetName(name)
		value, err = invoker.InvokeComponent(ctx, exec.ComponentRequest{Target: target(reflect.TypeFor[connectorget.ConnectorComponent](), "connector", "POST", "/v1/studio/sdk/connectors.get"), Input: read})
		if err != nil {
			return nil, err
		}
		output, ok := value.(*connectorget.ConnectorGetOutput)
		if !ok || output == nil || output.Item == nil || output.Item.Name != name {
			return nil, fmt.Errorf("connector access reader returned %T without matching row", value)
		}
		visible = output.Item
		if operation == browseSchema && visible.Status != "active" {
			return nil, publisherguard.PublicError(400, "connector must be active before browsing schema")
		}
	}
	read := &stored.Input{}
	read.SetName(name)
	read.SetQuery("")
	if operation == browseSchema {
		read.SetStatus("active")
	} else {
		read.SetStatus("")
	}
	read.SetOwnerId("")
	read.SetDriver("")
	read.SetSubject(claims.Subject)
	// A SQL grant applies to the exact global binding only.
	// The exact global connectivity target already passed the edit guard.
	read.SetScoped(!allowGlobalSQL && operation != testConnectivity)
	read.SetPageLimit(2)
	read.SetPageOffset(0)
	value, err = invoker.InvokeComponent(ctx, exec.ComponentRequest{Target: target(reflect.TypeFor[stored.ConnectorComponent](), "connector", "GET", "/_studio/connector-store/catalog"), Input: read})
	if err != nil {
		return nil, err
	}
	page, ok := value.(*stored.Output)
	if allowGlobalSQL && ok && page != nil && len(page.Connectors) == 0 {
		return nil, publisherguard.PublicError(404, "connector not found")
	}
	if !ok || page == nil || len(page.Connectors) != 1 || page.Connectors[0] == nil {
		return nil, fmt.Errorf("connector private catalog returned %T without one matching row", value)
	}
	row := page.Connectors[0]
	if row.ScopeId != "" || row.Name != name || (visible != nil && (row.OwnerId != visible.OwnerId || row.Driver != visible.Driver || row.Status != visible.Status)) {
		return nil, fmt.Errorf("connector private catalog identity changed")
	}
	connector := &sdk.Connector{Name: row.Name, Driver: row.Driver, OwnerID: row.OwnerId, Status: row.Status,
		ETag: row.Etag, Options: append([]byte(nil), row.OptionsJson...)}
	if row.DsnTemplate != nil {
		connector.DSNTemplate = *row.DsnTemplate
	}
	if row.SecretRef != nil {
		connector.SecretRef = *row.SecretRef
	}
	return connector, nil
}

func target(holder reflect.Type, name, method, path string) exec.ComponentTarget {
	return exec.ComponentTarget{Component: spec.Key{Kind: spec.KindComponent, Scope: holder.PkgPath(), Name: name}, Route: spec.RouteRef{Method: method, Path: path}}
}

func ScopedContext(ctx context.Context, session xhandler.Session, scope string) (context.Context, error) {
	if scope == "" {
		return ctx, publisherguard.PublicError(400, "local connector scopeId is required")
	}
	return WithBearer(ctx, session)
}

// WithBearer binds the verified request credential for provider role resolution.
func WithBearer(ctx context.Context, session xhandler.Session) (context.Context, error) {
	var headers struct {
		Authorization string `bind:"kind=header,in=Authorization"`
	}
	if err := session.Binder().Bind(ctx, &headers); err != nil {
		return ctx, err
	}
	return oauth.WithBearer(ctx, strings.TrimPrefix(headers.Authorization, "Bearer ")), nil
}
