package desktopoauth

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOAuthBrowserBoundaryCookieCountsIncludeMalformedShadows(t *testing.T) {
	id := browserTestID()
	name := oauthRequestCookiePrefix + id
	r := httptest.NewRequest("POST", "https://studio.example.invalid"+OAuthConfirmationPath, nil)
	r.AddCookie(&http.Cookie{Name: name, Value: browserTestSecret()})
	if v, e := strictBrowserCookie(r, name); e != nil || v != browserTestSecret() || oauthCookieCount(r) != 1 {
		t.Fatal("valid OAuth request Cookie refused")
	}
	for _, shadow := range []string{name + "=bad", name + `="bad"`, name + "=bad\x01"} {
		copy := r.Clone(r.Context())
		copy.Header = r.Header.Clone()
		copy.Header.Add("Cookie", shadow)
		if _, e := strictBrowserCookie(copy, name); e == nil || oauthCookieCount(copy) != 2 {
			t.Fatal("malformed duplicate OAuth Cookie accepted")
		}
	}
}

func TestOAuthBrowserBoundaryClosedRoutesMethodsAndConstructor(t *testing.T) {
	core, _ := NewOAuthBrowserClient(testStation, "https://studio.example.invalid", coreFixture{"core", nil})
	service := &OAuthBrowserService{core: core, station: testStation}
	flows := &BrowserFlowService{station: testStation}
	logger := slog.New(slog.NewJSONHandler(new(bytes.Buffer), nil))
	h, e := NewOAuthBrowserHTTPHandler(core.origin, service, flows, fixtureSources(t), logger)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{"POST", OAuthAuthorizePath, 405}, {"GET", OAuthConfirmationPath, 405},
		{"GET", "/connections/" + browserTestID() + "/oauth/confirm", 405},
		{"POST", OAuthConfirmationPath + "/", 404}, {"POST", "/connections/bad/oauth/confirm", 404},
	} {
		r := httptest.NewRequest(c.method, core.origin+c.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.status {
			t.Fatal("open route/method reached nil database", w.Code)
		}
	}
	if _, e = NewOAuthBrowserHTTPHandler("https://other.example.invalid", service, flows, fixtureSources(t), logger); e == nil {
		t.Fatal("different controlled origin accepted")
	}
	if _, e = NewOAuthBrowserHTTPHandler(core.origin, service, &BrowserFlowService{station: browserTestID()}, fixtureSources(t), logger); e == nil {
		t.Fatal("cross Station CSRF service accepted")
	}
}
