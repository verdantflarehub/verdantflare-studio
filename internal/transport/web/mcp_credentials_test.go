package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/application"
)

func TestSelfMCPCredentialBrowserBoundary(t *testing.T) {
	var calls atomic.Int64
	id := "019abd45-1234-7123-8123-123456789abc"
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer browser-owned-session" {
			t.Error("wrong identity forwarded")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			if r.URL.Path != "/identity/mcp-credentials/v1" {
				t.Error("wrong upstream path")
			}
			w.Write([]byte(`{"items":[]}`))
			return
		}
		if r.URL.Path == "/identity/mcp-credentials/v1" {
			if r.Header.Get("Idempotency-Key") != id {
				t.Error("missing key")
			}
			var in map[string]any
			if json.NewDecoder(r.Body).Decode(&in) != nil || len(in) != 3 {
				t.Error("wrong request")
			}
			w.WriteHeader(201)
			w.Write([]byte(`{"created":true}`))
			return
		}
		if r.URL.Path == "/identity/mcp-credentials/v1/"+id+"/secret" {
			if r.Header.Get("If-Match") != "" || r.Header.Get("Idempotency-Key") != "" {
				t.Error("secret reveal forwarded forbidden conditional/idempotency headers")
			}
			w.Write([]byte(`{"credential_id":"` + id + `","secret":"` + strings.Repeat("K", 43) + `"}`))
			return
		}
		if r.Header.Get("If-Match") != `"1"` {
			t.Error("revision not forwarded")
		}
		w.Write([]byte(`{"revoked":true}`))
	}))
	defer core.Close()
	station, err := application.NewStation(core.URL)
	if err != nil {
		t.Fatal(err)
	}
	router, server := NewServer(station, "https://studio.example.invalid", nil)
	server.saveSession(context.Background(), "browser-cookie", "browser-owned-session")
	call := func(method, path, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: cookieName, Value: "browser-cookie"})
		r.Header.Set("Origin", "https://studio.example.invalid")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		if method == "POST" {
			r.Header.Set("Content-Type", "application/json")
			if strings.HasSuffix(path, "/revoke") {
				r.Header.Set("If-Match", `"1"`)
			} else if !strings.HasSuffix(path, "/secret") && !strings.HasSuffix(path, "/probe") {
				r.Header.Set("Idempotency-Key", id)
			}
		}
		if mutate != nil {
			mutate(r)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/studio/mcp-credentials/v1", "", nil); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("list failed", w.Code)
	}
	body := `{"label":"WorkBuddy","client_id":"workbuddy","ttl_days":30}`
	if w := call("POST", "/studio/mcp-credentials/v1", body, nil); w.Code != 201 {
		t.Fatal("create failed", w.Code)
	}
	if w := call("POST", "/studio/mcp-credentials/v1/"+id+"/revoke", "{}", nil); w.Code != 200 {
		t.Fatal("revoke failed", w.Code)
	}
	if w := call("POST", "/studio/mcp-credentials/v1/"+id+"/secret", "{}", nil); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), strings.Repeat("K", 43)) {
		t.Fatal("secret reveal failed", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		name, method, path, body string
		mutate                   func(*http.Request)
	}{
		{"foreign-origin", "POST", "/studio/mcp-credentials/v1", body, func(r *http.Request) { r.Header.Set("Origin", "https://foreign.invalid") }},
		{"missing-origin", "POST", "/studio/mcp-credentials/v1", body, func(r *http.Request) { r.Header.Del("Origin") }},
		{"bearer", "GET", "/studio/mcp-credentials/v1", "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer borrowed") }},
		{"spoof", "GET", "/studio/mcp-credentials/v1", "", func(r *http.Request) { r.Header.Set("X-User-Id", id) }},
		{"cookie-duplicate", "GET", "/studio/mcp-credentials/v1", "", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: cookieName, Value: "second"}) }},
		{"query", "GET", "/studio/mcp-credentials/v1?user_id=forged", "", nil},
		{"duplicate-key", "POST", "/studio/mcp-credentials/v1", `{"label":"one","label":"two","client_id":"workbuddy","ttl_days":30}`, nil},
		{"unknown-key", "POST", "/studio/mcp-credentials/v1", `{"label":"one","client_id":"workbuddy","ttl_days":30,"role":"admin"}`, nil},
		{"revoke-body", "POST", "/studio/mcp-credentials/v1/" + id + "/revoke", `{"user_id":"forged"}`, nil},
		{"secret-foreign-origin", "POST", "/studio/mcp-credentials/v1/" + id + "/secret", `{}`, func(r *http.Request) { r.Header.Set("Origin", "https://foreign.invalid") }},
		{"secret-missing-origin", "POST", "/studio/mcp-credentials/v1/" + id + "/secret", `{}`, func(r *http.Request) { r.Header.Del("Origin") }},
		{"secret-bearer", "POST", "/studio/mcp-credentials/v1/" + id + "/secret", `{}`, func(r *http.Request) { r.Header.Set("Authorization", "Bearer borrowed") }},
		{"secret-if-match", "POST", "/studio/mcp-credentials/v1/" + id + "/secret", `{}`, func(r *http.Request) { r.Header.Set("If-Match", `"1"`) }},
		{"secret-idempotency", "POST", "/studio/mcp-credentials/v1/" + id + "/secret", `{}`, func(r *http.Request) { r.Header.Set("Idempotency-Key", id) }},
		{"secret-query", "POST", "/studio/mcp-credentials/v1/" + id + "/secret?x=1", `{}`, nil},
		{"secret-extra-field", "POST", "/studio/mcp-credentials/v1/" + id + "/secret", `{"secret":"x"}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.Load()
			w := call(tc.method, tc.path, tc.body, tc.mutate)
			if w.Code < 400 || calls.Load() != before {
				t.Fatal("invalid request reached Core", w.Code)
			}
		})
	}
}
