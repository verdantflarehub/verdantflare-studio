package desktopoauth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSiteDiscovery(t *testing.T) {
	const base = "https://studio.example.com"
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	d, err := NewSiteDiscovery(base, []string{"/mcp", "/studio/mcp/portable-v1"}, true, next)
	if err != nil {
		t.Fatal(err)
	}
	check := func(h http.Handler, method, path string, status int, headers ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, base+path, nil)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Add(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d", method, path, w.Code)
		}
		return w
	}
	doc := check(d, "GET", siteASPath+siteIssuerPath, 200).Body.String()
	for _, p := range []string{siteASPath, siteIssuerPath + siteASPath} {
		w := check(d, "GET", p, 200, "X-Forwarded-Host", "attacker.invalid")
		if w.Body.String() != doc || !strings.Contains(doc, base+siteIssuerPath) || w.Header().Get("Content-Type") != "application/json" {
			t.Fatal("issuer drift")
		}
	}
	for _, p := range []string{"/mcp", "/studio/mcp/portable-v1"} {
		for _, method := range []string{"GET", "POST"} {
			w := check(d, method, p, 401)
			if !strings.Contains(w.Header().Get("WWW-Authenticate"), base+siteResourcePath+p) {
				t.Fatal("challenge")
			}
		}
		if !strings.Contains(check(d, "GET", siteResourcePath+p, 200).Body.String(), base+p) {
			t.Fatal("audience")
		}
		check(d, "POST", p, 403, "Origin", "https://other.example")
		check(d, "POST", p, 204, "Authorization", "Bearer fixture")
		check(d, "POST", p, 204, "Cookie", "session=fixture", "Origin", base)
	}
	check(d, "GET", siteResourcePath+"/unknown", 404)
	check(d, "POST", siteASPath, 405)
	check(d, "GET", "/settings", 204)
	check(d, "GET", "/mcp?x=1", 400)
	strict, err := NewSiteDiscovery(base, []string{"/mcp"}, false, next)
	if err != nil {
		t.Fatal(err)
	}
	check(strict, "GET", siteASPath, 204)
	check(strict, "GET", siteResourcePath+"/studio/mcp/portable-v1", 404)
}
