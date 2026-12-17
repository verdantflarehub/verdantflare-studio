package desktopoauth

import (
	"context"
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSiteCredentialsDoNotFallBack(t *testing.T) {
	const base = "https://studio.example.com"
	token := "Bearer vfma_" + strings.Repeat("x", 43)
	calls := 0
	actor := SiteActor{GrantID: testStation, OrganizationID: testStation, UserID: testStation, Role: "member", StationID: testStation, Scope: "vf:mcp", Resource: base + "/mcp", ExpiresAt: time.Now().Add(time.Hour)}
	core := coreFixture{"core", func(ctx context.Context, path string, in any) ([]byte, error) {
		if path != serviceidentity.SiteOAuthRoot+"introspect" {
			t.Fatal("unexpected operation")
		}
		calls++
		return json.Marshal(actor)
	}}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := CurrentSiteActor(r.Context()); a != nil {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || a.Role != "member" {
				t.Fatal("forwarded external credentials")
			}
			w.WriteHeader(204)
		} else {
			w.WriteHeader(202)
		}
	})
	h, e := NewSiteHTTP(base, []string{"/mcp", "/studio/mcp/portable-v1"}, true, core, fixtureSources(t), func(context.Context, string) (string, bool) { t.Fatal("session fallback"); return "", false }, next)
	if e != nil {
		t.Fatal(e)
	}
	check := func(p, b string, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", base+p, nil)
		r.Header.Set("Authorization", b)
		r.Header.Set("Cookie", "vf_studio_session=old")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || status == 401 && !strings.Contains(w.Header().Get("WWW-Authenticate"), "invalid_token") {
			t.Fatalf("got %d want %d", w.Code, status)
		}
	}
	check("/mcp", token[:50], 202)
	check("/mcp", strings.Replace(token, "vfma", "vfmr", 1), 401)
	if calls != 0 {
		t.Fatal("credential dispatch")
	}
	check("/mcp", token, 204)
	check("/studio/mcp/portable-v1", token, 401)
	actor.Scope = "unknown"
	check("/mcp", token, 403)
	actor.ExpiresAt = time.Now().Add(-time.Second)
	check("/mcp", token, 401)
}
func TestSitePrivateResponseBoundary(t *testing.T) {
	body := `{"access_token":"vfma_` + strings.Repeat("a", 43) + `","scope":"vf:mcp","expires_in":3600,"token_type":"Bearer"}`
	if !validSiteReply("token", []byte(body)) || validSiteReply("token", []byte(strings.Replace(body, "3600", "3601", 1))) || validSiteReply("token", []byte(body[:len(body)-1]+`,"debug":true}`)) {
		t.Fatal("token boundary")
	}
}

func TestSiteCapabilitiesIntersectWithIssuer(t *testing.T) {
	const origin = "https://studio.example.com"
	issuer := origin + siteIssuerPath
	core := coreFixture{"core", func(ctx context.Context, path string, in any) ([]byte, error) {
		if path != serviceidentity.SiteOAuthRoot+"capabilities" {
			t.Fatal("unexpected capability action")
		}
		return json.Marshal(map[string]any{"issuer": issuer, "standard": true, "portable": true, "workbuddy_loopback": false, "antigravity_local": true})
	}}
	h, e := NewSiteHTTP(origin, []string{"/mcp"}, true, core, fixtureSources(t), func(context.Context, string) (string, bool) { return "", false }, http.NotFoundHandler())
	if e != nil {
		t.Fatal(e)
	}
	get := func(want int, site string) {
		t.Helper()
		r := httptest.NewRequest("GET", origin+"/studio/mcp-oauth/capabilities", nil)
		r.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
		if want == 200 {
			var result map[string]bool
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result) != 4 || !result["standard"] || result["portable"] || result["workbuddy"] || result["antigravity"] {
				t.Fatal("unavailable callback advertised")
			}
		}
	}
	get(403, "cross-site")
	get(200, "same-origin")
	issuer = "https://other.example.com" + siteIssuerPath
	get(503, "same-origin")
	callback := "https://antigravity.google/oauth-callback"
	reply := "?state=s&code=c&iss=" + origin + siteIssuerPath
	site := SiteHTTP{origin: origin, paths: map[string]bool{"/mcp": true}}
	if site.validReturn(callback + reply) {
		t.Fatal("callback without portable support")
	}
	site.paths["/studio/mcp/portable-v1"] = true
	if !site.validReturn(callback + reply) {
		t.Fatal("exact callback rejected")
	}
	for _, bad := range []string{callback + "/" + reply, callback + reply + "#x", "https://antigravity.google.com/oauth/callback" + reply, "https://antigravity.google:443/oauth-callback" + reply, "http://127.0.0.1:00040/callback" + reply} {
		if site.validReturn(bad) {
			t.Fatal("unapproved redirect")
		}
	}
}
