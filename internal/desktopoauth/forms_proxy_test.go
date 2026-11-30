package desktopoauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

func nativeFormFixture() url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "client_id": {"client-fixture"}, "code": {"code-secret-fixture"}, "redirect_uri": {"http://127.0.0.1:32123/oauth/callback"}, "code_verifier": {strings.Repeat("v", 43)}, "resource": {"https://studio.example.invalid/mcp/desktop/019aabb0-0000-7000-8000-000000000009"}}
}
func formRequestFixture(path, raw string) *http.Request {
	r := httptest.NewRequest("POST", path, strings.NewReader(raw))
	r.RemoteAddr = "192.0.2.9:44001"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}
func formHandlerFixture(t *testing.T, call func(context.Context, string, any) ([]byte, error)) *FormHandler {
	t.Helper()
	h, e := NewFormHandler(testStation, "https://studio.example.invalid", coreFixture{"core", call}, fixtureSources(t))
	if e != nil {
		t.Fatal(e)
	}
	return h
}
func tokenEnvelopeFixture() []byte {
	return envelope(200, nativeToken{base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{71}, 32)), "Bearer", 3600, "vf:mcp"}, nil)
}
func TestOAuthFormProxyPreservesNativeBindingAndSecretBoundary(t *testing.T) {
	calls := 0
	h := formHandlerFixture(t, func(ctx context.Context, route string, payload any) ([]byte, error) {
		calls++
		raw, _ := json.Marshal(payload)
		var in struct {
			RequestID string            `json:"request_id"`
			StationID string            `json:"station_id"`
			Form      map[string]string `json:"form"`
			Source    string            `json:"source_rate_key"`
		}
		if json.Unmarshal(raw, &in) != nil {
			t.Fatal("bad envelope")
		}
		id, e := uuid.Parse(in.RequestID)
		if e != nil || id.Version() != 7 || in.StationID != testStation || len(in.Source) != 64 || route != "/internal/identity/desktop-oauth/v1/token" || len(in.Form) != 6 {
			t.Fatal("untrusted service envelope")
		}
		for key, v := range nativeFormFixture() {
			if in.Form[key] != v[0] {
				t.Fatal("native form changed")
			}
		}
		return tokenEnvelopeFixture(), nil
	})
	r := formRequestFixture(TokenPath, nativeFormFixture().Encode())
	r.Header.Set("X-User-Id", "must-not-forward")
	r.Header.Set("X-Forwarded-For", "203.0.113.88")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var token nativeToken
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &token) != nil || token.AccessToken == "" || calls != 1 || strings.Contains(w.Body.String(), "code-secret-fixture") || strings.Contains(w.Body.String(), "must-not-forward") {
		t.Fatal("unsafe token response", w.Code)
	}
	for _, header := range []string{"Cache-Control", "Referrer-Policy", "X-Content-Type-Options"} {
		if w.Header().Get(header) == "" {
			t.Fatal("security header missing")
		}
	}
}

func TestOAuthFormProxyMalformedInputConsumesSourceWithoutIdentity(t *testing.T) {
	changes := []func(*http.Request){
		func(r *http.Request) { r.URL.RawQuery = "token=must-not-merge" },
		func(r *http.Request) { r.Header.Add("Content-Type", "application/x-www-form-urlencoded") },
		func(r *http.Request) { r.Header.Set("Content-Type", "application/json") },
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer public-secret") },
		func(r *http.Request) { r.Header.Set("Cookie", "admin=public-secret") },
		func(r *http.Request) { r.Header.Set("Origin", "https://other.example.invalid") },
		func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") },
	}
	calls := 0
	h := formHandlerFixture(t, func(_ context.Context, _ string, payload any) ([]byte, error) {
		calls++
		raw, _ := json.Marshal(payload)
		var in struct {
			Form map[string]string `json:"form"`
		}
		_ = json.Unmarshal(raw, &in)
		if len(in.Form) != 1 || in.Form[invalidFormField] != "true" {
			t.Fatal("invalid request forwarded secrets")
		}
		return envelope(400, protocolError{"invalid_request", "must-not-leak"}, nil), nil
	})
	for _, change := range changes {
		r := formRequestFixture(TokenPath, nativeFormFixture().Encode())
		change(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 || strings.Contains(w.Body.String(), "must-not-leak") {
			t.Fatal("invalid request accepted", w.Code)
		}
	}
	for _, raw := range []string{"", nativeFormFixture().Encode() + "&code=duplicate", nativeFormFixture().Encode() + "&unknown=x", strings.Repeat("x", 17<<10), `{"token":"not-a-form"}`, strings.Replace(nativeFormFixture().Encode(), "studio.example.invalid", "other.example.invalid", 1)} {
		r := formRequestFixture(TokenPath, raw)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatal("malformed body accepted", w.Code)
		}
	}
	if calls != len(changes)+6 {
		t.Fatal("source quota skipped", calls)
	}
	for _, path := range []string{TokenPath + "/", RevokePath + "/"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, formRequestFixture(path, "x"))
		if w.Code != 404 {
			t.Fatal("path alias accepted")
		}
	}
}

func TestOAuthFormProxyStrictResponseAndRevocation(t *testing.T) {
	for _, raw := range [][]byte{
		envelope(200, map[string]any{"access_token": "secret", "refresh_token": "secret"}, nil),
		envelope(200, map[string]any{"access_token": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{71}, 32)), "token_type": "Bearer", "expires_in": 3600, "scope": "vf:mcp", "refresh_token": "secret"}, nil),
		envelope(200, nativeToken{base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{71}, 32)), "Bearer", 3600, "vf:mcp"}, "https://other.example.invalid"),
		[]byte(`{"status":200,"status":200,"body":{},"redirect_uri":null}`),
		envelope(500, protocolError{"temporarily_unavailable", "secret"}, nil),
	} {
		h := formHandlerFixture(t, func(context.Context, string, any) ([]byte, error) { return raw, nil })
		w := httptest.NewRecorder()
		h.ServeHTTP(w, formRequestFixture(TokenPath, nativeFormFixture().Encode()))
		if w.Code != 503 || strings.Contains(w.Body.String(), "secret") {
			t.Fatal("unsafe response escaped", w.Code)
		}
	}
	h := formHandlerFixture(t, func(_ context.Context, route string, _ any) ([]byte, error) {
		if route != "/internal/identity/desktop-oauth/v1/revoke" {
			t.Fatal("wrong revoke route")
		}
		return envelope(200, struct{}{}, nil), nil
	})
	for range 2 {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, formRequestFixture(RevokePath, "client_id=fixture&token=secret-token&token_type_hint=access_token"))
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "{}" {
			t.Fatal("revoke not empty and idempotent", w.Code)
		}
	}
	for _, raw := range [][]byte{envelope(200, map[string]string{"token": "secret"}, nil), envelope(200, nil, nil)} {
		if _, _, e := formResponse(raw, "revoke"); e == nil {
			t.Fatal("revoke returned credentials")
		}
	}
}

func TestOAuthFormProxyDependencyFailureNoRetryAndRatePrecedence(t *testing.T) {
	for _, entry := range []struct {
		err    error
		status int
	}{{serviceidentity.ErrRateLimited, 429}, {serviceidentity.ErrUnavailable, 503}, {serviceidentity.ErrDenied, 503}, {errors.New("secret-do-not-echo"), 503}} {
		calls := 0
		h := formHandlerFixture(t, func(context.Context, string, any) ([]byte, error) { calls++; return nil, entry.err })
		w := httptest.NewRecorder()
		h.ServeHTTP(w, formRequestFixture(TokenPath, nativeFormFixture().Encode()))
		if w.Code != entry.status || calls != 1 || strings.Contains(w.Body.String(), "secret-do-not-echo") {
			t.Fatal("retried token or leaked dependency error", w.Code, calls)
		}
	}
	for _, status := range []int{429, 503} {
		h := formHandlerFixture(t, func(context.Context, string, any) ([]byte, error) {
			return envelope(status, protocolError{"temporarily_unavailable", "secret"}, nil), nil
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, formRequestFixture(TokenPath, "invalid"))
		if w.Code != status {
			t.Fatal("syntax error hid source limit or dependency", w.Code)
		}
		if status == 429 && w.Header().Get("Retry-After") != "60" {
			t.Fatal("wrong public retry")
		}
	}
}
