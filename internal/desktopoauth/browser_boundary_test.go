package desktopoauth

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestBrowserBoundaryCallbackHasClosedNavigationShape(t *testing.T) {
	b, _ := NewBrowserBoundary("https://studio.example.invalid")
	query := url.Values{"intent_id": {browserTestID()}, "state": {browserTestSecret()}, "handoff_ref": {"fixture-handoff"}}
	r := httptest.NewRequest("GET", "https://studio.example.invalid/fixture-callback?"+query.Encode(), nil)
	if _, e := b.Callback(r, "/fixture-callback"); e != nil {
		t.Fatal("navigation callback rejected")
	}
	for _, raw := range []string{query.Encode() + "&state=" + browserTestSecret(), query.Encode() + "&user_id=spoof", query.Encode() + "&access_token=fixture", strings.Replace(query.Encode(), "state=", "State=", 1), strings.Repeat("x", maxBody+1), "state=%zz"} {
		copy := r.Clone(t.Context())
		copy.URL.RawQuery = raw
		if _, e := b.Callback(copy, "/fixture-callback"); e == nil {
			t.Fatal("open callback schema accepted")
		}
	}
	r.Header.Set("Authorization", "Bearer fixture")
	if _, e := b.Callback(r, "/fixture-callback"); e == nil {
		t.Fatal("bearer became callback authentication")
	}
}

func TestBrowserBoundaryOriginAndIndependentCSRF(t *testing.T) {
	b, e := NewBrowserBoundary("https://studio.example.invalid")
	if e != nil {
		t.Fatal(e)
	}
	csrf := browserTestSecret()
	digest := sha256.Sum256([]byte(csrf))
	request := func() *http.Request {
		r := httptest.NewRequest("POST", "https://studio.example.invalid/login", nil)
		r.Header.Set("Origin", b.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		return r
	}
	if b.Mutation(request(), digest[:]) != nil {
		t.Fatal("same-origin proof rejected")
	}
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Origin") }, func(r *http.Request) { r.Header.Set("Origin", "https://other.example.invalid") },
		func(r *http.Request) { r.Header.Add("Origin", b.origin) }, func(r *http.Request) { r.Header.Set("X-CSRF-Token", browserTestID()) },
		func(r *http.Request) { r.Header.Add("X-CSRF-Token", csrf) }, func(r *http.Request) { r.Header.Set("Authorization", "Bearer fixture") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, func(r *http.Request) { r.Method = "GET" },
		func(r *http.Request) { r.URL.RawQuery = "csrf=fixture" }, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
	} {
		r := request()
		mutate(r)
		if b.Mutation(r, digest[:]) == nil {
			t.Fatal("invalid origin/CSRF accepted")
		}
	}
	other := sha256.Sum256([]byte("different fixture"))
	if b.Mutation(request(), other[:]) == nil {
		t.Fatal("independent digest ignored")
	}
	for _, origin := range []string{"http://studio.example.invalid", "https://127.0.0.1", "https://2130706433", "https://studio.example.invalid:443", "https://studio.example.invalid/", "https://Studio.example.invalid", "https://user@studio.example.invalid", "https://studio.example.invalid?", "https://studio.example.invalid:"} {
		if _, e := NewBrowserBoundary(origin); e == nil {
			t.Fatal("uncontrolled origin accepted")
		}
	}
}

func TestBrowserBoundaryCookieIsolationDuplicatesAndLimits(t *testing.T) {
	b, _ := NewBrowserBoundary("https://studio.example.invalid")
	id, other := browserTestID(), browserTestID()
	secret := browserTestSecret()
	r := httptest.NewRequest("GET", "https://studio.example.invalid/callback", nil)
	r.AddCookie(&http.Cookie{Name: browserFlowCookiePrefix + id, Value: secret})
	r.AddCookie(&http.Cookie{Name: "vf_studio_session", Value: "admin-fixture"})
	if got, e := b.FlowCookie(r, id); e != nil || got != secret {
		t.Fatal("original cookie rejected")
	}
	if _, e := b.FlowCookie(r, other); e == nil {
		t.Fatal("other tab inherited binding")
	}
	if _, e := b.BusinessCookie(r); e == nil {
		t.Fatal("admin/flow became business cookie")
	}
	r.Header.Add("Cookie", browserFlowCookiePrefix+id+"="+secret)
	if _, e := b.FlowCookie(r, id); e == nil {
		t.Fatal("duplicate cookie accepted")
	}
	r.Header.Set("Cookie", browserFlowCookiePrefix+id+"="+secret+"; "+browserFlowCookiePrefix+id+"=bad value")
	if _, e := b.FlowCookie(r, id); e == nil {
		t.Fatal("malformed shadow cookie ignored")
	}
	r.Header.Set("Cookie", browserFlowCookiePrefix+id+"=\""+secret+"\"")
	if _, e := b.FlowCookie(r, id); e == nil {
		t.Fatal("quoted cookie accepted")
	}
	r.Header.Del("Cookie")
	for i := 0; i < 4; i++ {
		r.AddCookie(&http.Cookie{Name: browserFlowCookiePrefix + browserTestID(), Value: secret})
	}
	if b.CanStart(r, browserTestID()) == nil {
		t.Fatal("fifth tab silently overwrote state")
	}
	r.AddCookie(&http.Cookie{Name: browserCookieName, Value: secret})
	if _, e := b.BusinessCookie(r); e != nil {
		t.Fatal("four tabs broke business cookie")
	}
	r.AddCookie(&http.Cookie{Name: browserFlowCookiePrefix + browserTestID(), Value: secret})
	if _, e := b.BusinessCookie(r); e == nil {
		t.Fatal("unbounded flow cookies accepted")
	}
}

func TestBrowserBoundarySecureCookieDeliveryAndSecrets(t *testing.T) {
	b, _ := NewBrowserBoundary("https://studio.example.invalid")
	binding, state, e := NewBrowserFlowSecrets()
	if e != nil || binding == state || !browserSecret(binding) || !browserSecret(state) {
		t.Fatal("independent randomness missing")
	}
	w := httptest.NewRecorder()
	id := browserTestID()
	if b.SetFlowCookie(w, id, binding, time.Now().Add(4*time.Minute)) != nil || b.SetBusinessCookie(w, state, time.Now().Add(time.Hour)) != nil {
		t.Fatal("cookie write failed")
	}
	for _, c := range w.Result().Cookies() {
		if !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" || c.SameSite != http.SameSiteLaxMode || c.MaxAge < 1 || !strings.HasPrefix(c.Name, "__Host-") {
			t.Fatal("insecure cookie")
		}
	}
	w = httptest.NewRecorder()
	if b.SetBusinessCookie(w, state, time.Now().Add(9*time.Hour)) == nil || len(w.Header().Values("Set-Cookie")) != 0 {
		t.Fatal("cookie expiry extended")
	}
	if b.ClearFlowCookie(w, id) != nil {
		t.Fatal("clear failed")
	}
	b.ClearBusinessCookie(w)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge != -1 || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" {
			t.Fatal("cookie removal boundary drift")
		}
	}
}
