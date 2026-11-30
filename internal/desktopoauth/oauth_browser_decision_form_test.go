package desktopoauth

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func decisionFormValues(in oauthBrowserInput, id, proof string) url.Values {
	return url.Values{
		"request_id": {in.RequestID}, "authorization_request_id": {in.Authorization},
		"decision": {in.Decision}, "csrf_proof": {in.CSRF},
		"csrf_id": {id}, "browser_csrf_proof": {proof},
	}
}

func decisionFormRequest(path, body string) *http.Request {
	r := httptest.NewRequest("POST", "https://studio.example.invalid"+path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:43210"
	r.Header.Set("Origin", "https://studio.example.invalid")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Sec-Fetch-Mode", "navigate")
	r.Header.Set("Sec-Fetch-Dest", "document")
	return r
}

func TestOAuthDecisionFormParseRejectsAmbiguousInputs(t *testing.T) {
	in := oauthBrowserInput{browserTestID(), browserTestID(), "allow", browserTestSecret()}
	v := decisionFormValues(in, browserTestID(), browserTestSecret())
	valid := v.Encode()
	got, id, proof, e := parseOAuthDecisionForm([]byte(valid))
	if e != nil || got != in || id != v.Get("csrf_id") || proof != v.Get("browser_csrf_proof") {
		t.Fatal("valid form rejected")
	}
	for name, raw := range map[string]string{
		"empty": "", "oversize": strings.Repeat("a", maxBody+1),
		"malformed_encoding": valid + "&%zz=x", "query_separator": valid + ";unknown=x",
		"unknown":   valid + "&redirect_uri=https%3A%2F%2Fevil.invalid",
		"duplicate": valid + "&decision=deny", "encoded_duplicate": valid + "&%64ecision=deny",
		"wrong_case": strings.Replace(valid, "decision=allow", "Decision=allow", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, _, e := parseOAuthDecisionForm([]byte(raw)); e == nil {
				t.Fatal("ambiguous input accepted")
			}
		})
	}
	for key := range v {
		for _, value := range []string{"", "null", "invalid", "\x00", "\xff"} {
			t.Run(key+"/invalid", func(t *testing.T) {
				changed, _ := url.ParseQuery(valid)
				changed.Set(key, value)
				if _, _, _, e := parseOAuthDecisionForm([]byte(changed.Encode())); e == nil {
					t.Fatal("invalid field accepted", key)
				}
			})
		}
		missing, _ := url.ParseQuery(valid)
		missing.Del(key)
		if _, _, _, e := parseOAuthDecisionForm([]byte(missing.Encode())); e == nil {
			t.Fatal("missing field accepted", key)
		}
	}
}

func TestOAuthDecisionFormHeadersRequireTopLevelSameOrigin(t *testing.T) {
	b, e := NewBrowserBoundary("https://studio.example.invalid")
	if e != nil {
		t.Fatal(e)
	}
	path := "/connections/" + browserTestID() + "/oauth/confirm"
	for _, content := range []string{"application/x-www-form-urlencoded", "application/x-www-form-urlencoded; charset=UTF-8"} {
		r := decisionFormRequest(path, "body")
		r.Header.Set("Content-Type", content)
		if e = b.decisionFormHeaders(r); e != nil {
			t.Fatal("native navigation rejected")
		}
		r.Header.Set("Sec-Fetch-User", "?1")
		if e = b.decisionFormHeaders(r); e != nil {
			t.Fatal("user navigation rejected")
		}
	}
	mutations := map[string]func(*http.Request){
		"wrong_path":             func(r *http.Request) { r.URL.Path = OAuthConfirmationPath },
		"query":                  func(r *http.Request) { r.URL.RawQuery = "decision=deny" },
		"empty_query":            func(r *http.Request) { r.URL.ForceQuery = true },
		"raw_path":               func(r *http.Request) { r.URL.RawPath = r.URL.Path },
		"get":                    func(r *http.Request) { r.Method = "GET" },
		"cross_origin":           func(r *http.Request) { r.Header.Set("Origin", "https://evil.invalid") },
		"duplicate_origin":       func(r *http.Request) { r.Header.Add("Origin", r.Header.Get("Origin")) },
		"missing_origin":         func(r *http.Request) { r.Header.Del("Origin") },
		"authorization":          func(r *http.Request) { r.Header.Set("Authorization", "") },
		"encoding":               func(r *http.Request) { r.Header.Set("Content-Encoding", "identity") },
		"csrf_id_header":         func(r *http.Request) { r.Header.Set("X-CSRF-ID", "") },
		"csrf_proof_header":      func(r *http.Request) { r.Header.Set("X-CSRF-Token", "") },
		"duplicate_content_type": func(r *http.Request) { r.Header.Add("Content-Type", r.Header.Get("Content-Type")) },
		"multipart":              func(r *http.Request) { r.Header.Set("Content-Type", "multipart/form-data; boundary=a") },
		"text":                   func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		"charset": func(r *http.Request) {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=latin1")
		},
		"duplicate_charset": func(r *http.Request) {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8; charset=utf-8")
		},
		"fetch":           func(r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "cors") },
		"iframe":          func(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "iframe") },
		"cross_site":      func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"missing_fetch":   func(r *http.Request) { r.Header.Del("Sec-Fetch-Site") },
		"duplicate_fetch": func(r *http.Request) { r.Header.Add("Sec-Fetch-Dest", "document") },
		"empty_user":      func(r *http.Request) { r.Header.Set("Sec-Fetch-User", "") },
		"wrong_user":      func(r *http.Request) { r.Header.Set("Sec-Fetch-User", "?0") },
		"duplicate_user":  func(r *http.Request) { r.Header["Sec-Fetch-User"] = []string{"?1", "?1"} },
		"large_body":      func(r *http.Request) { r.ContentLength = maxBody + 1 },
		"too_many_csrf_cookies": func(r *http.Request) {
			for i := 0; i < 5; i++ {
				r.AddCookie(&http.Cookie{Name: browserCSRFCookiePrefix + browserTestID(), Value: browserTestSecret()})
			}
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			r := decisionFormRequest(path, "body")
			mutate(r)
			if e := b.decisionFormHeaders(r); e == nil {
				t.Fatal("unsafe navigation accepted")
			}
		})
	}
}

func TestOAuthDecisionFormRejectsHeadersBeforeReadingBody(t *testing.T) {
	b, _ := NewBrowserBoundary("https://studio.example.invalid")
	h := &OAuthBrowserHTTPHandler{boundary: b}
	for _, operation := range []string{"decision", "confirmation"} {
		r := decisionFormRequest("/connections/"+browserTestID()+"/oauth/confirm", "unused")
		if operation == "decision" {
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		probe := &browserTrackingBody{}
		r.Body = probe
		if _, e := h.browserInput(t.Context(), r, operation); e == nil || probe.reads != 0 {
			t.Fatal("refused form consumed body")
		}
	}
}

func (f *oauthHTTPFixture) form(m OAuthConfirmation, decision string) *http.Request {
	in := oauthBrowserInput{f.ref.RequestID, m.RequestID, decision, m.CSRFProof}
	r := decisionFormRequest("/connections/"+f.protocol.ConnectionID+"/oauth/confirm", decisionFormValues(in, f.proof.ID, f.proof.Proof).Encode())
	for _, cookie := range f.cookies {
		r.AddCookie(cookie)
	}
	return r
}

func TestOAuthBrowserFormReturnsDerivedPathAndExactAllowDeny(t *testing.T) {
	for _, decision := range []string{"allow", "deny"} {
		t.Run(decision, func(t *testing.T) {
			f := newOAuthHTTPFixture(t)
			w := f.serve(f.request("POST", OAuthConfirmationPath, f.confirmationBody()))
			var model struct {
				OAuthConfirmation
				DecisionPath string `json:"decision_path"`
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &model) != nil || model.DecisionPath != "/connections/"+f.protocol.ConnectionID+"/oauth/confirm" {
				t.Fatal("missing server-derived path", w.Code)
			}
			for _, secret := range []string{f.protocol.State, f.protocol.RedirectURI, f.ref.Binding, f.business} {
				if strings.Contains(w.Body.String(), secret) {
					t.Fatal("confirmation exposed private protocol data")
				}
			}
			w = f.serve(f.form(model.OAuthConfirmation, decision))
			q := url.Values{"state": {f.protocol.State}}
			if decision == "allow" {
				q.Set("code", browserTestSecret())
			} else {
				q.Set("error", "access_denied")
			}
			if w.Code != 302 || w.Header().Get("Location") != f.protocol.RedirectURI+"?"+q.Encode() || w.Body.Len() != 0 || len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].MaxAge != -1 {
				t.Fatal("native redirect or cookie cleanup incorrect", w.Code)
			}
			w = f.serve(f.form(model.OAuthConfirmation, decision))
			if w.Code != 303 || w.Header().Get("Location") != oauthUnconfirmedLocation || f.core.calls["decision"] != 1 {
				t.Fatal("form replay reached Core")
			}
		})
	}
}

func TestOAuthBrowserFormRequiresBothCSRFAndOriginalIdentity(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	m := f.model(t)
	mutations := map[string]func(*http.Request){
		"missing_original": func(r *http.Request) {
			r.Header.Del("Cookie")
			r.AddCookie(f.cookies[0])
			r.AddCookie(f.cookies[2])
		},
		"missing_csrf_cookie": func(r *http.Request) {
			r.Header.Del("Cookie")
			r.AddCookie(f.cookies[1])
			r.AddCookie(f.cookies[2])
		},
		"shadow_original": func(r *http.Request) { r.AddCookie(f.cookies[1]) },
		"shadow_csrf":     func(r *http.Request) { r.AddCookie(f.cookies[0]) },
		"wrong_business": func(r *http.Request) {
			r.Header.Del("Cookie")
			r.AddCookie(f.cookies[0])
			r.AddCookie(f.cookies[1])
			r.AddCookie(&http.Cookie{Name: browserCookieName, Value: browserTestSecret()})
		},
		"wrong_page_proof": func(r *http.Request) {
			in := oauthBrowserInput{f.ref.RequestID, m.RequestID, "allow", m.CSRFProof}
			r.Body = io.NopCloser(strings.NewReader(decisionFormValues(in, f.proof.ID, browserTestSecret()).Encode()))
		},
		"wrong_connection": func(r *http.Request) { r.URL.Path = "/connections/" + browserTestID() + "/oauth/confirm" },
		"csrf_header_mix":  func(r *http.Request) { r.Header.Set("X-CSRF-Token", f.proof.Proof) },
		"unknown_length_oversize": func(r *http.Request) {
			r.ContentLength = -1
			r.Body = io.NopCloser(strings.NewReader(strings.Repeat("a", maxBody+1)))
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			r := f.form(m, "allow")
			mutate(r)
			w := f.serve(r)
			want, location := 303, oauthUnconfirmedLocation
			if name == "csrf_header_mix" {
				want, location = 403, ""
			}
			if w.Code != want || w.Header().Get("Location") != location || len(w.Result().Cookies()) != 0 || f.core.calls["decision"] != 0 {
				t.Fatal("unsafe form reached Core", w.Code)
			}
		})
	}
	r := f.form(m, "allow")
	r.Header.Del("Cookie")
	r.AddCookie(f.cookies[0])
	r.AddCookie(f.cookies[1])
	w := f.serve(r)
	if w.Code != 303 || w.Header().Get("Location") != oauthUnconfirmedLocation || w.Body.Len() != 0 {
		t.Fatal("anonymous form synthesized identity", w.Code)
	}
	// Core proof validation remains separate from browser CSRF validation.
	in := oauthBrowserInput{f.ref.RequestID, m.RequestID, "allow", f.proof.Proof}
	r = f.form(m, "allow")
	r.Body = io.NopCloser(strings.NewReader(decisionFormValues(in, f.proof.ID, f.proof.Proof).Encode()))
	w = f.serve(r)
	if w.Code != 303 || f.core.calls["decision"] != 1 || w.Header().Get("Location") != oauthUnconfirmedLocation {
		t.Fatal("Core CSRF was replaced by browser CSRF", w.Code)
	}
	if w = f.serve(f.form(m, "allow")); w.Code != 303 || w.Header().Get("Location") != oauthUnconfirmedLocation || f.core.calls["decision"] != 1 {
		t.Fatal("failed Core decision was replayed")
	}
}

func TestOAuthBrowserFormCompetesWithJSONForSingleDecision(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	m := f.model(t)
	requests := []*http.Request{f.form(m, "allow"), f.request("POST", "/connections/"+f.protocol.ConnectionID+"/oauth/confirm", f.decisionBody(m))}
	start := make(chan struct{})
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for _, r := range requests {
		wg.Add(1)
		go func(r *http.Request) {
			defer wg.Done()
			<-start
			w := f.serve(r)
			if w.Code == 303 && (w.Header().Get("Location") != oauthUnconfirmedLocation || w.Body.Len() != 0 || len(w.Result().Cookies()) != 0) {
				t.Error("losing navigation exposed data or changed cookies")
			}
			codes <- w.Code
		}(r)
	}
	close(start)
	wg.Wait()
	close(codes)
	seen := map[int]int{}
	for code := range codes {
		seen[code]++
	}
	if seen[302] != 1 || seen[403]+seen[303] != 1 || f.core.calls["decision"] != 1 {
		t.Fatal("multiple decisions or unexpected failure", seen)
	}
}

func TestOAuthBrowserFormRejectsSupersededExpiredModels(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	old := f.model(t)
	f.core.shortModel = true
	current := f.model(t)
	if _, e := f.service.confirmationDecisionPath(t.Context(), f.ref, old.RequestID); e == nil {
		t.Fatal("superseded model received an action")
	}
	if w := f.serve(f.form(old, "allow")); w.Code != 303 || w.Header().Get("Location") != oauthUnconfirmedLocation || f.core.calls["decision"] != 0 {
		t.Fatal("superseded form reached Core", w.Code)
	}
	if _, e := f.pool.Exec(t.Context(), `SELECT pg_sleep(0.85)`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.service.confirmationDecisionPath(t.Context(), f.ref, current.RequestID); e == nil {
		t.Fatal("expired model received an action")
	}
	if w := f.serve(f.form(current, "allow")); w.Code != 303 || w.Header().Get("Location") != oauthUnconfirmedLocation || f.core.calls["decision"] != 0 {
		t.Fatal("expired form reached Core", w.Code)
	}
}

func TestOAuthBrowserFormQuotaBeforeBodyAndUnknownDecisionNeverReplays(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	m := f.model(t)
	f.core.loseDecision = true
	w := f.serve(f.form(m, "allow"))
	if w.Code != 303 || w.Header().Get("Location") != oauthUnconfirmedLocation || w.Body.Len() != 0 || len(w.Result().Cookies()) != 0 {
		t.Fatal("unknown decision offered callback or retry", w.Code)
	}
	if w = f.serve(f.form(m, "allow")); w.Code != 303 || w.Header().Get("Location") != oauthUnconfirmedLocation || f.core.calls["decision"] != 1 {
		t.Fatal("lost decision replayed")
	}
	r := f.form(m, "allow")
	source, _ := f.h.sources.Key(r)
	if _, e := f.pool.Exec(t.Context(), `INSERT INTO studio.business_browser_rate_buckets(station_id,bucket_key,available,updated_at) VALUES($1,$2,0,clock_timestamp()) ON CONFLICT(station_id,bucket_key) DO UPDATE SET available=0,updated_at=clock_timestamp()`, f.service.station, "source:"+source); e != nil {
		t.Fatal(e)
	}
	probe := &browserTrackingBody{}
	r.Body = probe
	if w = f.serve(r); w.Code != 303 || w.Header().Get("Location") != oauthUnconfirmedLocation || probe.reads != 0 || f.core.calls["decision"] != 1 {
		t.Fatal("rate-limited navigation read body or reached Core", w.Code)
	}
}

func TestOAuthBrowserFormRealTLSNavigation(t *testing.T) {
	f := newOAuthHTTPFixture(t)
	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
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
	res := send(f.request("POST", OAuthConfirmationPath, f.confirmationBody()))
	var model OAuthConfirmation
	if e := json.NewDecoder(res.Body).Decode(&model); e != nil || res.StatusCode != 200 {
		t.Fatal("TLS model failed", res.StatusCode, e)
	}
	res.Body.Close()
	res = send(f.form(model, "allow"))
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	q := url.Values{"state": {f.protocol.State}, "code": {browserTestSecret()}}
	if res.StatusCode != 302 || res.Header.Get("Location") != f.protocol.RedirectURI+"?"+q.Encode() || len(body) != 0 || len(res.Cookies()) != 1 || res.Cookies()[0].MaxAge != -1 || f.core.calls["decision"] != 1 {
		t.Fatal("TLS top-level form failed", res.StatusCode)
	}
	res = send(f.form(model, "allow"))
	defer res.Body.Close()
	body, _ = io.ReadAll(res.Body)
	if res.StatusCode != 303 || res.Header.Get("Location") != oauthUnconfirmedLocation || len(body) != 0 || len(res.Cookies()) != 0 || f.core.calls["decision"] != 1 {
		t.Fatal("TLS replay did not return to fixed unconfirmed page", res.StatusCode)
	}
}
