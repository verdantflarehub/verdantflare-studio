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

func TestLocalMemberSameOriginBrowserBoundary(t *testing.T) {
	var calls atomic.Int64
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/identity/member-activation/v1" {
			if r.Header.Get("Authorization") != "" {
				t.Error("anonymous activation inherited browser credential")
			}
			var in map[string]string
			if json.NewDecoder(r.Body).Decode(&in) != nil || len(in) != 3 {
				t.Error("activation fields changed")
			}
			w.WriteHeader(201)
			w.Write([]byte(`{"activated":true,"username":"member"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer controlled-browser-session" {
			t.Error("wrong actor forwarded")
		}
		if r.URL.Path == "/identity/local-members/v1" {
			if r.Method == "GET" {
				if r.URL.Query().Get("limit") != "50" {
					t.Error("bounded page missing")
				}
				w.Write([]byte(`{"items":[]}`))
				return
			}
			if r.Header.Get("Idempotency-Key") == "" {
				t.Error("creation key missing")
			}
			w.WriteHeader(201)
			w.Write([]byte(`{"created":true}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/disable") || strings.HasSuffix(r.URL.Path, "/activation") {
			if r.Header.Get("If-Match") != `"1"` {
				t.Error("revision missing")
			}
			w.Write([]byte(`{"created":false}`))
			return
		}
		t.Error("unexpected Core target")
		w.WriteHeader(404)
		w.Write([]byte(`{}`))
	}))
	defer core.Close()
	station, err := application.NewStation(core.URL)
	if err != nil {
		t.Fatal(err)
	}
	router, server := NewServer(station, "https://studio.example.invalid", nil)
	server.saveSession(context.Background(), "member-browser-cookie", "controlled-browser-session")
	call := func(method, path, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: cookieName, Value: "member-browser-cookie"})
		r.Header.Set("Origin", "https://studio.example.invalid")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/json")
		if path == "/studio/local-members/v1" && method == "POST" {
			r.Header.Set("Idempotency-Key", "9e86f276-fadc-486c-9351-578bb5531e25")
		}
		if strings.HasSuffix(path, "/disable") || strings.HasSuffix(path, "/activation") {
			r.Header.Set("If-Match", `"1"`)
		}
		if mutate != nil {
			mutate(r)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	id := "019abd45-1234-7123-8123-123456789abc"
	for _, req := range []struct {
		method, path, body string
		status             int
	}{{"GET", "/studio/local-members/v1", "", 200}, {"POST", "/studio/local-members/v1", `{"username":"member"}`, 201}, {"POST", "/studio/local-members/v1/" + id + "/activation", "{}", 200}, {"POST", "/studio/local-members/v1/" + id + "/disable", "{}", 200}, {"POST", "/studio/member-activation/v1", `{"username":"member","activation_code":"test-only","password":"test-only"}`, 201}} {
		w := call(req.method, req.path, req.body, nil)
		if w.Code != req.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("valid route failed", req.path, w.Code)
		}
	}
	for _, test := range []struct {
		name, body string
		mutate     func(*http.Request)
	}{
		{"foreign-origin", `{"username":"member"}`, func(r *http.Request) { r.Header.Set("Origin", "https://untrusted.invalid") }},
		{"missing-origin", `{"username":"member"}`, func(r *http.Request) { r.Header.Del("Origin") }},
		{"duplicate-origin", `{"username":"member"}`, func(r *http.Request) { r.Header.Add("Origin", "https://studio.example.invalid") }},
		{"bearer", `{"username":"member"}`, func(r *http.Request) { r.Header.Set("Authorization", "Bearer not-a-browser") }},
		{"forged-org", `{"username":"member"}`, func(r *http.Request) { r.Header.Set("X-Organization-Id", id) }},
		{"extra-role", `{"username":"member","role":"admin"}`, nil},
		{"duplicate-field", `{"username":"one","username":"two"}`, nil},
		{"missing-cookie", `{"username":"member"}`, func(r *http.Request) { r.Header.Del("Cookie") }},
		{"duplicate-cookie", `{"username":"member"}`, func(r *http.Request) { r.AddCookie(&http.Cookie{Name: cookieName, Value: "second"}) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := calls.Load()
			w := call("POST", "/studio/local-members/v1", test.body, test.mutate)
			if w.Code < 400 || calls.Load() != before {
				t.Fatal("browser boundary forwarded invalid request", w.Code)
			}
		})
	}
}
