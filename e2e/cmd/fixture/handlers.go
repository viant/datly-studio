package main

import (
	"context"
	"fmt"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/e2e/handlers"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	runtimehost "github.com/viant/datly-studio/runtime/host"
	"github.com/viant/datly/runtime/registry"
)

func linkedHandlers() map[string][]runtimehost.HandlerPackage {
	id := namespaceaccess.ID("owner", "composed")
	result := map[string][]runtimehost.HandlerPackage{}
	for _, rev := range []uint64{1, 2, 3} {
		result[id] = append(result[id], runtimehost.HandlerPackage{
			Namespace: "composed", Policy: authz.NamedReference{Resource: authz.Resource{Tenant: "studio-e2e", Kind: "policy", ID: "fixture-viewers", Version: "logical"}, Revision: 1}, OwnerID: "owner", Package: handlers.Package, Revision: rev, Fingerprint: fmt.Sprintf("fixture-%d", rev),
			Authorize: func(ctx context.Context, policy authz.NamedReference, name, action string) error { return ctx.Err() },
			Verify: func(ctx context.Context, name string, _ []*registry.RegisteredComponent) error {
				if rev == 3 {
					return fmt.Errorf("synthetic incompatible contract")
				}
				return ctx.Err()
			},
		})
	}
	return result
}
