package desktopoauth

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOAuthDecisionFormFailureNavigationBeforeBodyAndPanic(t *testing.T) {
	core, _ := NewOAuthBrowserClient(testStation, "https://studio.example.invalid", coreFixture{"core", nil})
	// A missing pool deliberately panics in the shared quota dependency. The
	// outer public boundary must recover before reading any submitted proof.
	service := &OAuthBrowserService{core: core, station: testStation}
	flows := &BrowserFlowService{station: testStation}
	logs := new(bytes.Buffer)
	h, e := NewOAuthBrowserHTTPHandler(core.origin, service, flows, fixtureSources(t), slog.New(slog.NewJSONHandler(logs, nil)))
	if e != nil {
		t.Fatal(e)
	}
	path := "/connections/" + browserTestID() + "/oauth/confirm"
	for _, row := range []struct {
		name   string
		mutate func(*http.Request)
		status int
	}{
		{"native", func(*http.Request) {}, 303},
		{"cross_origin", func(r *http.Request) { r.Header.Set("Origin", "https://evil.invalid") }, 503},
		{"fetch", func(r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "cors") }, 503},
		{"header_mix", func(r *http.Request) { r.Header.Set("X-CSRF-Token", browserTestSecret()) }, 503},
		{"query", func(r *http.Request) { r.URL.RawQuery = "redirect_uri=https://evil.invalid" }, 503},
		{"host", func(r *http.Request) { r.Host = "evil.invalid" }, 403},
		{"method", func(r *http.Request) { r.Method = "GET" }, 405},
	} {
		t.Run(row.name, func(t *testing.T) {
			r := decisionFormRequest(path, "unused")
			row.mutate(r)
			probe := &browserTrackingBody{}
			r.Body = probe
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != row.status || probe.reads != 0 || len(w.Result().Cookies()) != 0 || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("failure read body or changed cookies/status", w.Code)
			}
			if row.status == 303 {
				if w.Header().Get("Location") != oauthUnconfirmedLocation || w.Body.Len() != 0 {
					t.Fatal("native failure exposed data or arbitrary destination")
				}
			} else if w.Header().Get("Location") != "" {
				t.Fatal("non-native error redirected")
			}
		})
	}
	if strings.Contains(logs.String(), browserTestSecret()) || strings.Contains(logs.String(), path) {
		t.Fatal("private request details in failure log")
	}
}
