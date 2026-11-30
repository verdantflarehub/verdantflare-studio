package desktopoauth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

type connectionIntentFixture struct {
	err          error
	panicMessage string
}

func (f *connectionIntentFixture) CheckIntent(context.Context, desktopconnection.BrowserIdentity, desktopconnection.CreateRequest) error {
	if f.panicMessage != "" {
		panic(f.panicMessage)
	}
	return f.err
}

// Real Store and browser consumer over PostgreSQL; Core identity and signed
// release intent are explicit protocol fixtures, never a production fallback.
type connectionHTTPFixture struct {
	*oauthHTTPFixture
	h       *ConnectionHTTPHandler
	store   *desktopconnection.Store
	intent  *connectionIntentFixture
	session *flowSessionFixture
	create  desktopconnection.CreateRequest
}

func newConnectionHTTPFixture(t *testing.T) *connectionHTTPFixture {
	t.Helper()
	f := newOAuthHTTPFixture(t)
	identity := browserIdentityFixture(f.service.station)
	session := &flowSessionFixture{delivery: BrowserDelivery{identity.SessionID, f.business, identity.ExpiresAt, "pending_delivery"}, identity: identity, active: true}
	f.flowFixture.peer.sessions[browserTestID()] = session
	intent := &connectionIntentFixture{}
	store, e := desktopconnection.New(f.pool, identity.StationID, "https://studio.example.invalid", "dev", f.flowFixture.service.core, intent)
	if e != nil {
		t.Fatal(e)
	}
	h, e := NewConnectionHTTPHandler("https://studio.example.invalid", store, f.flowFixture.service, f.h.sources, slog.New(slog.NewJSONHandler(f.logs, nil)))
	if e != nil {
		t.Fatal(e)
	}
	create := desktopconnection.CreateRequest{IntentID: browserTestID(), DeviceID: "fixture-device", HostProductID: "workbuddy", ScopeID: "fixture-scope", EnvironmentRef: "dev", ReleaseID: "fixture-release", ManifestSHA256: strings.Repeat("d", 64), Label: "Fixture desktop"}
	return &connectionHTTPFixture{f, h, store, intent, session, create}
}
func (f *connectionHTTPFixture) req(method, path string, value any) *http.Request {
	body := ""
	if value != nil {
		b, _ := json.Marshal(value)
		body = string(b)
	}
	r := f.oauthHTTPFixture.request(method, path, body)
	if method == "GET" {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set("Sec-Fetch-Mode", "same-origin")
		r.Header.Set("X-CSRF-ID", f.proof.ID)
		r.Header.Set("X-CSRF-Token", f.proof.Proof)
	} else {
		r.Header.Set("Origin", "https://studio.example.invalid")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-ID", f.proof.ID)
		r.Header.Set("X-CSRF-Token", f.proof.Proof)
		r.Header.Set("Idempotency-Key", browserTestID())
	}
	return r
}
func (f *connectionHTTPFixture) call(t *testing.T, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unsafe response headers")
	}
	return w
}
func (f *connectionHTTPFixture) makeConnection(t *testing.T) desktopconnection.Connection {
	t.Helper()
	w := f.call(t, f.req("POST", ConnectionHTTPRoot, f.create))
	var c desktopconnection.Connection
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &c) != nil || !browserID(c.ConnectionID) || c.ConfigSHA256 != nil {
		t.Fatal("connection create failed", w.Code)
	}
	return c
}

func TestConnectionHTTPCreateReplayConflictAndConditionalMaintenance(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	r := f.req("POST", ConnectionHTTPRoot, f.create)
	key := r.Header.Get("Idempotency-Key")
	w := f.call(t, r)
	var c desktopconnection.Connection
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &c) != nil || w.Header().Get("ETag") != `"1"` {
		t.Fatal("create failed", w.Code)
	}
	r = f.req("POST", ConnectionHTTPRoot, f.create)
	r.Header.Set("Idempotency-Key", key)
	w = f.call(t, r)
	var replay desktopconnection.Connection
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &replay) != nil || replay.ConnectionID != c.ConnectionID {
		t.Fatal("create retry made another connection")
	}
	w = f.call(t, f.req("POST", ConnectionHTTPRoot, f.create))
	var conflict struct{ Code, ConnectionID string }
	var data map[string]json.RawMessage
	_ = json.Unmarshal(w.Body.Bytes(), &data)
	_ = json.Unmarshal(data["code"], &conflict.Code)
	_ = json.Unmarshal(data["connection_id"], &conflict.ConnectionID)
	if w.Code != 409 || conflict.Code != "CONNECTION_EXISTS" || conflict.ConnectionID != c.ConnectionID {
		t.Fatal("conflict did not return current owner reference", w.Code)
	}
	path := ConnectionHTTPRoot + "/" + c.ConnectionID
	r = f.req("PATCH", path, map[string]string{"label": "Renamed"})
	w = f.call(t, r)
	if w.Code != 428 {
		t.Fatal("missing condition accepted")
	}
	r = f.req("PATCH", path, map[string]string{"label": "Renamed"})
	r.Header.Set("If-Match", `"2"`)
	w = f.call(t, r)
	if w.Code != 412 {
		t.Fatal("stale condition accepted", w.Code)
	}
	r = f.req("PATCH", path, map[string]string{"label": "Renamed"})
	r.Header.Set("If-Match", `"1"`)
	patchKey := r.Header.Get("Idempotency-Key")
	w = f.call(t, r)
	if w.Code != 200 || w.Header().Get("ETag") != `"2"` {
		t.Fatal("conditional patch failed", w.Code)
	}
	r = f.req("PATCH", path, map[string]string{"label": "Renamed"})
	r.Header.Set("If-Match", `"1"`)
	r.Header.Set("Idempotency-Key", patchKey)
	w = f.call(t, r)
	if w.Code != 200 || w.Header().Get("ETag") != `"2"` {
		t.Fatal("patch retry incremented revision")
	}
	r = f.req("PATCH", path, map[string]string{"label": "Different"})
	r.Header.Set("If-Match", `"1"`)
	r.Header.Set("Idempotency-Key", patchKey)
	w = f.call(t, r)
	if w.Code != 409 {
		t.Fatal("idempotency mutation accepted")
	}
	r = f.req("DELETE", path, struct{}{})
	r.Header.Set("If-Match", `"2"`)
	deleteKey := r.Header.Get("Idempotency-Key")
	w = f.call(t, r)
	var rev desktopconnection.Revocation
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &rev) != nil || rev.Status != "pending" || w.Header().Get("ETag") != `"3"` {
		t.Fatal("delete invented applied revocation", w.Code)
	}
	r = f.req("DELETE", path, struct{}{})
	r.Header.Set("If-Match", `"2"`)
	r.Header.Set("Idempotency-Key", deleteKey)
	w = f.call(t, r)
	var again desktopconnection.Revocation
	_ = json.Unmarshal(w.Body.Bytes(), &again)
	if w.Code != 202 || again.OperationID != rev.OperationID {
		t.Fatal("delete retry created another outbox")
	}
	w = f.call(t, f.req("GET", path, nil))
	if w.Code != 404 {
		t.Fatal("deleted connection still visible")
	}
	w = f.call(t, f.req("GET", ConnectionHTTPRoot+"/revocations/"+rev.OperationID, nil))
	var state desktopconnection.RevocationState
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state.Status != "pending" || state.CheckedAt != nil {
		t.Fatal("deleted connection lost truthful revocation state")
	}
	if strings.Contains(f.logs.String(), f.business) || strings.Contains(f.logs.String(), f.proof.Proof) {
		t.Fatal("secret reached logs")
	}
}

func TestConnectionHTTPUserIsolationCursorAndRevokedIdentity(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	c := f.makeConnection(t)
	second := f.create
	second.DeviceID = "fixture-other-device"
	if _, e := f.store.Create(t.Context(), f.business, browserTestID(), second); e != nil {
		t.Fatal(e)
	}
	w := f.call(t, f.req("GET", ConnectionHTTPRoot+"?limit=1", nil))
	var page desktopconnection.ConnectionPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatal("page boundary missing")
	}
	original := f.session.identity
	f.session.identity.SubjectID = browserTestID()
	for _, r := range []*http.Request{f.req("GET", ConnectionHTTPRoot+"/"+c.ConnectionID, nil), f.req("DELETE", ConnectionHTTPRoot+"/"+c.ConnectionID, struct{}{})} {
		if r.Method == "DELETE" {
			r.Header.Set("If-Match", `"1"`)
		}
		w = f.call(t, r)
		if w.Code != 404 {
			t.Fatal("foreign connection discoverable", w.Code)
		}
	}
	w = f.call(t, f.req("GET", ConnectionHTTPRoot, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatal("foreign list exposed records")
	}
	w = f.call(t, f.req("GET", ConnectionHTTPRoot+"?cursor="+page.NextCursor, nil))
	if w.Code != 400 {
		t.Fatal("foreign cursor accepted", w.Code)
	}
	f.session.identity = original
	f.session.revoked = true
	w = f.call(t, f.req("GET", ConnectionHTTPRoot, nil))
	if w.Code != 401 {
		t.Fatal("revoked browser cached", w.Code)
	}
	var count int
	_ = f.pool.QueryRow(t.Context(), `SELECT count(*)FROM studio.desktop_credential_outbox`).Scan(&count)
	if count != 0 {
		t.Fatal("foreign deletion wrote outbox")
	}
}

func TestConnectionHTTPRejectsHeaderBodyAndOriginForgeryBeforeIdentity(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("Origin", "https://spoof.example.invalid") },
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer fake") },
		func(r *http.Request) { r.Header.Set("X-CSRF-Token", browserTestSecret()) },
		func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: browserCSRFCookiePrefix + f.proof.ID, Value: f.proof.Binding})
		},
		func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(`{"user_id":"forged"}`)) },
	} {
		r := f.req("POST", ConnectionHTTPRoot, f.create)
		mutate(r)
		w := f.call(t, r)
		if w.Code != 400 && w.Code != 403 {
			t.Fatal("forged request accepted", w.Code)
		}
	}
	if f.flowFixture.peer.calls["resolve"] != 0 {
		t.Fatal("forged request reached identity")
	}
	for _, query := range []string{"limit=0", "limit=101", "limit=01", "limit=1&limit=2", "subject_id=forged", "cursor=%ZZ"} {
		w := f.call(t, f.req("GET", ConnectionHTTPRoot+"?"+query, nil))
		if w.Code != 400 {
			t.Fatal("open list query accepted", query, w.Code)
		}
	}
	r := f.req("GET", ConnectionHTTPRoot, nil)
	r.Header.Del("Sec-Fetch-Site")
	if w := f.call(t, r); w.Code != 403 {
		t.Fatal("navigation read accepted")
	}
	for _, revision := range []string{`W/"1"`, `*`, `"01"`, `"1", "2"`, `"0"`, `"9223372036854775808"`} {
		r := f.req("PATCH", ConnectionHTTPRoot+"/"+browserTestID(), map[string]string{"label": "x"})
		r.Header.Set("If-Match", revision)
		if w := f.call(t, r); w.Code != 400 {
			t.Fatal("ambiguous revision accepted")
		}
	}
}

func TestConnectionHTTPAuditFailureAndMissingIntentNeverCommit(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	f.intent.err = desktopconnection.ErrForbidden
	w := f.call(t, f.req("POST", ConnectionHTTPRoot, f.create))
	if w.Code != 403 {
		t.Fatal("denied release accepted")
	}
	f.intent.err = nil
	if _, e := f.pool.Exec(t.Context(), `CREATE FUNCTION studio.fail_connection_http_audit()RETURNS trigger LANGUAGE plpgsql AS $$BEGIN IF NEW.action LIKE 'desktop-connection.%' THEN RAISE EXCEPTION 'fixture audit failure';END IF;RETURN NEW;END;$$;CREATE TRIGGER fail_connection_http_audit BEFORE INSERT ON studio.studio_events FOR EACH ROW EXECUTE FUNCTION studio.fail_connection_http_audit()`); e != nil {
		t.Fatal(e)
	}
	w = f.call(t, f.req("POST", ConnectionHTTPRoot, f.create))
	if w.Code != 503 {
		t.Fatal("audit failure returned success")
	}
	var count int
	_ = f.pool.QueryRow(t.Context(), `SELECT count(*)FROM studio.desktop_connections`).Scan(&count)
	if count != 0 {
		t.Fatal("audit failure left partial connection")
	}
	store, e := desktopconnection.New(f.pool, f.service.station, "https://studio.example.invalid", "dev", f.flowFixture.service.core, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.h.store = store
	w = f.call(t, f.req("POST", ConnectionHTTPRoot, f.create))
	if w.Code != 503 {
		t.Fatal("missing real intent adapter bypassed")
	}
}

func TestConnectionHTTPLargePageSourceQuotaAndPanicAreAtomic(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	for i := 0; i < 30; i++ {
		r := f.create
		r.DeviceID = fmt.Sprintf("fixture-device-%02d", i)
		r.Label = strings.Repeat("L", 128)
		if _, e := f.store.Create(t.Context(), f.business, browserTestID(), r); e != nil {
			t.Fatal(e)
		}
	}
	w := f.call(t, f.req("GET", ConnectionHTTPRoot+"?limit=100", nil))
	var page desktopconnection.ConnectionPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 30 || w.Body.Len() <= maxBody {
		t.Fatal("large page truncated at OAuth limit", w.Code, w.Body.Len())
	}
	f.intent.panicMessage = "fixture-private-error?token=do-not-log"
	w = f.call(t, f.req("POST", ConnectionHTTPRoot, f.create))
	if w.Code != 503 || strings.Contains(w.Body.String(), "do-not-log") || strings.Contains(f.logs.String(), "do-not-log") {
		t.Fatal("panic leaked or committed half response")
	}
	r := f.req("POST", ConnectionHTTPRoot, f.create)
	source, _ := f.h.sources.Key(r)
	if _, e := f.pool.Exec(t.Context(), `UPDATE studio.business_browser_rate_buckets SET available=0,updated_at=clock_timestamp() WHERE station_id=$1 AND bucket_key=$2`, f.service.station, "source:"+source); e != nil {
		t.Fatal(e)
	}
	probe := &browserTrackingBody{}
	r.Body = probe
	w = f.call(t, r)
	if w.Code != 429 || probe.reads != 0 {
		t.Fatal("rate refusal read body")
	}
}

func TestConnectionHTTPRealTLSRoundTripKeepsBrowserProofRequired(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	client := server.Client()
	send := func(r *http.Request) *http.Response {
		t.Helper()
		out, _ := http.NewRequest(r.Method, server.URL+r.URL.RequestURI(), r.Body)
		out.Host = "studio.example.invalid"
		out.Header = r.Header.Clone()
		res, e := client.Do(out)
		if e != nil {
			t.Fatal(e)
		}
		return res
	}
	res := send(f.req("POST", ConnectionHTTPRoot, f.create))
	var c desktopconnection.Connection
	e := json.NewDecoder(res.Body).Decode(&c)
	res.Body.Close()
	if e != nil || res.StatusCode != 201 {
		t.Fatal("TLS create failed", e, res.StatusCode)
	}
	r := f.req("GET", ConnectionHTTPRoot+"/"+c.ConnectionID, nil)
	r.Header.Del("Cookie")
	res = send(r)
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatal("TLS read without original CSRF Cookie accepted")
	}
	res = send(f.req("GET", ConnectionHTTPRoot+"/"+c.ConnectionID, nil))
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal("TLS authenticated read failed")
	}
}
