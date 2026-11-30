package desktopoauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// All target/provider data here is explicit fixture data. The handler and
// Studio PostgreSQL persistence are real; no Hub runtime or browser is claimed.
type browserTargetFixture struct {
	station, ref string
	fact         BrowserTarget
	err          error
	panicValue   string
	calls        int
}

func (f *browserTargetFixture) StationID() string { return f.station }
func (f *browserTargetFixture) ResolveBrowserTarget(_ context.Context, ref BrowserTargetReference) (BrowserTarget, error) {
	f.calls++
	if f.panicValue != "" {
		panic(f.panicValue)
	}
	if ref.Reference != f.ref {
		return BrowserTarget{}, ErrBrowserDenied
	}
	return f.fact, f.err
}

type httpFlowFixture struct {
	flowFixture
	h             *BrowserHTTPHandler
	target        *browserTargetFixture
	logs          *bytes.Buffer
	csrf          BrowserCSRFIssue
	cookies       []*http.Cookie
	intent, state string
}

func newHTTPFlowFixture(t *testing.T) *httpFlowFixture {
	t.Helper()
	f := newFlowFixture(t, true)
	target := &browserTargetFixture{station: f.service.station, ref: "fixture-original-business-ref", fact: BrowserTarget{f.start.OrganizationID, f.start.ProviderRef, f.start.ContextSHA256, time.Now().Add(5 * time.Minute)}}
	sources, e := NewSourceKeys(f.service.station, func() ([]byte, error) { return bytes.Repeat([]byte{17}, 32), nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	logs := new(bytes.Buffer)
	h, e := NewBrowserHTTPHandler("https://studio.example.invalid", f.service, sources, target, []BrowserNavigation{{f.start.ProviderRef, "https://provider.example.invalid", "/fixture-login", "fixture_request", "fixture_state", BrowserNavigationQuery}}, slog.New(slog.NewJSONHandler(logs, nil)))
	if e != nil {
		t.Fatal(e)
	}
	return &httpFlowFixture{flowFixture: f, h: h, target: target, logs: logs}
}
func (f *httpFlowFixture) request(t *testing.T, method, op, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(method, "https://studio.example.invalid"+BrowserHTTPRoot+op, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:43210"
	for _, c := range f.cookies {
		r.AddCookie(c)
	}
	if method == "POST" {
		r.Header.Set("Origin", f.h.boundary.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-ID", f.csrf.ID)
		r.Header.Set("X-CSRF-Token", f.csrf.Proof)
	}
	return r
}
func (f *httpFlowFixture) serve(t *testing.T, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unsafe public response headers")
	}
	return w
}
func (f *httpFlowFixture) bootstrap(t *testing.T) {
	t.Helper()
	r := f.request(t, "GET", "csrf", "")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Sec-Fetch-Dest", "empty")
	r.Header.Set("Sec-Fetch-Mode", "same-origin")
	r.Header.Set("X-VF-Browser-Request", "csrf")
	w := f.serve(t, r)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &f.csrf) != nil || f.csrf.Binding != "" || !browserSecret(f.csrf.Proof) {
		t.Fatal("bootstrap failed or leaked binding", w.Code)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("bootstrap cookie missing")
	}
	f.cookies = append(f.cookies, cookies[0])
}
func (f *httpFlowFixture) prepareHTTP(t *testing.T) {
	t.Helper()
	f.bootstrap(t)
	w := f.serve(t, f.request(t, "POST", "prepare", `{"target_ref":"`+f.target.ref+`"}`))
	var result struct {
		Intent string `json:"intent_id"`
		State  string `json:"state"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatal("HTTP preparation failed", w.Code)
	}
	f.intent, f.state = result.Intent, result.State
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("flow cookie missing")
	}
	f.cookies = append(f.cookies, cookies[0])
}
func (f *httpFlowFixture) startHTTP(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	return f.serve(t, f.request(t, "POST", "start", `{"intent_id":"`+f.intent+`","state":"`+f.state+`"}`))
}
func (f *httpFlowFixture) callbackRequest(t *testing.T) *http.Request {
	t.Helper()
	q := url.Values{"intent_id": {f.intent}, "state": {f.state}, "handoff_ref": {"fixture-handoff"}}
	return f.request(t, "GET", "callback?"+q.Encode(), "")
}

func TestBrowserHTTPPreparationRegistrationCallbackAndPossession(t *testing.T) {
	f := newHTTPFlowFixture(t)
	f.prepareHTTP(t)
	if f.calls("begin") != 0 {
		t.Fatal("preparation called Core")
	}
	w := f.startHTTP(t)
	var out struct{ Status, Location string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Status != "navigate" {
		t.Fatal("start failed", w.Code)
	}
	u, e := url.Parse(out.Location)
	if e != nil || u.Scheme+"://"+u.Host != "https://provider.example.invalid" || u.Query().Get("fixture_state") != f.state || len(u.Query()) != 2 {
		t.Fatal("unbound navigation")
	}
	w = f.serve(t, f.callbackRequest(t))
	if w.Code != 303 || w.Header().Get("Location") != "/#/settings?browser_intent="+f.intent || w.Body.Len() != 0 {
		t.Fatal("callback did not return fixed completion location", w.Code)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != browserCookieName {
		t.Fatal("business cookie not delivered")
	}
	if f.calls("resolve") != 0 {
		t.Fatal("setting Cookie falsely activated session")
	}
	confirm := `{"intent_id":"` + f.intent + `"}`
	if w = f.serve(t, f.request(t, "POST", "confirm-delivery", confirm)); w.Code != 403 || f.calls("resolve") != 0 {
		t.Fatal("confirmed without business Cookie")
	}
	f.cookies = append(f.cookies, cookies[0])
	w = f.serve(t, f.request(t, "POST", "confirm-delivery", confirm))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"status":"completed"}` || f.calls("resolve") != 1 {
		t.Fatal("possession confirmation failed", w.Code)
	}
	if len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("completed flow Cookie not cleared")
	}
	f.peer.mu.Lock()
	session := f.peer.sessions[f.intent]
	active := session.active
	f.peer.mu.Unlock()
	if !active {
		t.Fatal("actual delivered secret not activated")
	}
	w = f.serve(t, f.request(t, "POST", "logout", `{}`))
	if w.Code != 200 || f.calls("revoke") != 1 || !session.revoked {
		t.Fatal("own logout failed", w.Code)
	}
	for _, secret := range []string{f.state, f.csrf.Proof, cookies[0].Value, "fixture-handoff"} {
		if strings.Contains(f.logs.String(), secret) {
			t.Fatal("secret reached request log")
		}
	}
}

func TestBrowserHTTPRejectsTamperingBeforeCoreAndRetainsOriginalTarget(t *testing.T) {
	f := newHTTPFlowFixture(t)
	f.prepareHTTP(t)
	for _, body := range []string{
		`{"intent_id":"` + f.intent + `","state":"` + browserTestSecret() + `"}`,
		`{"intent_id":"` + f.intent + `","state":"` + f.state + `","organization_id":"` + browserTestID() + `"}`,
		`{"intent_id":"` + f.intent + `","state":"` + f.state + `","target_ref":"spoof"}`,
	} {
		if w := f.serve(t, f.request(t, "POST", "start", body)); w.Code != 403 {
			t.Fatal("tampered start accepted")
		}
	}
	if f.calls("begin") != 0 {
		t.Fatal("tampered request reached Core")
	}
	org := f.target.fact.OrganizationID
	f.target.fact.OrganizationID = browserTestID()
	if w := f.startHTTP(t); w.Code != 403 {
		t.Fatal("changed target accepted")
	}
	f.target.fact.OrganizationID = org
	if w := f.startHTTP(t); w.Code != 200 {
		t.Fatal("original target not restored")
	}
	copy := f.callbackRequest(t)
	copy.Header.Del("Cookie")
	if w := f.serve(t, copy); w.Code != 403 || f.calls("complete") != 0 {
		t.Fatal("cross browser callback reached Core")
	}
	for _, q := range []string{`UPDATE studio.business_browser_flow_targets SET target_ref='spoof' WHERE intent_id=$1`, `DELETE FROM studio.business_browser_flow_targets WHERE intent_id=$1`} {
		if _, e := f.pool.Exec(t.Context(), q, f.intent); e == nil {
			t.Fatal("original target mutable")
		}
	}
}

func TestBrowserHTTPResponseLossAndExistingCookieDoNotReplaceIdentity(t *testing.T) {
	f := newHTTPFlowFixture(t)
	f.prepareHTTP(t)
	if w := f.serve(t, f.request(t, "POST", "prepare", `{"target_ref":"`+f.target.ref+`"}`)); w.Code != 403 {
		t.Fatal("lost preparation replay created replacement")
	}
	f.peer.loseRegister = true
	if w := f.startHTTP(t); w.Code != 503 {
		t.Fatal("register response loss reported success")
	}
	if w := f.startHTTP(t); w.Code != 200 || len(f.peer.starts) != 1 {
		t.Fatal("original registration could not recover")
	}
	r := f.callbackRequest(t)
	r.AddCookie(&http.Cookie{Name: browserCookieName, Value: browserTestSecret()})
	if w := f.serve(t, r); w.Code != 403 || f.calls("complete") != 0 {
		t.Fatal("old business Cookie overwritten")
	}
	if w := f.serve(t, f.callbackRequest(t)); w.Code != 303 {
		t.Fatal("original callback failed")
	}
	if w := f.serve(t, f.callbackRequest(t)); w.Code != 409 || f.calls("complete") != 1 {
		t.Fatal("callback replay reissued secret")
	}
}

func TestBrowserHTTPCancelBeforeRegistrationNeverCreatesCoreIntent(t *testing.T) {
	f := newHTTPFlowFixture(t)
	f.prepareHTTP(t)
	f.target.err = ErrBrowserDenied // Withdrawal cannot prevent original cleanup.
	w := f.serve(t, f.request(t, "POST", "cancel", `{"intent_id":"`+f.intent+`"}`))
	if w.Code != 200 || f.calls("cancel") != 0 {
		t.Fatal("purely local preparation tried to cancel missing Core intent", w.Code)
	}
	f.target.err = nil
	if w := f.startHTTP(t); w.Code != 403 || f.calls("begin") != 0 {
		t.Fatal("late start escaped local cancellation")
	}
	// Once the attempt is committed and Core I/O is in flight, cancel must
	// retain the original cleanup path; late registration cannot revive it.
	g := newHTTPFlowFixture(t)
	g.prepareHTTP(t)
	g.peer.beginStarted = make(chan struct{})
	g.peer.beginRelease = make(chan struct{})
	request := g.request(t, "POST", "start", `{"intent_id":"`+g.intent+`","state":"`+g.state+`"}`)
	done := make(chan int, 1)
	go func() { w := httptest.NewRecorder(); g.h.ServeHTTP(w, request); done <- w.Code }()
	select {
	case <-g.peer.beginStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("registration did not start")
	}
	w = g.serve(t, g.request(t, "POST", "cancel", `{"intent_id":"`+g.intent+`"}`))
	if w.Code != 403 || g.calls("cancel") != 1 || len(w.Result().Cookies()) != 0 {
		t.Fatal("unknown remote cleanup was reported successful")
	}
	close(g.peer.beginRelease)
	select {
	case code := <-done:
		if code != 403 {
			t.Fatal("late registration revived cancelled flow")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("late registration did not finish")
	}
	w = g.serve(t, g.request(t, "POST", "cancel", `{"intent_id":"`+g.intent+`"}`))
	if w.Code != 200 || g.calls("cancel") != 2 {
		t.Fatal("same cancelled intent could not finish cleanup")
	}
}

func TestBrowserHTTPRecoveryAndWrongBrowserNeverInventSuccess(t *testing.T) {
	f := newHTTPFlowFixture(t)
	f.prepareHTTP(t)
	if w := f.startHTTP(t); w.Code != 200 {
		t.Fatal("registration failed")
	}
	if w := f.serve(t, f.callbackRequest(t)); w.Code != 303 {
		t.Fatal("callback failed")
	}
	// Deliberately discard the new business Cookie as a lost response fixture.
	w := f.serve(t, f.request(t, "POST", "recover", `{"intent_id":"`+f.intent+`"}`))
	if w.Code != 409 || f.calls("recover") != 0 || len(w.Result().Cookies()) != 0 {
		t.Fatal("early recovery invented cleanup")
	}
	r := f.request(t, "POST", "confirm-delivery", `{"intent_id":"`+f.intent+`"}`)
	r.Header.Del("Cookie")
	if w = f.serve(t, r); w.Code != 403 || f.calls("resolve") != 0 {
		t.Fatal("unbound browser confirmed delivery")
	}
	if w = f.serve(t, f.request(t, "POST", "logout", `{}`)); w.Code != 403 || f.calls("revoke") != 0 {
		t.Fatal("logout invented browser identity")
	}
}

func TestBrowserHTTPPanicAndSourceQuotaNeverLeakOrReadBody(t *testing.T) {
	f := newHTTPFlowFixture(t)
	f.bootstrap(t)
	f.target.panicValue = "fixture-secret-cookie-and-proof"
	w := f.serve(t, f.request(t, "POST", "prepare", `{"target_ref":"`+f.target.ref+`"}`))
	if w.Code != 503 || len(w.Result().Cookies()) != 0 || strings.Contains(w.Body.String(), f.target.panicValue) || strings.Contains(f.logs.String(), f.target.panicValue) {
		t.Fatal("unsafe panic response or log")
	}
	f.target.panicValue = ""
	r := f.request(t, "POST", "prepare", `{}`)
	source, e := f.h.sources.Key(r)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.pool.Exec(t.Context(), `UPDATE studio.business_browser_rate_buckets SET available=0,updated_at=clock_timestamp() WHERE station_id=$1 AND bucket_key=$2`, f.service.station, "source:"+source); e != nil {
		t.Fatal(e)
	}
	body := &browserTrackingBody{}
	r.Body = body
	w = f.serve(t, r)
	if w.Code != 429 || body.reads != 0 || w.Header().Get("Retry-After") == "" {
		t.Fatal("quota did not refuse before reading body")
	}
}

type browserTrackingBody struct{ reads int }

func (b *browserTrackingBody) Read(_ []byte) (int, error) {
	b.reads++
	return 0, errors.New("fixture body must not be read")
}
func (*browserTrackingBody) Close() error { return nil }

func TestBrowserHTTPSharedQuotaAndTargetAuditRollback(t *testing.T) {
	f := newHTTPFlowFixture(t)
	source := strings.Repeat("a", 64)
	if e := f.service.limitHTTP(t.Context(), source); e != nil {
		t.Fatal(e)
	}
	if _, e := f.pool.Exec(t.Context(), `UPDATE studio.business_browser_rate_buckets SET available=5,updated_at=clock_timestamp() WHERE station_id=$1 AND bucket_key=$2`, f.service.station, "source:"+source); e != nil {
		t.Fatal(e)
	}
	copyService := *f.service
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for n := 0; n < 12; n++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- copyService.limitHTTP(t.Context(), source) }()
	}
	wg.Wait()
	close(errs)
	success := 0
	for e := range errs {
		if e == nil {
			success++
		} else if !errors.Is(e, ErrBrowserRateLimited) {
			t.Fatal(e)
		}
	}
	if success != 5 {
		t.Fatal("replica quotas were not shared")
	}
	f.bootstrap(t)
	_, e := f.pool.Exec(t.Context(), `CREATE FUNCTION studio.fail_browser_target() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'injected target audit failure';END;$$;
 CREATE TRIGGER fail_browser_target BEFORE INSERT ON studio.business_browser_flow_targets FOR EACH ROW EXECUTE FUNCTION studio.fail_browser_target()`)
	if e != nil {
		t.Fatal(e)
	}
	w := f.serve(t, f.request(t, "POST", "prepare", `{"target_ref":"`+f.target.ref+`"}`))
	if w.Code != 503 {
		t.Fatal("target write failure not propagated")
	}
	var flows, events int
	var used bool
	if e = f.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM studio.business_browser_flows),(SELECT count(*) FROM studio.business_browser_flow_events),consumed_by IS NOT NULL FROM studio.business_browser_csrf WHERE csrf_id=$1`, f.csrf.ID).Scan(&flows, &events, &used); e != nil || flows != 0 || events != 0 || used {
		t.Fatal("original target write did not rollback all evidence", e)
	}
}

func TestBrowserHTTPRealTLSRoundTripKeepsCookiePossessionRequired(t *testing.T) {
	f := newHTTPFlowFixture(t)
	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	// Controlled TLS loopback transport with an explicit application Host. This
	// is a scripted HTTP test, never an actual browser or real Hub assertion.
	send := func(method, op, body string) (int, http.Header, []byte) {
		r, e := http.NewRequestWithContext(t.Context(), method, server.URL+BrowserHTTPRoot+op, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		r.Host = "studio.example.invalid"
		for _, c := range f.cookies {
			r.AddCookie(c)
		}
		if method == "POST" {
			r.Header.Set("Origin", f.h.boundary.origin)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-CSRF-ID", f.csrf.ID)
			r.Header.Set("X-CSRF-Token", f.csrf.Proof)
		} else if op == "csrf" {
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("Sec-Fetch-Dest", "empty")
			r.Header.Set("Sec-Fetch-Mode", "same-origin")
			r.Header.Set("X-VF-Browser-Request", "csrf")
		}
		// The callback 303 is inspected; do not follow it to a UI fixture.
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		response, e := client.Do(r)
		if e != nil {
			t.Fatal("controlled TLS request failed")
		}
		defer response.Body.Close()
		data, e := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
		if e != nil || len(data) > maxBody {
			t.Fatal("invalid public body")
		}
		for _, c := range response.Cookies() {
			if c.MaxAge > 0 {
				f.cookies = append(f.cookies, c)
			}
		}
		return response.StatusCode, response.Header, data
	}
	status, _, data := send("GET", "csrf", "")
	if status != 200 || json.Unmarshal(data, &f.csrf) != nil || f.csrf.Binding != "" {
		t.Fatal("TLS bootstrap failed")
	}
	status, _, data = send("POST", "prepare", `{"target_ref":"`+f.target.ref+`"}`)
	var prep struct {
		Intent string `json:"intent_id"`
		State  string `json:"state"`
	}
	if status != 201 || json.Unmarshal(data, &prep) != nil {
		t.Fatal("TLS prepare failed")
	}
	f.intent, f.state = prep.Intent, prep.State
	status, _, _ = send("POST", "start", `{"intent_id":"`+f.intent+`","state":"`+f.state+`"}`)
	if status != 200 {
		t.Fatal("TLS start failed")
	}
	q := url.Values{"intent_id": {f.intent}, "state": {f.state}, "handoff_ref": {"fixture-handoff"}}
	status, headers, _ := send("GET", "callback?"+q.Encode(), "")
	if status != 303 || headers.Get("Location") != "/#/settings?browser_intent="+f.intent {
		t.Fatal("TLS callback failed")
	}
	f.peer.mu.Lock()
	before := f.peer.sessions[f.intent].active
	f.peer.mu.Unlock()
	if before {
		t.Fatal("TLS response counted as possession")
	}
	status, _, data = send("POST", "confirm-delivery", `{"intent_id":"`+f.intent+`"}`)
	if status != 200 || strings.TrimSpace(string(data)) != `{"status":"completed"}` {
		t.Fatal("TLS Cookie possession failed")
	}
}
