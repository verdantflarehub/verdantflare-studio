package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestStyleProxy(t *testing.T) {
	const origin = "https://studio.example"
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/styles/update" || r.Header.Get("X-User-Id") == "" || r.Header.Get("X-Organization-Id") == "" || r.Header.Get("Authorization") != "Bearer internal" || r.Header.Get("Cookie") != "" {
			t.Error("wrong scope or proxy path")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(409)
		w.Write([]byte(`{"code":"version_conflict","current_version":2}`))
	}))
	defer proxy.Close()
	router, s := NewServer(bearerStation(t, "fixture"), origin, fstest.MapFS{})
	s.EnableImage(router, ImageConfig{proxy.URL, "internal"})
	s.saveSession(context.Background(), "valid", "fixture")
	for _, tc := range []struct {
		action, site, sid, proof, subject string
		status                            int
	}{
		{"update", origin, "valid", "1", "", 409},
		{"update", origin, "missing", "1", "", 401},
		{"update", origin, "valid", "", "", 403},
		{"update", "https://other.example", "valid", "1", "", 403},
		{"update", origin, "valid", "1", "forged", 403},
		{"update?token=bad", origin, "valid", "1", "", 403},
	} {
		req := httptest.NewRequest("POST", "/api/image/styles/"+tc.action, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", tc.site)
		req.Header.Set("X-Style-Request", tc.proof)
		req.Header.Set("X-User-Id", tc.subject)
		req.AddCookie(&http.Cookie{Name: cookieName, Value: tc.sid})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.status || tc.status == 409 && !strings.Contains(w.Body.String(), "current_version") {
			t.Fatalf("%+v got %d %s", tc, w.Code, w.Body.String())
		}
	}
}
