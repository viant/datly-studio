package store_catalog

import (
	"context"
	"errors"
	"fmt"
	"github.com/viant/datly-studio/internal/connectorkey"
	"reflect"
	"strings"

	"github.com/viant/datly-studio/internal/namespacevisibility"
	"github.com/viant/datly-studio/sdk"
	"github.com/viant/datly/exec"
	"github.com/viant/datly/spec"
)

// LocalForEdit selects only the requested binding, including drafts. The catalog
// checks connector edit authority in that namespace before releasing its row.
func LocalForEdit(ctx context.Context, invoker exec.ComponentInvoker, subject, scope, name string) (*StoredConnector, error) {
	if subject == "" || scope == "" || name == "" {
		return nil, ErrLocalEditDenied
	}
	in := &Input{}
	in.SetScopeId(scope)
	key, err := connectorkey.Local(scope, name)
	if err != nil {
		return nil, ErrLocalEditDenied
	}
	in.SetName(key)
	in.SetLogicalName(name)
	in.SetQuery("")
	in.SetStatus("")
	in.SetOwnerId("")
	in.SetDriver("")
	in.SetSubject(subject)
	in.SetScoped(true)
	in.SetPageLimit(2)
	in.SetPageOffset(0)
	target := exec.ComponentTarget{
		Component: spec.Key{Kind: spec.KindComponent, Scope: reflect.TypeFor[ConnectorComponent]().PkgPath(), Name: "connector"},
		Route:     spec.RouteRef{Method: "GET", Path: "/_studio/connector-store/catalog"},
	}
	value, err := invoker.InvokeComponent(ctx, exec.ComponentRequest{Target: target, Input: in})
	if err != nil {
		return nil, err
	}
	out, ok := value.(*Output)
	if !ok || out == nil {
		return nil, fmt.Errorf("unexpected connector catalog output %T", value)
	}
	if len(out.Connectors) != 1 {
		return nil, ErrLocalEditDenied
	}
	row := out.Connectors[0]
	if row == nil || row.ScopeId != scope || row.Name != name || row.NamespaceOwner == nil || !namespacevisibility.CanManage(ctx, subject, *row.NamespaceOwner, row.NamespaceGrants) {
		return nil, ErrLocalEditDenied
	}
	return row, nil
}

var ErrLocalEditDenied = errors.New("Studio authorization denied")

func Describe(row *StoredConnector) *sdk.Connector {
	item := &sdk.Connector{ScopeID: row.ScopeId, Name: row.Name, Driver: row.Driver, OwnerID: row.OwnerId,
		Status: row.Status, Options: append([]byte(nil), row.OptionsJson...),
		ETag: row.Etag, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		LastTestedAt: row.LastTestedAt}
	if row.DsnTemplate != nil {
		item.DSNTemplate = *row.DsnTemplate
		item.DSNConfigured = strings.TrimSpace(item.DSNTemplate) != ""
	}
	if row.SecretRef != nil {
		item.SecretRef = *row.SecretRef
		item.SecretConfigured = strings.TrimSpace(item.SecretRef) != ""
	}
	if row.Description != nil {
		item.Description = *row.Description
	}
	if row.LastTestStatus != nil {
		item.LastTestStatus = *row.LastTestStatus
	}
	if row.LastTestErrorCode != nil {
		item.LastTestErrorCode = *row.LastTestErrorCode
	}

	return item
}
