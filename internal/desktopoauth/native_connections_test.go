package desktopoauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

func TestNativeLoginBindingIsAtomicAndSingleUse(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableNativeHTTPFixture(t, f)
	n := f.h.native
	p, secret, e := n.Prepare(t.Context(), "workbuddy-default")
	if e != nil {
		t.Fatal(e)
	}
	target, digest, e := n.LoginTarget(t.Context(), p.PreparationID, secret)
	if e != nil {
		t.Fatal(e)
	}
	prepare := func() (BrowserCSRFIssue, BrowserFlowStart) {
		proof, e := f.flowFixture.service.IssueCSRF(t.Context())
		if e != nil {
			t.Fatal(e)
		}
		binding, state, e := NewBrowserFlowSecrets()
		if e != nil {
			t.Fatal(e)
		}
		return proof, BrowserFlowStart{BrowserBegin: BrowserBegin{browserTestID(), target.ProviderRef, target.OrganizationID, digest, binding, target.ExpiresAt}, State: state}
	}
	proof, in := prepare()
	_, e = f.flowFixture.service.prepareWithCSRFBinding(t.Context(), proof.BrowserCSRFProof, in, nativeTargetPrefix+p.PreparationID, func(ctx context.Context, tx pgx.Tx) error {
		return n.BindLogin(ctx, tx, p.PreparationID, secret, in.IntentID)
	})
	if e != nil {
		t.Fatal("original prepare", e)
	}
	proof2, in2 := prepare()
	_, e = f.flowFixture.service.prepareWithCSRFBinding(t.Context(), proof2.BrowserCSRFProof, in2, nativeTargetPrefix+p.PreparationID, func(ctx context.Context, tx pgx.Tx) error {
		return n.BindLogin(ctx, tx, p.PreparationID, secret, in2.IntentID)
	})
	if !errors.Is(e, desktopconnection.ErrIdempotency) {
		t.Fatal("second login intent accepted", e)
	}
	var count int
	if e = f.pool.QueryRow(t.Context(), `SELECT count(*) FROM studio.business_browser_flows WHERE intent_id=$1`, in2.IntentID).Scan(&count); e != nil || count != 0 {
		t.Fatal("failed binding left orphan flow", e)
	}
	if _, _, e = n.Create(t.Context(), f.business, browserTestID(), p.PreparationID, secret); !errors.Is(e, desktopconnection.ErrForbidden) {
		t.Fatal("pending login bypassed", e)
	}
	if _, _, e = n.LoginTarget(t.Context(), p.PreparationID, secret); e != nil {
		t.Fatal("binding changed stable target context", e)
	}
}

type nativeContextPeer struct {
	delegate ServiceCaller
	reply    map[string]any
}

func (p *nativeContextPeer) Receiver() string { return "core" }
func (p *nativeContextPeer) Call(ctx context.Context, path string, input any) ([]byte, error) {
	if path != browserServicePrefix+"native-context" {
		return p.delegate.Call(ctx, path, input)
	}
	raw, _ := json.Marshal(input)
	var envelope struct {
		RequestID string `json:"request_id"`
		StationID string `json:"station_id"`
	}
	json.Unmarshal(raw, &envelope)
	return json.Marshal(map[string]any{"request_id": envelope.RequestID, "station_id": envelope.StationID, "code": "ok", "body": p.reply})
}
func TestNativeAuthorityMatchesControlledProviderAndFreshIdentityRevision(t *testing.T) {
	f := newNativeTargetFixture(t)
	f.config.NativeEntries = []nativeEntryRegistration{{"workbuddy-default", f.connection.OrganizationID, "workbuddy", "workbuddy-b01-v1"}}
	f.write(t)
	registration := f.config.Registrations[0]
	identity := f.f.session.identity
	raw, _ := json.Marshal(identity)
	reply := map[string]any{}
	json.Unmarshal(raw, &reply)
	checked := time.Now().UTC()
	for key, value := range map[string]any{"provider_ref": registration.ProviderRef, "issuer": registration.Issuer, "recipient_client_ref": registration.RecipientClientRef, "external_organization_ref": registration.ExternalOrganizationRef, "identity_revision": "real-upstream-revision-fixture", "checked_at": checked, "valid_until": checked.Add(time.Second)} {
		reply[key] = value
	}
	peer := &nativeContextPeer{f.core, reply}
	f.f.flowFixture.service.core.core = peer
	f.f.oauthFixture.service.core.core = peer
	a, e := NewNativeConnectionAuthority(f.target, f.f.flowFixture.service.core)
	if e != nil {
		t.Fatal(e)
	}
	target, e := a.ResolveNativeEntry(t.Context(), "workbuddy-default")
	if e != nil {
		t.Fatal(e)
	}
	out, e := a.AuthorizeNative(t.Context(), f.f.business, target)
	if e != nil || out.DirectoryRevision != "real-upstream-revision-fixture" || out.SessionID != identity.SessionID {
		t.Fatal("native provider context", e)
	}
	for _, key := range []string{"provider_ref", "issuer", "recipient_client_ref", "external_organization_ref", "identity_revision"} {
		old := reply[key]
		reply[key] = ""
		if _, e = a.AuthorizeNative(t.Context(), f.f.business, target); !errors.Is(e, desktopconnection.ErrUnauthorized) {
			t.Fatal("provider binding missing", key, e)
		}
		reply[key] = old
	}
	f.config.NativeEntries[0].OrganizationID = browserTestID()
	f.write(t)
	if _, e = a.AuthorizeNative(t.Context(), f.f.business, target); e == nil {
		t.Fatal("configuration drift accepted")
	}
}

func TestNativePublicRuntimeWithoutReleaseCreatesRealPersistentConnection(t *testing.T) {
	f := newNativeTargetFixture(t)
	f.config.NativeEntries = []nativeEntryRegistration{{"workbuddy-default", f.connection.OrganizationID, "workbuddy", "workbuddy-b01-v1"}}
	f.write(t)
	factory, _ := assembledFactory(t, f, true)
	registration := f.config.Registrations[0]
	raw, _ := json.Marshal(f.f.session.identity)
	reply := map[string]any{}
	json.Unmarshal(raw, &reply)
	checked := time.Now().UTC()
	for key, value := range map[string]any{"provider_ref": registration.ProviderRef, "issuer": registration.Issuer, "recipient_client_ref": registration.RecipientClientRef, "external_organization_ref": registration.ExternalOrganizationRef, "identity_revision": "upstream-runtime-fixture", "checked_at": checked, "valid_until": checked.Add(2 * time.Second)} {
		reply[key] = value
	}
	peer := &nativeContextPeer{f.core, reply}
	cfg := assemblyConfig(t, f, peer)
	runtime, e := desktopconnection.OpenRuntimeWithPublic(t.Context(), cfg, "127.0.0.1:8000", factory)
	if e != nil {
		t.Fatal("native-only runtime depended on release authority", e)
	}
	defer runtime.Close()
	handler := runtime.PublicHandler()
	call := func(r *http.Request) *httptest.ResponseRecorder {
		r.RemoteAddr = "127.0.0.1:43210"
		r.Header.Set("X-Forwarded-For", "192.0.2.10")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	r := f.f.req("POST", NativeConnectionHTTPRoot+"/preparations", map[string]string{"entry_ref": "workbuddy-default"})
	r.Header.Del("Idempotency-Key")
	w := call(r)
	var prep desktopconnection.NativePreparation
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &prep) != nil {
		t.Fatal("assembled native prepare", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("native binding missing")
	}
	r = f.f.req("POST", NativeConnectionHTTPRoot, map[string]string{"preparation_id": prep.PreparationID})
	r.AddCookie(cookies[0])
	key := r.Header.Get("Idempotency-Key")
	w = call(r)
	if w.Code != 201 {
		t.Fatal("assembled native create", w.Code, w.Body.String())
	}
	var c desktopconnection.Connection
	json.Unmarshal(w.Body.Bytes(), &c)
	// Replay after another request still resolves the current actual connection.
	checked = time.Now().UTC()
	reply["checked_at"], reply["valid_until"] = checked, checked.Add(2*time.Second)
	r = f.f.req("POST", NativeConnectionHTTPRoot, map[string]string{"preparation_id": prep.PreparationID})
	r.AddCookie(cookies[0])
	r.Header.Set("Idempotency-Key", key)
	if w = call(r); w.Code != 200 || !strings.Contains(w.Body.String(), c.ConnectionID) {
		t.Fatal("assembled recovery", w.Code)
	}
	if w = call(f.f.req("POST", ConnectionHTTPRoot, f.f.create)); w.Code != 503 {
		t.Fatal("managed path acquired default authority", w.Code)
	}
	if w = call(f.f.req("GET", ConnectionHTTPV2Root, nil)); w.Code != 200 || !strings.Contains(w.Body.String(), c.ConnectionID) || !strings.Contains(w.Body.String(), f.connection.ConnectionID) {
		t.Fatal("mode coexistence", w.Code, w.Body.String())
	}
}
