package desktopoauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestBrowserResumePhaseProtectsUncertainExchange(t *testing.T) {
	now := time.Now().UTC()
	attempted := now.Add(-time.Second)
	after := attempted.Add(65 * time.Second)
	f := browserFlowFact{created: now.Add(-time.Minute), expires: now.Add(time.Minute), status: "cookie_pending", attempted: &attempted, recoverAfter: &after}
	if phase, seconds, e := resumePhase(f, true, now); e != nil || phase != "confirm" || seconds != 64 {
		t.Fatal("confirmation lost original safety guard", phase, seconds, e)
	}
	if phase, seconds, e := resumePhase(f, false, now); e != nil || phase != "wait" || seconds != 64 {
		t.Fatal("early recovery permitted", phase, seconds, e)
	}
	attempted = now.Add(-65 * time.Second)
	after = attempted.Add(65 * time.Second)
	if phase, seconds, e := resumePhase(f, false, now); e != nil || phase != "recover" || seconds != 0 {
		t.Fatal("guard boundary not conservative", phase, seconds, e)
	}
	f.status = "completed"
	if phase, _, e := resumePhase(f, false, now); e != nil || phase != "terminal" {
		t.Fatal("completed allowed cleanup")
	}
	f.status = "cookie_pending"
	f.recoverAfter = nil
	if _, _, e := resumePhase(f, false, now); e == nil {
		t.Fatal("missing guard accepted")
	}
	f.status = "prepared"
	f.created = now.Add(time.Second)
	if _, _, e := resumePhase(f, true, now); e == nil {
		t.Fatal("future source accepted")
	}
}

type resumeFixture struct {
	*nativeTargetFixture
	h             *BrowserHTTPHandler
	cookies       []*http.Cookie
	intent, state string
}

func newResumeFixture(t *testing.T) *resumeFixture {
	return newResumeFixtureTTL(t, 4*time.Minute)
}
func newResumeFixtureTTL(t *testing.T, ttl time.Duration) *resumeFixture {
	t.Helper()
	n := newNativeTargetFixture(t)
	n.config.Registrations[0].ProviderRef = centerBrowserProvider
	n.config.ExpiresAt = time.Now().UTC().Add(ttl)
	n.write(t)
	h, e := NewBrowserHTTPHandler(n.f.store.PublicOrigin(), n.f.flowFixture.service, n.f.h.sources, n.target, []BrowserNavigation{centerNavigation()}, n.f.h.logger)
	if e != nil {
		t.Fatal(e)
	}
	f := &resumeFixture{nativeTargetFixture: n, h: h, cookies: []*http.Cookie{{Name: oauthRequestCookiePrefix + n.ref.RequestID, Value: n.ref.Binding}}}
	for _, c := range n.f.cookies {
		if strings.HasPrefix(c.Name, browserCSRFCookiePrefix) {
			f.cookies = append(f.cookies, c)
		}
	}
	w := f.send(t, "prepare", `{"target_ref":"oauth:`+f.ref.RequestID+`"}`)
	var p struct{ Intent, State string }
	var v map[string]string
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatal("prepare", w.Code)
	}
	p.Intent, p.State = v["intent_id"], v["state"]
	f.intent, f.state = p.Intent, p.State
	f.cookies = append(f.cookies, w.Result().Cookies()...)
	return f
}
func (f *resumeFixture) req(t *testing.T, op, body string) *http.Request {
	t.Helper()
	r := f.f.oauthHTTPFixture.request("POST", BrowserHTTPRoot+op, body)
	r.Header.Del("Cookie")
	for _, c := range f.cookies {
		r.AddCookie(c)
	}
	if op == "callback" {
		r.Header.Del("X-CSRF-ID")
		r.Header.Del("X-CSRF-Token")
		r.Header.Set("X-VF-Browser-Request", "handoff")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set("Sec-Fetch-Mode", "cors")
	}
	return r
}
func (f *resumeFixture) send(t *testing.T, op, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, f.req(t, op, body))
	return w
}
func (f *resumeFixture) items(t *testing.T) []BrowserResumeItem {
	t.Helper()
	w := f.send(t, "resume", `{}`)
	var out struct {
		Items []BrowserResumeItem `json:"items"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Items == nil || len(w.Result().Cookies()) != 0 {
		t.Fatal("resume not readonly closed projection", w.Code)
	}
	return out.Items
}
func (f *resumeFixture) exchange(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	if w := f.send(t, "start", `{"intent_id":"`+f.intent+`","state":"`+f.state+`"}`); w.Code != 200 {
		t.Fatal("start", w.Code)
	}
	w := f.send(t, "callback", `{"state":"`+f.state+`","handoff_ref":"fixture-handoff"}`)
	if w.Code != 200 {
		t.Fatal("callback", w.Code)
	}
	return w
}
func TestBrowserResumeOriginalProjectionIsReadOnly(t *testing.T) {
	f := newResumeFixture(t)
	before := len(f.core.calls)
	var revision, events int64
	if f.f.pool.QueryRow(t.Context(), `SELECT revision FROM studio.business_browser_flows WHERE intent_id=$1`, f.intent).Scan(&revision) != nil {
		t.Fatal("read")
	}
	if f.f.pool.QueryRow(t.Context(), `SELECT count(*) FROM studio.business_browser_flow_events WHERE intent_id=$1`, f.intent).Scan(&events) != nil {
		t.Fatal("events")
	}
	items := f.items(t)
	if len(items) != 1 || items[0].IntentID != f.intent || items[0].OAuthRequest != f.ref.RequestID || items[0].Phase != "cancel" || items[0].RetryAfterSeconds != 0 || len(f.core.calls) != before {
		t.Fatal("wrong original projection or Core side effect")
	}
	w := f.send(t, "resume", `{}`)
	for _, secret := range []string{f.ref.Binding, f.state, "fixture-handoff", "fixture-external-org", "session_id", "context_sha256"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatal("private data exported")
		}
	}
	var after, afterEvents int64
	_ = f.f.pool.QueryRow(t.Context(), `SELECT revision FROM studio.business_browser_flows WHERE intent_id=$1`, f.intent).Scan(&after)
	_ = f.f.pool.QueryRow(t.Context(), `SELECT count(*) FROM studio.business_browser_flow_events WHERE intent_id=$1`, f.intent).Scan(&afterEvents)
	if revision != after || events != afterEvents {
		t.Fatal("projection mutated flow")
	}
	// Independent original OAuth Cookie missing => cleanup only, never another target.
	saved := f.cookies
	f.cookies = nil
	for _, c := range saved {
		if !strings.HasPrefix(c.Name, oauthRequestCookiePrefix) {
			f.cookies = append(f.cookies, c)
		}
	}
	items = f.items(t)
	if len(items) != 1 || items[0].OAuthRequest != "" || items[0].Phase != "cancel" {
		t.Fatal("missing original OAuth proof exported request")
	}
	f.cookies = saved
	if os.Remove(f.path) != nil {
		t.Fatal("remove config")
	}
	if w := f.send(t, "resume", `{}`); w.Code != 503 {
		t.Fatal("missing config cached as cleanup", w.Code)
	}
}
func TestBrowserResumeRejectsShadowAndForeignCookies(t *testing.T) {
	f := newResumeFixture(t)
	for _, mutate := range []func(*http.Request){func(r *http.Request) { r.Header.Set("Origin", "https://foreign.example.invalid") }, func(r *http.Request) { r.Header.Del("X-CSRF-Token") }, func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: browserFlowCookiePrefix + f.intent, Value: browserTestSecret()})
	}, func(r *http.Request) { r.Header.Add("Cookie", browserFlowCookiePrefix+"broken") }, func(r *http.Request) {
		r.Header.Add("Cookie", browserFlowCookiePrefix+browserTestID()+`="`+browserTestSecret()+`"`)
	}, func(r *http.Request) {
		r.Header.Add("Cookie", browserFlowCookiePrefix+browserTestID()+"="+browserTestSecret())
	}} {
		r := f.req(t, "resume", `{}`)
		mutate(r)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("unproven browser accepted", w.Code)
		}
	}
	for _, body := range []string{`{"intent_id":"` + f.intent + `"}`, `{"items":[]}`, `{} {}`} {
		if w := f.send(t, "resume", body); w.Code != 403 {
			t.Fatal("open input", w.Code)
		}
	}
	saved := f.cookies
	f.cookies = nil
	for _, c := range saved {
		if !strings.HasPrefix(c.Name, browserFlowCookiePrefix) {
			f.cookies = append(f.cookies, c)
		}
	}
	if items := f.items(t); len(items) != 0 {
		t.Fatal("empty browser invented original flow")
	}
	f.cookies = saved
	// Another Station's controller cannot discover this Station's original rows.
	copyHandler := *f.h
	copyFlows := *f.h.flows
	copyFlows.station = browserTestID()
	copyHandler.flows = &copyFlows
	w := httptest.NewRecorder()
	copyHandler.ServeHTTP(w, f.req(t, "resume", `{}`))
	if w.Code != 403 {
		t.Fatal("cross Station leak", w.Code)
	}

}
func TestBrowserResumeLostCallbackAndBlockedCookieRecovery(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "blockedCookie", true: "lostCoreResponse"}[lost], func(t *testing.T) {
			f := newResumeFixture(t)
			t.Parallel()
			if lost {
				if w := f.send(t, "start", `{"intent_id":"`+f.intent+`","state":"`+f.state+`"}`); w.Code != 200 {
					t.Fatal(w.Code)
				}
				f.f.flowFixture.peer.loseComplete = true
				if w := f.send(t, "callback", `{"state":"`+f.state+`","handoff_ref":"fixture-handoff"}`); w.Code != 503 {
					t.Fatal("did not lose response", w.Code)
				}
			} else {
				f.exchange(t)
			} // Deliberately discard the outgoing business Cookie.
			items := f.items(t)
			if len(items) != 1 || items[0].IntentID != f.intent || items[0].RetryAfterSeconds < 1 || items[0].RetryAfterSeconds > 65 {
				t.Fatal("lost original guard")
			}
			if !lost && items[0].Phase != "confirm" {
				t.Fatal("cannot check possession")
			}
			if lost && items[0].Phase != "wait" {
				t.Fatal("uncertain exchange can recover early")
			}
			if w := f.send(t, "confirm-delivery", `{"intent_id":"`+f.intent+`"}`); w.Code != 403 {
				t.Fatal("blocked Cookie counted as delivery", w.Code)
			}
			if w := f.send(t, "recover", `{"intent_id":"`+f.intent+`"}`); w.Code != 409 {
				t.Fatal("early cleanup", w.Code)
			}
			// Preserve production immutable time evidence: wait for the real guard.
			time.Sleep(65*time.Second + 100*time.Millisecond)
			items = f.items(t)
			if items[0].RetryAfterSeconds != 0 {
				t.Fatal("window did not open")
			}
			w := f.send(t, "recover", `{"intent_id":"`+f.intent+`"}`)
			if w.Code != 200 {
				t.Fatal("safe pending recovery", w.Code)
			}
			if len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].MaxAge != -1 {
				t.Fatal("original Cookie not cleared")
			}
			if items := f.items(t); len(items) != 1 || items[0].Phase != "terminal" {
				t.Fatal("uncleared client Cookie not observable")
			}
			saved := f.cookies
			f.cookies = nil
			for _, c := range saved {
				if c.Name != browserFlowCookiePrefix+f.intent {
					f.cookies = append(f.cookies, c)
				}
			}
			if items := f.items(t); len(items) != 0 {
				t.Fatal("roundtrip Cookie clear not proved")
			}
			// Same original OAuth target still valid; no replacement request was invented.
			if _, e := f.resolve(t); e != nil {
				t.Fatal("original target cannot reopen", e)
			}
			if f.f.flowFixture.calls("complete") != 1 || f.f.flowFixture.calls("recover") != 1 {
				t.Fatal("replayed exchange or cleanup")
			}
		})
	}
}
func TestBrowserResumeActiveAndExpiredNeverReissue(t *testing.T) {
	f := newResumeFixture(t)
	w := f.exchange(t)
	f.cookies = append(f.cookies, w.Result().Cookies()...)
	if w := f.send(t, "confirm-delivery", `{"intent_id":"`+f.intent+`"}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	// Simulate loss of the confirm response: retain the old Flow Cookie locally.
	if items := f.items(t); items[0].Phase != "confirm" {
		t.Fatal("lost confirm cannot be checked")
	}
	if w := f.send(t, "recover", `{"intent_id":"`+f.intent+`"}`); w.Code != 409 {
		t.Fatal("completed cleanup", w.Code)
	}
	if w := f.send(t, "cancel", `{"intent_id":"`+f.intent+`"}`); w.Code != 409 {
		t.Fatal("active cancelled", w.Code)
	}
	g := newResumeFixtureTTL(t, 3*time.Second)
	// Original flow expires naturally; never rewrite immutable timestamps.
	time.Sleep(3100 * time.Millisecond)
	items := g.items(t)
	if items[0].Phase != "cancel" || items[0].OAuthRequest != "" {
		t.Fatal("expired target reopened")
	}
	if w := g.send(t, "cancel", `{"intent_id":"`+g.intent+`"}`); w.Code != 200 {
		t.Fatal("expired cleanup", w.Code)
	}
}

func TestBrowserResumeFourOriginalCookiesBounded(t *testing.T) {
	f := newHandoffFixture(t)
	for i := 0; i < 4; i++ {
		f.prepareHTTP(t)
	}
	w := f.serve(t, f.request(t, "POST", "resume", `{}`))
	var out struct {
		Items []BrowserResumeItem `json:"items"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Items) != 4 {
		t.Fatal("four originals", w.Code)
	}
	for i, item := range out.Items {
		if item.OAuthRequest != "" || item.Phase != "cancel" {
			t.Fatal("nonnative target acquired identity")
		}
		if i > 0 && item.CreatedAt.Before(out.Items[i-1].CreatedAt) {
			t.Fatal("unstable ordering")
		}
	}
	r := f.request(t, "POST", "resume", `{}`)
	r.AddCookie(&http.Cookie{Name: browserFlowCookiePrefix + browserTestID(), Value: browserTestSecret()})
	if w = f.serve(t, r); w.Code != 403 {
		t.Fatal("fifth flow accepted", w.Code)
	}
}
