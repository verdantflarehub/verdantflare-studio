package desktopoauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

type nativeHTTPAuthorityFixture struct {
	target   desktopconnection.NativeTarget
	identity desktopconnection.NativeIdentity
}

func (f *nativeHTTPAuthorityFixture) ResolveNativeEntry(context.Context, string) (desktopconnection.NativeTarget, error) {
	return f.target, nil
}
func (f *nativeHTTPAuthorityFixture) AuthorizeNative(context.Context, string, desktopconnection.NativeTarget) (desktopconnection.NativeIdentity, error) {
	i := f.identity
	i.CheckedAt = time.Now()
	i.ValidUntil = i.CheckedAt.Add(2 * time.Second)
	return i, nil
}
func enableNativeHTTPFixture(t *testing.T, f *connectionHTTPFixture) {
	t.Helper()
	p := f.session.identity
	a := &nativeHTTPAuthorityFixture{target: desktopconnection.NativeTarget{StationID: p.StationID, OrganizationID: p.OrganizationID, PublicOrigin: f.store.PublicOrigin(), EnvironmentRef: "dev", ProviderRef: "fixture-provider", EntryRef: "workbuddy-default", ConfigSHA256: strings.Repeat("a", 64), HostProductID: "workbuddy", ScopeID: "workbuddy-b01-v1", ExpiresAt: time.Now().Add(time.Hour)}, identity: desktopconnection.NativeIdentity{BrowserEvidenceIdentity: desktopconnection.BrowserEvidenceIdentity{BrowserIdentity: desktopconnection.BrowserIdentity{StationID: p.StationID, OrganizationID: p.OrganizationID, SubjectID: p.SubjectID, Kind: p.Kind}, SessionID: p.SessionID, MappingID: p.MappingID, MappingEpoch: p.MappingEpoch, UserRevocationVersion: p.UserRevocationVersion, ExpiresAt: p.ExpiresAt}, DirectoryRevision: "fixture-identity-revision"}}
	n, e := desktopconnection.NewNativeConnections(f.store, a)
	if e != nil {
		t.Fatal(e)
	}
	f.h.native = n
}
func TestNativeHTTPStrictCreationNullUnionAndLegacyBoundary(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableNativeHTTPFixture(t, f)
	f.h.store = f.store
	req := f.req("POST", NativeConnectionHTTPRoot+"/preparations", map[string]string{"entry_ref": "workbuddy-default"})
	req.Header.Del("Idempotency-Key")
	w := f.call(t, req)
	var preparation desktopconnection.NativePreparation
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &preparation) != nil {
		t.Fatal("prepare", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].Path != "/" || cookies[0].Domain != "" || cookies[0].SameSite != http.SameSiteLaxMode || strings.Contains(w.Body.String(), cookies[0].Value) {
		t.Fatal("preparation secret boundary")
	}
	create := func(key string, ownCookie bool) *http.Request {
		r := f.req("POST", NativeConnectionHTTPRoot, map[string]string{"preparation_id": preparation.PreparationID})
		r.Header.Set("Idempotency-Key", key)
		if ownCookie {
			r.AddCookie(cookies[0])
		}
		return r
	}
	key := browserTestID()
	if w = f.call(t, create(key, false)); w.Code != 403 {
		t.Fatal("ID replaced cookie", w.Code)
	}
	w = f.call(t, create(key, true))
	if w.Code != 201 {
		t.Fatal("native create", w.Code, w.Body.String())
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(w.Body.Bytes(), &fields) != nil {
		t.Fatal("decode")
	}
	for _, k := range []string{"intent_id", "release_id", "manifest_sha256"} {
		if string(fields[k]) != "null" {
			t.Fatal("native release not null", k, string(fields[k]))
		}
	}
	if string(fields["schema_version"]) != "2" || string(fields["connection_mode"]) != `"native_mcp"` || string(fields["mcp_resource"]) == "" {
		t.Fatal("versioned union")
	}
	var c desktopconnection.Connection
	json.Unmarshal(w.Body.Bytes(), &c)
	if w = f.call(t, create(key, true)); w.Code != 200 {
		t.Fatal("response-loss retry", w.Code)
	}
	if w = f.call(t, f.req("GET", ConnectionHTTPRoot+"/"+c.ConnectionID, nil)); w.Code != 409 || !strings.Contains(w.Body.String(), "CLIENT_UPGRADE_REQUIRED") {
		t.Fatal("legacy native detail", w.Code)
	}
	if w = f.call(t, f.req("GET", ConnectionHTTPRoot, nil)); w.Code != 200 || strings.Contains(w.Body.String(), c.ConnectionID) {
		t.Fatal("legacy native list", w.Code)
	}
	if w = f.call(t, f.req("GET", ConnectionHTTPV2Root+"/"+c.ConnectionID, nil)); w.Code != 200 || !strings.Contains(w.Body.String(), `"connection_mode":"native_mcp"`) {
		t.Fatal("union detail", w.Code, w.Body.String())
	}
	if w = f.call(t, f.req("GET", ConnectionHTTPV2Root, nil)); w.Code != 200 || !strings.Contains(w.Body.String(), c.ConnectionID) {
		t.Fatal("union list", w.Code)
	}
	r := f.req("POST", NativeConnectionHTTPRoot+"/preparations", nil)
	r.Header.Del("Idempotency-Key")
	r.Body = http.NoBody
	if w = f.call(t, r); w.Code != 400 {
		t.Fatal("missing controlled entry", w.Code)
	}
	for _, body := range []string{`{"entry_ref":"workbuddy-default","entry_ref":"spoof"}`, `{"entry_ref":"workbuddy-default","organization_id":"` + browserTestID() + `"}`, `{"entry_ref":"` + strings.Repeat("a", 1100) + `"}`} {
		r = f.req("POST", NativeConnectionHTTPRoot+"/preparations", nil)
		r.Header.Del("Idempotency-Key")
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
		if w = f.call(t, r); w.Code != 400 {
			t.Fatal("open request accepted", w.Code)
		}
	}
}
