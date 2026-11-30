package desktopoauth

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type oauthHTTPFixture struct {
	*oauthFixture
	h       *OAuthBrowserHTTPHandler
	proof   BrowserCSRFIssue
	cookies []*http.Cookie
	logs    *bytes.Buffer
}

func newOAuthHTTPFixture(t *testing.T) *oauthHTTPFixture {
	t.Helper()
	f := newOAuthFixture(t, true)
	sources, _ := NewSourceKeys(f.service.station, func() ([]byte, error) { return bytes.Repeat([]byte{17}, 32), nil }, nil)
	logs := new(bytes.Buffer)
	h, e := NewOAuthBrowserHTTPHandler("https://studio.example.invalid", f.service, f.flowFixture.service, sources, slog.New(slog.NewJSONHandler(logs, nil)))
	if e != nil {
		t.Fatal(e)
	}
	proof, e := f.flowFixture.service.IssueCSRF(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	if e = h.boundary.SetCSRFCookie(w, proof); e != nil {
		t.Fatal(e)
	}
	cookies := append(w.Result().Cookies(), &http.Cookie{Name: oauthRequestCookiePrefix + f.ref.RequestID, Value: f.ref.Binding}, &http.Cookie{Name: browserCookieName, Value: f.business})
	return &oauthHTTPFixture{f, h, proof, cookies, logs}
}

func (f *oauthHTTPFixture) request(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, "https://studio.example.invalid"+path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:43210"
	for _, c := range f.cookies {
		r.AddCookie(c)
	}
	if method == "POST" {
		r.Header.Set("Origin", "https://studio.example.invalid")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-ID", f.proof.ID)
		r.Header.Set("X-CSRF-Token", f.proof.Proof)
	}
	return r
}
func (f *oauthHTTPFixture) confirmationBody() string {
	b, _ := json.Marshal(map[string]string{"request_id": f.ref.RequestID})
	return string(b)
}
func (f *oauthHTTPFixture) decisionBody(m OAuthConfirmation) string {
	b, _ := json.Marshal(map[string]string{"request_id": f.ref.RequestID, "authorization_request_id": m.RequestID, "decision": "allow", "csrf_proof": m.CSRFProof})
	return string(b)
}
func (f *oauthHTTPFixture) serve(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func TestOAuthBrowserHTTPAnonymousEntryOnlyPersistsOriginalRequest(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	w := f.serve(f.request("GET", OAuthAuthorizePath+"?"+f.query, ""))
	if w.Code != 303 || !strings.HasPrefix(w.Header().Get("Location"), "/#/settings?oauth_request=") || len(f.core.calls) != 0 || strings.Contains(w.Header().Get("Location"), f.protocol.State) {
		t.Fatal("anonymous authorize redirected externally or called Core", w.Code)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != "/" || cookies[0].Domain != "" || !browserSecret(cookies[0].Value) {
		t.Fatal("original browser cookie unsafe")
	}
	for i := 0; i < 3; i++ {
		f.cookies = append(f.cookies, &http.Cookie{Name: oauthRequestCookiePrefix + browserTestID(), Value: browserTestSecret()})
	}
	w = f.serve(f.request("GET", OAuthAuthorizePath+"?"+f.query, ""))
	if w.Code != 409 || len(w.Result().Cookies()) != 0 {
		t.Fatal("fifth original request accepted")
	}
	if strings.Contains(f.logs.String(), f.protocol.State) || strings.Contains(f.logs.String(), f.ref.Binding) || strings.Contains(f.logs.String(), f.business) {
		t.Fatal("protocol or secrets leaked to log")
	}
}

func TestOAuthBrowserHTTPConfirmationDecisionAndNoCallbackReplay(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	w := f.serve(f.request("POST", OAuthConfirmationPath, f.confirmationBody()))
	var m OAuthConfirmation
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &m) != nil || !browserID(m.RequestID) {
		t.Fatal("model unavailable", w.Code)
	}
	path := "/connections/" + f.protocol.ConnectionID + "/oauth/confirm"
	w = f.serve(f.request("POST", path, f.decisionBody(m)))
	if w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), f.protocol.RedirectURI+"?") || w.Body.Len() != 0 || len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].MaxAge != -1 {
		t.Fatal("decision callback not exact", w.Code)
	}
	w = f.serve(f.request("POST", path, f.decisionBody(m)))
	if w.Code != 403 || f.core.calls["decision"] != 1 || w.Header().Get("Location") != "" {
		t.Fatal("callback replayed")
	}
	for _, secret := range []string{f.ref.Binding, f.business, m.CSRFProof, f.protocol.State} {
		if strings.Contains(f.logs.String(), secret) {
			t.Fatal("secret in outer handler log")
		}
	}
}

func TestOAuthBrowserHTTPRejectsMissingIdentityCrossOriginShadowsAndOpenBody(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("Origin", "https://spoof.example.invalid") },
		func(r *http.Request) { r.Header.Set("X-CSRF-Token", browserTestSecret()) },
		func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: oauthRequestCookiePrefix + f.ref.RequestID, Value: f.ref.Binding})
		},
		func(r *http.Request) { r.Header.Set("Cookie", oauthRequestCookiePrefix+f.ref.RequestID+`="bad"`) },
		func(r *http.Request) { r.URL.RawQuery = "state=forged" },
		func(r *http.Request) {
			r.Body = io.NopCloser(strings.NewReader(`{"request_id":"` + f.ref.RequestID + `","query":"forged"}`))
		},
	} {
		r := f.request("POST", OAuthConfirmationPath, f.confirmationBody())
		mutate(r)
		w := f.serve(r)
		if w.Code != 403 || len(f.core.calls) != 0 {
			t.Fatal("unsafe confirmation reached Core", w.Code)
		}
	}
	r := f.request("POST", OAuthConfirmationPath, f.confirmationBody())
	r.Header.Del("Cookie")
	for _, c := range f.cookies[:2] {
		r.AddCookie(c)
	}
	w := f.serve(r)
	if w.Code != 401 || !strings.Contains(w.Body.String(), "business_login_required") || len(f.core.calls) != 0 {
		t.Fatal("anonymous request synthesized business identity")
	}
}

func TestOAuthBrowserHTTPSharedQuotaBeforeBodyAndUnknownDecision(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	m := f.model(t)
	f.core.loseDecision = true
	w := f.serve(f.request("POST", "/connections/"+f.protocol.ConnectionID+"/oauth/confirm", f.decisionBody(m)))
	if w.Code != 409 || !strings.Contains(w.Body.String(), "authorization_restart_required") || len(w.Result().Cookies()) != 0 {
		t.Fatal("unknown decision advertised retry")
	}
	r := f.request("POST", OAuthConfirmationPath, f.confirmationBody())
	source, _ := f.h.sources.Key(r)
	if _, e := f.pool.Exec(t.Context(), `INSERT INTO studio.business_browser_rate_buckets(station_id,bucket_key,available,updated_at) VALUES($1,$2,0,clock_timestamp()) ON CONFLICT(station_id,bucket_key)DO UPDATE SET available=0,updated_at=clock_timestamp()`, f.service.station, "source:"+source); e != nil {
		t.Fatal(e)
	}
	probe := &browserTrackingBody{}
	r.Body = probe
	w = f.serve(r)
	if w.Code != 429 || probe.reads != 0 || f.core.calls["decision"] != 1 {
		t.Fatal("source refusal read body or reached Core")
	}
}

func TestOAuthBrowserHTTPRealTLSRoundTripKeepsOriginalCookieRequired(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	send := func(r *http.Request) *http.Response {
		t.Helper()
		u := server.URL + r.URL.RequestURI()
		out, _ := http.NewRequest(r.Method, u, r.Body)
		out.Host = "studio.example.invalid"
		out.Header = r.Header.Clone()
		res, e := client.Do(out)
		if e != nil {
			t.Fatal(e)
		}
		return res
	}
	res := send(f.request("GET", OAuthAuthorizePath+"?"+f.query, ""))
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 303 || len(res.Cookies()) != 1 || len(f.core.calls) != 0 {
		t.Fatal("TLS entry failed")
	}
	cookie := res.Cookies()[0]
	f.ref = OAuthBrowserReference{strings.TrimPrefix(cookie.Name, oauthRequestCookiePrefix), cookie.Value}
	f.cookies[1] = cookie
	res = send(f.request("POST", OAuthConfirmationPath, f.confirmationBody()))
	var model OAuthConfirmation
	if e := json.NewDecoder(res.Body).Decode(&model); e != nil || res.StatusCode != 200 {
		t.Fatal("TLS confirmation failed", res.StatusCode, e)
	}
	res.Body.Close()
	r := f.request("POST", "/connections/"+f.protocol.ConnectionID+"/oauth/confirm", f.decisionBody(model))
	r.Header.Del("Cookie")
	r.AddCookie(f.cookies[0])
	r.AddCookie(f.cookies[2])
	res = send(r)
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 403 || f.core.calls["decision"] != 0 {
		t.Fatal("locator without original cookie authorized")
	}
	res = send(f.request("POST", "/connections/"+f.protocol.ConnectionID+"/oauth/confirm", f.decisionBody(model)))
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 302 || !strings.HasPrefix(res.Header.Get("Location"), f.protocol.RedirectURI+"?") || f.core.calls["decision"] != 1 {
		t.Fatal("TLS decision failed", res.StatusCode)
	}
}
