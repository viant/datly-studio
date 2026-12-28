package bffauth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func authLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &log
}

func TestCallbackDoesNotConsumeNewerLogin(t *testing.T) {
	for _, native := range []bool{false, true} {
		t.Run(map[bool]string{true: "identity", false: "bff"}[native], func(t *testing.T) {
			logs := authLog(t)
			const origin = "http://127.0.0.1:18192"
			calls := 0
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"opaque","id_token":"id-2","refresh_token":"new","token_type":"Bearer"}`))
			}))
			defer provider.Close()
			sessions, err := New(Config{Issuer: "https://identity.example", Audience: "studio-web"}, identityVerifier{})
			if err != nil {
				t.Fatal(err)
			}
			login, err := NewLogin(LoginConfig{OAuth: oauth2.Config{ClientID: "studio-web", RedirectURL: origin + callbackPath, Scopes: []string{"openid"}, Endpoint: oauth2.Endpoint{AuthURL: provider.URL + "/authorize", TokenURL: provider.URL + "/token"}}, CookieKey: bytes.Repeat([]byte{7}, 32), UseIDToken: native, AllowedOrigin: origin}, sessions)
			if err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			var handler http.Handler = mux
			if native {
				handler, err = login.DatlyHTTP()
			} else {
				err = login.Register(mux)
			}
			if err != nil {
				t.Fatal(err)
			}
			jar, _ := cookiejar.New(nil)
			get := func(path string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, origin+path, nil)
				req.Header.Set("Accept", "text/html")
				req.Header.Set("X-Request-ID", "test-callback")
				for _, c := range jar.Cookies(req.URL) {
					req.AddCookie(c)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				jar.SetCookies(req.URL, w.Result().Cookies())
				return w
			}
			start := func() string {
				w := get(loginPath)
				u, err := url.Parse(w.Header().Get("Location"))
				if err != nil || w.Code != 302 || u.Query().Get("state") == "" {
					t.Fatal("login failed to start")
				}
				return callbackPath + "?code=synthetic-code&state=" + url.QueryEscape(u.Query().Get("state"))
			}
			older, newer := start(), start()
			if w := get(older); w.Code != 401 || calls != 0 {
				t.Fatalf("old callback status=%d exchanges=%d", w.Code, calls)
			}
			if w := get(newer); w.Code != 303 || calls != 1 {
				t.Fatalf("new callback status=%d exchanges=%d", w.Code, calls)
			}
			w := get(newer)
			if w.Code != 401 || calls != 1 || strings.Contains(w.Body.String(), "synthetic-code") {
				t.Fatal("replay must fail without a token exchange or exposing callback parameters")
			}
			for _, marker := range []string{"state_cookie_missing", "state_mismatch", "test-callback", "elapsedMs"} {
				if !strings.Contains(logs.String(), marker) {
					t.Fatalf("missing callback diagnostic %s", marker)
				}
			}
			if strings.Contains(logs.String(), "synthetic-code") || strings.Contains(logs.String(), strings.Split(newer, "state=")[1]) {
				t.Fatal("callback parameter leaked")
			}
			if !native && (!strings.Contains(w.Body.String(), `href="`+loginPath+`"`) || w.Header().Get("Cache-Control") != "no-store") {
				t.Fatal("missing sign-in recovery on expired callback")
			}
		})
	}
}

func TestRefreshFailureSessionEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
		want   int
	}{
		{"revoked", 400, "invalid_grant", 401}, {"misconfigured", 401, "invalid_client", 503}, {"outage", 503, "temporarily_unavailable", 503}, {"ambiguous", 500, "invalid_grant", 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"error":"` + tc.code + `","error_description":"private-detail"}`))
			}))
			defer provider.Close()
			sessions, err := New(Config{Issuer: "https://identity.example", Audience: "studio-web"}, identityVerifier{})
			if err != nil {
				t.Fatal(err)
			}
			login, err := NewLogin(LoginConfig{OAuth: oauth2.Config{ClientID: "studio-web", RedirectURL: "http://127.0.0.1" + callbackPath, Scopes: []string{"openid"}, Endpoint: oauth2.Endpoint{AuthURL: provider.URL + "/authorize", TokenURL: provider.URL + "/token", AuthStyle: oauth2.AuthStyleInParams}}, CookieKey: bytes.Repeat([]byte{8}, 32)}, sessions)
			if err != nil {
				t.Fatal(err)
			}
			id, _, _, err := sessions.ExchangeIDToken(context.Background(), "id-1", "refresh-1")
			if err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			sessions.Register(mux)
			req := httptest.NewRequest(http.MethodGet, "/v1/studio/auth/me", nil)
			req.AddCookie(&http.Cookie{Name: DefaultCookieName, Value: id})
			w := httptest.NewRecorder()
			logs := authLog(t)
			req.Header.Set("X-Request-ID", "test-session")
			mux.ServeHTTP(w, req)
			for _, marker := range []string{"token_refresh", "test-session", "elapsedMs", "providerStatus", tc.code} {
				if !strings.Contains(logs.String(), marker) {
					t.Fatalf("missing refresh diagnostic %s", marker)
				}
			}
			for _, secret := range []string{id, "refresh-1", "private-detail"} {
				if strings.Contains(logs.String(), secret) {
					t.Fatal("credential or provider response leaked")
				}
			}
			if w.Code != tc.want || calls != 1 || strings.Contains(w.Body.String(), "private-detail") || len(w.Result().Cookies()) != 0 {
				t.Fatalf("session status=%d want %d exchanges=%d", w.Code, tc.want, calls)
			}
			_, err = login.freshIdentitySession(context.Background(), id)
			var providerErr *oauth2.RetrieveError
			if !errors.As(err, &providerErr) || providerErr.ErrorCode != tc.code || strings.Contains(err.Error(), "private-detail") {
				t.Fatal("lost or exposed provider failure")
			}
		})
	}
}
