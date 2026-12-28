package bffauth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/viant/datly-studio/sdk"
	"golang.org/x/oauth2"
)

// The host's requestIDs middleware supplies the correlation ID. Never log
// request URLs, headers, cookie values, provider bodies or raw error strings.
func logAuthFailure(ctx context.Context, requestID, operation, phase string, status int, started time.Time, cause error) {
	fields := []any{"operation", operation, "phase", phase, "status", status, "requestId", requestID, "elapsedMs", time.Since(started).Milliseconds()}
	var types []string
	for e := cause; e != nil && len(types) < 8; e = errors.Unwrap(e) {
		types = append(types, fmt.Sprintf("%T", e))
	}
	if len(types) > 0 {
		fields = append(fields, "causeTypes", types)
	}
	var provider *oauth2.RetrieveError
	if errors.As(cause, &provider) {
		if provider.Response != nil {
			fields = append(fields, "providerStatus", provider.Response.StatusCode)
		}
		switch provider.ErrorCode {
		case "invalid_grant", "invalid_client", "unauthorized_client", "temporarily_unavailable", "server_error", "invalid_request", "invalid_scope":
			fields = append(fields, "providerCode", provider.ErrorCode)
		}
	}
	switch {
	case errors.Is(cause, context.Canceled):
		fields = append(fields, "canceled", true)
	case errors.Is(cause, context.DeadlineExceeded):
		fields = append(fields, "timeout", true)
	}
	slog.WarnContext(ctx, "Studio authentication failed", fields...)
}

func logSessionFailure(ctx context.Context, requestID, operation string, started time.Time, err error) {
	var failure *sdk.Error
	// A normal anonymous request or expired local session is not an outage.
	if !errors.As(err, &failure) {
		return
	}
	phase := "session_lookup"
	switch failure.Message {
	case "identity token refresh failed", "sign in required":
		phase = "token_refresh"
	case "identity refresh unavailable":
		phase = "lease_acquire"
	case "identity refresh is in progress":
		phase = "lease_wait"
	case "refreshed identity token was rejected":
		phase = "token_verification"
	case "identity session update failed":
		phase = "session_commit"
	}
	status, _ := sessionErrorResponse(err)
	logAuthFailure(ctx, requestID, operation, phase, status, started, err)
}
