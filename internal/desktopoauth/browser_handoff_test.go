package desktopoauth

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func centerNavigation() BrowserNavigation {
	return BrowserNavigation{centerBrowserProvider, "https://hub.example.invalid", "/agent-handoff", "request_ref", "state", BrowserNavigationFragment}
}
func newHandoffFixture(t *testing.T) *httpFlowFixture {
	f := newHTTPFlowFixture(t)
	f.target.fact.ProviderRef = centerBrowserProvider
	f.h.navigation = map[string]BrowserNavigation{centerBrowserProvider: centerNavigation()}
	return f
}
func (f *httpFlowFixture) handoffRequest(t *testing.T) *http.Request {
	r := f.request(t, "POST", "callback", `{"state":"`+f.state+`","handoff_ref":"fixture-handoff"}`)
	r.Header.Del("X-CSRF-ID")
	r.Header.Del("X-CSRF-Token")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Sec-Fetch-Dest", "empty")
	r.Header.Set("Sec-Fetch-Mode", "cors")
	r.Header.Set("X-VF-Browser-Request", "handoff")
	return r
}
func TestBrowserHandoffNavigationMode(t *testing.T) {
	n := centerNavigation()
	state := browserTestSecret()
	i := BrowserIntent{browserTestID(), centerBrowserProvider, "fixture-ref", time.Now().Add(time.Minute)}
	location, err := n.location(i, state)
	u, _ := url.Parse(location)
	if err != nil || u.RawQuery != "" || u.Path != "/agent-handoff" {
		t.Fatal("fragment navigation missing")
	}
	q, _ := url.ParseQuery(u.Fragment)
	if len(q) != 2 || q.Get("state") != state || q.Get("request_ref") != i.RequestRef {
		t.Fatal("wrong original state/ref")
	}
	for _, mutate := range []func(*BrowserNavigation){func(n *BrowserNavigation) { n.Mode = "" }, func(n *BrowserNavigation) { n.Mode = BrowserNavigationQuery }, func(n *BrowserNavigation) { n.Path = "/other" }, func(n *BrowserNavigation) { n.RequestParameter = "request" }, func(n *BrowserNavigation) { n.ProviderRef = "other" }} {
		v := n
		mutate(&v)
		if v.valid() {
			t.Fatal("unregistered fragment mode accepted")
		}
	}
	for _, bad := range []string{"bad?ref", "bad/ref", "bad\\ref", "bad#ref", ""} {
		i.RequestRef = bad
		if _, e := n.location(i, state); e == nil {
			t.Fatal("unsafe Hub ref accepted")
		}
	}
}
func TestBrowserHandoffBoundaryAndReceiver(t *testing.T) {
	b, _ := NewBrowserBoundary("https://studio.example.invalid")
	good := func() *http.Request {
		r := httptest.NewRequest("POST", "https://studio.example.invalid"+BrowserHTTPRoot+"callback", strings.NewReader(`{"state":"`+browserTestSecret()+`","handoff_ref":"fixture-handoff"}`))
		r.Header.Set("Origin", b.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("X-VF-Browser-Request", "handoff")
		return r
	}
	if _, err := b.handoffPost(good()); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Origin", "Content-Type", "Sec-Fetch-Site", "Sec-Fetch-Dest", "Sec-Fetch-Mode", "X-VF-Browser-Request"} {
		r := good()
		r.Header.Del(key)
		if _, e := b.handoffPost(r); e == nil {
			t.Fatal("missing header accepted", key)
		}
		r = good()
		r.Header.Add(key, r.Header.Get(key))
		if _, e := b.handoffPost(r); e == nil {
			t.Fatal("duplicate header accepted", key)
		}
	}
	for _, body := range []string{`{"state":"bad","handoff_ref":"ref"}`, `{"state":"` + browserTestSecret() + `","handoff_ref":"bad/ref"}`, `{"state":"` + browserTestSecret() + `","handoff_ref":"ref","intent_id":"other"}`, strings.Repeat("x", maxBody+1)} {
		r := good()
		r.Body = io.NopCloser(strings.NewReader(body))
		if _, e := b.handoffPost(r); e == nil {
			t.Fatal("open body accepted")
		}
	}
	h := &BrowserHTTPHandler{}
	render := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.handoffReceiver(w, httptest.NewRequest("GET", "https://studio.example.invalid"+BrowserHTTPRoot+"callback", nil))
		return w
	}
	first, second := render(), render()
	if first.Code != 200 || first.Body.Len() > maxBody || strings.Contains(first.Body.String(), "@@NONCE@@") || first.Header().Get("Content-Security-Policy") == second.Header().Get("Content-Security-Policy") {
		t.Fatal("unsafe or static CSP nonce")
	}
	csp := first.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "connect-src 'self'") || !strings.Contains(csp, "form-action 'none'") {
		t.Fatal("open CSP")
	}
	for _, cookie := range []string{browserFlowCookiePrefix + browserTestID() + "=bad", browserFlowCookiePrefix + "bad=" + browserTestSecret(), browserFlowCookiePrefix + browserTestID(), browserFlowCookiePrefix + browserTestID() + `="` + browserTestSecret() + `"`} {
		r := good()
		r.Header.Set("Cookie", cookie)
		if _, e := handoffFlowCandidates(r); e == nil {
			t.Fatal("malformed flow accepted")
		}
	}
	id := browserTestID()
	r := good()
	r.Header.Set("Cookie", browserFlowCookiePrefix+id+"="+browserTestSecret())
	if ids, e := handoffFlowCandidates(r); e != nil || len(ids) != 1 || ids[0] != id {
		t.Fatal("valid original candidate rejected")
	}
	r.Header.Add("Cookie", r.Header.Get("Cookie"))
	if _, e := handoffFlowCandidates(r); e == nil {
		t.Fatal("shadow cookie accepted")
	}
}
func TestBrowserHandoffFragmentPersistsPossession(t *testing.T) {
	f := newHandoffFixture(t)
	f.prepareHTTP(t)
	w := f.startHTTP(t)
	var nav struct{ Location string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &nav) != nil || !strings.Contains(nav.Location, "/agent-handoff#") {
		t.Fatal("start did not consume Hub shape", w.Code)
	}
	// GET only renders; the fragment is never transported to the server.
	w = f.serve(t, f.request(t, "GET", "callback", ""))
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/html") || f.calls("complete") != 0 {
		t.Fatal("receiver performed exchange")
	}
	w = f.serve(t, f.callbackRequest(t))
	if w.Code != 403 || f.calls("complete") != 0 {
		t.Fatal("Center query fallback accepted")
	}
	w = f.serve(t, f.handoffRequest(t))
	var out map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out) != 2 || out["status"] != "cookie_pending" || out["location"] != "/#/settings?browser_intent="+f.intent {
		t.Fatal("fragment exchange failed", w.Code)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != browserCookieName || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatal("secret cookie not protected")
	}
	if strings.Contains(w.Body.String(), cookies[0].Value) || f.calls("resolve") != 0 {
		t.Fatal("secret exposed or delivery fabricated")
	}
	// A repeated callback without the newly issued cookie cannot reissue it.
	replay := f.serve(t, f.handoffRequest(t))
	if replay.Code != 409 || len(replay.Result().Cookies()) != 0 || f.calls("complete") != 1 {
		t.Fatal("proof replayed")
	}
	f.cookies = append(f.cookies, cookies[0])
	w = f.serve(t, f.request(t, "POST", "confirm-delivery", `{"intent_id":"`+f.intent+`"}`))
	if w.Code != 200 || f.calls("resolve") != 1 {
		t.Fatal("actual possession not confirmed", w.Code)
	}
	for _, secret := range []string{f.state, "fixture-handoff", cookies[0].Value} {
		if strings.Contains(f.logs.String(), secret) {
			t.Fatal("secret reached log")
		}
	}
}
func TestBrowserHandoffRejectsForeignAndAmbiguousFlows(t *testing.T) {
	f := newHandoffFixture(t)
	f.prepareHTTP(t)
	if w := f.startHTTP(t); w.Code != 200 {
		t.Fatal(w.Code)
	}
	for _, mutate := range []func(*http.Request){func(r *http.Request) { r.Header.Set("Origin", "https://other.example.invalid") }, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, func(r *http.Request) { r.Header.Del("Cookie") }, func(r *http.Request) {
		r.Header.Add("Cookie", browserFlowCookiePrefix+f.intent+"="+browserTestSecret())
	}, func(r *http.Request) { r.Header.Add("Authorization", "Bearer fixture") }, func(r *http.Request) { r.URL.RawQuery = "state=bad" }} {
		r := f.handoffRequest(t)
		mutate(r)
		if w := f.serve(t, r); w.Code != 403 || f.calls("complete") != 0 {
			t.Fatal("foreign request touched Core", w.Code)
		}
	}
	// Four separate live flows in the same browser; only the matching state may select one.
	for n := 0; n < 3; n++ {
		f.prepareHTTP(t)
		if w := f.startHTTP(t); w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	w := f.serve(t, f.handoffRequest(t))
	if w.Code != 200 {
		t.Fatal("four-cookie original match rejected", w.Code)
	}
	// A fifth shadow candidate is rejected rather than silently ignored.
	r := f.handoffRequest(t)
	r.AddCookie(&http.Cookie{Name: browserFlowCookiePrefix + browserTestID(), Value: browserTestSecret()})
	if w := f.serve(t, r); w.Code != 403 {
		t.Fatal("fifth flow accepted")
	}
	// Prepare two legitimate original flows with one explicit challenge; a
	// state-only lookup must never choose either ambiguous candidate.
	start := BrowserFlowStart{BrowserBegin: browserBeginFixture(), State: ""}
	start.IntentID = browserTestID()
	start.ProviderRef = centerBrowserProvider
	start.OrganizationID = f.target.fact.OrganizationID
	start.ContextSHA256 = f.target.fact.ContextSHA256
	start.BrowserBinding, start.State, _ = NewBrowserFlowSecrets()
	start.ExpiresAt = time.Now().Add(time.Minute)
	challenge := start.State
	ids := []string{}
	for n := 0; n < 2; n++ {
		start.IntentID = browserTestID()
		start.BrowserBinding, _, _ = NewBrowserFlowSecrets()
		if _, e := f.service.Prepare(t.Context(), start); e != nil {
			t.Fatal(e)
		}
		ref := BrowserReference{start.IntentID, start.ContextSHA256, start.BrowserBinding}
		if _, e := f.service.Register(t.Context(), ref); e != nil {
			t.Fatal(e)
		}
		ids = append(ids, start.IntentID)
	}
	if _, e := f.service.handoffIntent(t.Context(), challenge, ids); e != ErrBrowserDenied {
		t.Fatal("ambiguous durable challenge accepted")
	}
}
func TestBrowserHandoffRejectsReplayLossAndChangedTarget(t *testing.T) {
	f := newHandoffFixture(t)
	f.prepareHTTP(t)
	f.startHTTP(t)
	f.target.fact.ContextSHA256 = strings.Repeat("f", 64)
	if w := f.serve(t, f.handoffRequest(t)); w.Code != 403 || f.calls("complete") != 0 {
		t.Fatal("changed target exchanged")
	}
	f.target.fact.ContextSHA256 = f.start.ContextSHA256
	f.peer.loseComplete = true
	if w := f.serve(t, f.handoffRequest(t)); w.Code != 503 || len(w.Result().Cookies()) != 0 {
		t.Fatal("lost reply invented cookie")
	}
	if w := f.serve(t, f.handoffRequest(t)); w.Code != 409 || f.calls("complete") != 1 {
		t.Fatal("lease bypassed after loss")
	}
}
func TestBrowserHandoffRealTLSReceiverAndPost(t *testing.T) {
	f := newHandoffFixture(t)
	f.prepareHTTP(t)
	if f.startHTTP(t).Code != 200 {
		t.Fatal("start")
	}
	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	send := func(r *http.Request) (int, http.Header, []byte) {
		r.URL.Scheme = "https"
		u, _ := url.Parse(server.URL)
		r.URL.Host = u.Host
		r.RequestURI = ""
		res, e := client.Do(r)
		if e != nil {
			t.Fatal("TLS request failed")
		}
		defer res.Body.Close()
		b, e := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
		if e != nil || len(b) > maxBody {
			t.Fatal("body bound")
		}
		return res.StatusCode, res.Header, b
	}
	status, headers, body := send(f.request(t, "GET", "callback", ""))
	if status != 200 || !strings.Contains(headers.Get("Content-Security-Policy"), "script-src 'nonce-") || !bytes.Contains(body, []byte("history.replaceState")) {
		t.Fatal("TLS receiver failed")
	}
	status, headers, body = send(f.handoffRequest(t))
	if status != 200 || len(headers.Values("Set-Cookie")) != 1 || !bytes.Contains(body, []byte(`"cookie_pending"`)) || f.calls("resolve") != 0 {
		t.Fatal("TLS POST proof or delivery invalid", status)
	}
}

func TestBrowserHandoffNativeTargetRequiresOriginalOAuthCookie(t *testing.T) {
	f := newNativeTargetFixture(t)
	f.config.Registrations[0].ProviderRef = centerBrowserProvider
	f.write(t)
	h, e := NewBrowserHTTPHandler(f.f.store.PublicOrigin(), f.f.flowFixture.service, f.f.h.sources, f.target, []BrowserNavigation{centerNavigation()}, f.f.h.logger)
	if e != nil {
		t.Fatal(e)
	}
	cookies := []*http.Cookie{{Name: oauthRequestCookiePrefix + f.ref.RequestID, Value: f.ref.Binding}}
	for _, c := range f.f.cookies {
		if strings.HasPrefix(c.Name, browserCSRFCookiePrefix) {
			cookies = append(cookies, c)
		}
	}
	send := func(op, body string, original bool) *httptest.ResponseRecorder {
		r := f.f.oauthHTTPFixture.request("POST", BrowserHTTPRoot+op, body)
		r.Header.Del("Cookie")
		for _, c := range cookies {
			if original || !strings.HasPrefix(c.Name, oauthRequestCookiePrefix) {
				r.AddCookie(c)
			}
		}
		if op == "callback" {
			r.Header.Del("X-CSRF-ID")
			r.Header.Del("X-CSRF-Token")
			r.Header.Set("X-VF-Browser-Request", "handoff")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("Sec-Fetch-Dest", "empty")
			r.Header.Set("Sec-Fetch-Mode", "cors")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := send("prepare", `{"target_ref":"oauth:`+f.ref.RequestID+`"}`, true)
	var prepared struct {
		Intent string `json:"intent_id"`
		State  string `json:"state"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &prepared) != nil {
		t.Fatal("original target prepare", w.Code)
	}
	cookies = append(cookies, w.Result().Cookies()...)
	if w = send("start", `{"intent_id":"`+prepared.Intent+`","state":"`+prepared.State+`"}`, true); w.Code != 200 {
		t.Fatal("start", w.Code)
	}
	beforeResolve := f.f.flowFixture.calls("resolve")
	body := `{"state":"` + prepared.State + `","handoff_ref":"fixture-handoff"}`
	if w = send("callback", body, false); w.Code != 403 || f.f.flowFixture.calls("complete") != 0 {
		t.Fatal("fragment accepted missing original OAuth cookie", w.Code)
	}
	w = send("callback", body, true)
	var result map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["location"] != "/#/settings?browser_intent="+prepared.Intent+"&oauth_request="+f.ref.RequestID {
		t.Fatal("original request not restored", w.Code)
	}
	if f.f.flowFixture.calls("resolve") != beforeResolve {
		t.Fatal("Cookie send counted as delivery")
	}
	cookies = append(cookies, w.Result().Cookies()...)
	if w = send("confirm-delivery", `{"intent_id":"`+prepared.Intent+`"}`, true); w.Code != 200 || f.f.flowFixture.calls("resolve") != beforeResolve+1 {
		t.Fatal("original OAuth delivery not proven", w.Code)
	}
}

func TestBrowserCompletionNativeLocatorsStayLocalAndDistinct(t *testing.T) {
	intent, preparation := browserTestID(), browserTestID()
	location, err := browserCompletionLocation(intent, nativeTargetPrefix+preparation)
	if err != nil || location != "/#/settings?browser_intent="+intent+"&native_preparation="+preparation {
		t.Fatal("native return locators")
	}
	location, err = browserCompletionLocation(intent, oauthTargetPrefix+preparation)
	if err != nil || location != "/#/settings?browser_intent="+intent+"&oauth_request="+preparation {
		t.Fatal("legacy return changed")
	}
	for _, target := range []string{nativeTargetPrefix, nativeTargetPrefix + preparation + "&oauth_request=" + intent, nativeTargetPrefix + "https://other.invalid/"} {
		if _, err = browserCompletionLocation(intent, target); err == nil {
			t.Fatal("invalid native target accepted")
		}
	}
}
