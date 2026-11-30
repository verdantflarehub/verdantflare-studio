package desktopoauth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func csrfNavigationFixture() *http.Request {
	r := httptest.NewRequest("GET", "https://studio.example.invalid/identity/business-browser/csrf", nil)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Sec-Fetch-Dest", "empty")
	r.Header.Set("Sec-Fetch-Mode", "same-origin")
	r.Header.Set("X-VF-Browser-Request", "csrf")
	return r
}
func TestBrowserCSRFBoundaryRequiresSameOriginFetch(t *testing.T) {
	b, _ := NewBrowserBoundary("https://studio.example.invalid")
	path := "/identity/business-browser/csrf"
	if e := b.CSRFNavigation(csrfNavigationFixture(), path); e != nil {
		t.Fatal(e)
	}
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Sec-Fetch-Site") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "navigate") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "document") },
		func(r *http.Request) { r.Header.Add("Sec-Fetch-Site", "same-origin") },
		func(r *http.Request) { r.Header.Set("Origin", "https://other.example.invalid") },
		func(r *http.Request) { r.Header.Set("Origin", "") },
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer fixture") },
		func(r *http.Request) { r.Header.Del("X-VF-Browser-Request") },
		func(r *http.Request) { r.URL.RawQuery = "proof=fixture" },
		func(r *http.Request) { r.URL.ForceQuery = true },
		func(r *http.Request) { r.ContentLength = -1 },
		func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") },
		func(r *http.Request) { r.Method = "POST" },
	} {
		r := csrfNavigationFixture()
		mutate(r)
		if b.CSRFNavigation(r, path) == nil {
			t.Fatal("non same-origin fetch accepted")
		}
	}
}

func TestBrowserCSRFBoundarySeparatesProofCookieAndRejectsShadows(t *testing.T) {
	b, _ := NewBrowserBoundary("https://studio.example.invalid")
	id := browserTestID()
	binding, proof, e := NewBrowserFlowSecrets()
	if e != nil {
		t.Fatal(e)
	}
	request := func() *http.Request {
		r := httptest.NewRequest("POST", "https://studio.example.invalid/identity/business-browser/prepare", nil)
		r.Header.Set("Origin", b.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-ID", id)
		r.Header.Set("X-CSRF-Token", proof)
		r.AddCookie(&http.Cookie{Name: browserCSRFCookiePrefix + id, Value: binding})
		return r
	}
	if got, e := b.CSRFRequest(request()); e != nil || got != (BrowserCSRFProof{id, binding, proof}) {
		t.Fatal("original CSRF binding rejected")
	}
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Cookie") },
		func(r *http.Request) { r.Header.Add("Cookie", browserCSRFCookiePrefix+id+"=\"bad\"") },
		func(r *http.Request) { r.Header.Add("Cookie", browserCSRFCookiePrefix+id+"=bad\x01") },
		func(r *http.Request) { r.Header.Add("X-CSRF-ID", id) },
		func(r *http.Request) { r.Header.Set("X-CSRF-ID", browserTestID()) },
		func(r *http.Request) { r.Header.Set("Origin", "null") },
		func(r *http.Request) { r.Header.Set("Cookie", browserCookieName+"="+binding) },
		func(r *http.Request) { r.Header.Set("X-CSRF-Token", id) },
	} {
		r := request()
		mutate(r)
		if _, e := b.CSRFRequest(r); e == nil {
			t.Fatal("forged or duplicate CSRF binding accepted")
		}
	}
}

func TestBrowserCSRFBoundarySecureDeliveryAndFourTabLimit(t *testing.T) {
	b, _ := NewBrowserBoundary("https://studio.example.invalid")
	binding, proof, e := NewBrowserFlowSecrets()
	if e != nil {
		t.Fatal(e)
	}
	i := BrowserCSRFIssue{BrowserCSRFProof{browserTestID(), binding, proof}, time.Now().Add(4 * time.Minute)}
	w := httptest.NewRecorder()
	if e := b.SetCSRFCookie(w, i); e != nil {
		t.Fatal(e)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("missing bootstrap cookie")
	}
	c := cookies[0]
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" || c.Value != i.Binding || c.MaxAge <= 0 || c.MaxAge > 300 || strings.Contains(w.Header().Get("Set-Cookie"), i.Proof) {
		t.Fatal("unsafe CSRF cookie")
	}
	r := csrfNavigationFixture()
	for n := 0; n < 4; n++ {
		r.AddCookie(&http.Cookie{Name: browserCSRFCookiePrefix + browserTestID(), Value: browserTestSecret()})
	}
	if b.CanIssueCSRF(r) == nil {
		t.Fatal("unbounded bootstrap cookies")
	}
	if b.CanIssueCSRF(csrfNavigationFixture()) != nil {
		t.Fatal("empty cookie jar rejected")
	}
	clear := httptest.NewRecorder()
	if e := b.ClearCSRFCookie(clear, i.ID); e != nil {
		t.Fatal(e)
	}
	all := clear.Result().Cookies()
	if len(all) != 1 || all[0].MaxAge >= 0 || !all[0].Secure || !all[0].HttpOnly {
		t.Fatal("unsafe csrf deletion")
	}
}
