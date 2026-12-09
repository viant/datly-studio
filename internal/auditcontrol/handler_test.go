package auditcontrol

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/viant/authz"
	"github.com/viant/bindly"
	"github.com/viant/datly-studio/audit"
	studioauth "github.com/viant/datly-studio/studio/auth/reader"
	"github.com/viant/scy/auth/jwt"
	xhandler "github.com/viant/xdatly/handler"
	xresponse "github.com/viant/xdatly/response"
)

type auditTestSession struct{ xhandler.Session }

func (auditTestSession) Binder() xhandler.Binder { return auditTestBinder{} }

type auditTestBinder struct{ xhandler.Binder }

func (auditTestBinder) Bind(context.Context, any, ...bindly.BindOption) error { return nil }

type failingIdentity struct{ err error }

func (p failingIdentity) Resolve(context.Context) (authz.Facts, error) {
	return authz.Facts{}, p.err
}

func TestAuditErrorsPreserveAuthorityOutcome(t *testing.T) {
	claims := &jwt.Claims{}
	claims.Subject = "synthetic-auditor"
	enabled := true
	namespace := "synthetic"
	testCases := []struct {
		name string
		err  error
		code int
	}{
		{"permission denied", authz.ErrDenied, http.StatusForbidden},
		{"authority unavailable", authz.ErrUnavailable, http.StatusServiceUnavailable},
		{"deadline exceeded", context.DeadlineExceeded, http.StatusGatewayTimeout},
		{"canceled", context.Canceled, 499},
	}
	for _, operation := range []string{"status", "list", "export", "configure"} {
		for _, tt := range testCases {
			t.Run(operation+"/"+tt.name, func(t *testing.T) {
				ctx := audit.WithService(t.Context(), &audit.Service{
					Provider: failingIdentity{fmt.Errorf("synthetic private detail: %w", tt.err)},
				})
				input := &Input{
					Jwt: claims, NamespaceId: &namespace, Enabled: &enabled,
					Auth: &studioauth.Output{Auth: &studioauth.AuthContext{Subject: claims.Subject}},
				}
				output := &Output{}
				err := (&Handler{Operation: operation}).Exec(ctx, auditTestSession{}, input, output)
				if !errors.Is(err, tt.err) || output.Response != nil {
					t.Fatalf("expected preserved error %v and no audit response, got %v, %+v", tt.err, err, output)
				}
				var responseErr *xresponse.Error
				if !errors.As(err, &responseErr) || responseErr.Code != tt.code || strings.Contains(err.Error(), "synthetic private detail") {
					t.Fatalf("expected safe status %d, got %v", tt.code, err)
				}
			})
		}
	}
}
