package desktopoauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5/pgxpool"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

type nativeTargetFixture struct {
	f          *connectionHTTPFixture
	target     *OAuthBrowserTargets
	config     browserTargetConfig
	path       string
	ref        OAuthBrowserReference
	connection desktopconnection.Connection
	core       *publicHTTPCore
}

func (f *nativeTargetFixture) write(t *testing.T) {
	t.Helper()
	raw, err := json.Marshal(f.config)
	if err != nil || os.WriteFile(f.path, raw, 0600) != nil {
		t.Fatal("fixture config write")
	}
}
func newNativeTargetFixture(t *testing.T) *nativeTargetFixture {
	t.Helper()
	f := newConnectionHTTPFixture(t)
	c := f.makeConnection(t)
	core := &publicHTTPCore{flow: f.flowFixture.peer, oauth: f.core, station: f.store.StationID()}
	f.flowFixture.service.core.core = core
	f.oauthFixture.service.core.core = core
	q, _ := url.ParseQuery(f.query)
	q.Set("resource", f.store.PublicOrigin()+"/mcp/desktop/"+c.ConnectionID)
	binding, _, secretErr := NewBrowserFlowSecrets()
	if secretErr != nil {
		t.Fatal(secretErr)
	}
	request, err := f.oauthFixture.service.Save(t.Context(), q.Encode(), binding)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "controlled-targets.json")
	config := browserTargetConfig{nil, 1, c.StationID, f.store.PublicOrigin(), "dev", time.Now().UTC().Add(4 * time.Minute), []browserTargetRegistration{{c.OrganizationID, f.start.ProviderRef, "fixture-issuer", "fixture-recipient", "fixture-callback", "fixture-external-org"}}}
	n := &nativeTargetFixture{f: f, config: config, path: path, ref: OAuthBrowserReference{request.RequestID, binding}, connection: c, core: core}
	n.write(t)
	n.target, err = NewOAuthBrowserTargets(f.oauthFixture.service, f.store, f.flowFixture.service.core, path)
	if err != nil {
		t.Fatal(err)
	}
	core.calls = nil
	return n
}
func (f *nativeTargetFixture) resolve(t *testing.T) (BrowserTarget, error) {
	t.Helper()
	return f.target.ResolveBrowserTarget(t.Context(), BrowserTargetReference{oauthTargetPrefix + f.ref.RequestID, f.ref.Binding})
}
func TestOAuthBrowserTargetCurrentOriginalRequestAndFreshRegistration(t *testing.T) {
	f := newNativeTargetFixture(t)
	first, err := f.resolve(t)
	if err != nil || first.OrganizationID != f.connection.OrganizationID || first.ProviderRef != f.config.Registrations[0].ProviderRef || !validBrowserTarget(first) {
		t.Fatal("current target not resolved", err)
	}
	second, err := f.resolve(t)
	if err != nil || first != second || len(f.core.calls) != 0 {
		t.Fatal("unstable target or Core side effect")
	}
	f.config.Registrations[0].ExternalOrganizationRef = "fixture-new-external"
	f.write(t)
	changed, err := f.resolve(t)
	if err != nil || changed.ContextSHA256 == first.ContextSHA256 {
		t.Fatal("registration not read live")
	}
	if err = os.Remove(f.path); err != nil {
		t.Fatal(err)
	}
	if _, err = f.resolve(t); !errors.Is(err, ErrUnavailable) {
		t.Fatal("withdrawn registration reused", err)
	}
	if len(f.core.calls) != 0 {
		t.Fatal("target selection called Core")
	}
}
func TestOAuthBrowserTargetRejectsOriginalBrowserAndRuntimeSubstitution(t *testing.T) {
	f := newNativeTargetFixture(t)
	for _, ref := range []BrowserTargetReference{{f.ref.RequestID, f.ref.Binding}, {oauthTargetPrefix + browserTestID(), f.ref.Binding}, {oauthTargetPrefix + f.ref.RequestID, ""}, {oauthTargetPrefix + f.ref.RequestID, browserTestSecret()}} {
		// The fixture binding is independent from every generated wrong proof.
		if ref.BrowserBinding == f.ref.Binding && ref.Reference == oauthTargetPrefix+f.ref.RequestID {
			continue
		}
		if _, err := f.target.ResolveBrowserTarget(t.Context(), ref); !errors.Is(err, ErrBrowserDenied) {
			t.Fatal("unbound target accepted", err)
		}
	}
	other, _ := NewOAuthBrowserService(f.f.pool, f.f.oauthFixture.service.core)
	wrong, _ := desktopconnection.New(f.f.pool, f.connection.StationID, "https://other.example.invalid", "dev", f.f.flowFixture.service.core, f.f.intent)
	for _, args := range []struct {
		s *OAuthBrowserService
		c *desktopconnection.Store
		b *BrowserClient
		p string
	}{{nil, f.f.store, f.f.flowFixture.service.core, f.path}, {other, wrong, f.f.flowFixture.service.core, f.path}, {other, f.f.store, nil, f.path}, {other, f.f.store, f.f.flowFixture.service.core, "relative.json"}} {
		if _, err := NewOAuthBrowserTargets(args.s, args.c, args.b, args.p); err == nil {
			t.Fatal("runtime substitution accepted")
		}
	}
	if len(f.core.calls) != 0 {
		t.Fatal("rejected target called Core")
	}
}
func TestOAuthBrowserTargetRejectsMissingDeletedAndOtherEnvironmentConnection(t *testing.T) {
	for _, change := range []string{"missing", "deleted", "environment", "revision"} {
		t.Run(change, func(t *testing.T) {
			f := newNativeTargetFixture(t)
			first, err := f.resolve(t)
			if err != nil {
				t.Fatal(err)
			}
			var query string
			switch change {
			case "missing":
				q, _ := url.ParseQuery(f.f.query)
				q.Set("resource", f.f.store.PublicOrigin()+"/mcp/desktop/"+browserTestID())
				r, e := f.f.oauthFixture.service.Save(t.Context(), q.Encode(), f.ref.Binding)
				if e != nil {
					t.Fatal(e)
				}
				f.ref.RequestID = r.RequestID
			case "deleted":
				query = `UPDATE studio.desktop_connections SET deleted_at=clock_timestamp(),revision=revision+1,authorization_epoch=authorization_epoch+1 WHERE connection_id=$1`
			case "environment":
				other, e := desktopconnection.New(f.f.pool, f.connection.StationID, f.f.store.PublicOrigin(), "other", f.f.flowFixture.service.core, f.f.intent)
				if e != nil {
					t.Fatal(e)
				}
				f.target, e = NewOAuthBrowserTargets(f.f.oauthFixture.service, other, f.f.flowFixture.service.core, f.path)
				if e == nil {
					t.Fatal("wrong environment config accepted")
				}
				return
			case "revision":
				query = `UPDATE studio.desktop_connections SET revision=revision+1,authorization_epoch=authorization_epoch+1 WHERE connection_id=$1`
			}
			if query != "" {
				if _, e := f.f.pool.Exec(t.Context(), query, f.connection.ConnectionID); e != nil {
					t.Fatal(e)
				}
			}
			next, e := f.resolve(t)
			if change == "revision" {
				if e != nil || next.ContextSHA256 == first.ContextSHA256 {
					t.Fatal("connection epoch omitted", e)
				}
			} else if !errors.Is(e, ErrBrowserDenied) {
				t.Fatal("invalid connection accepted", e)
			}
			if len(f.core.calls) != 0 {
				t.Fatal("invalid context called Core")
			}
		})
	}
}
func TestOAuthBrowserTargetCannotRestartIdentityOrExpiredRequest(t *testing.T) {
	f := newNativeTargetFixture(t)
	if _, err := f.f.oauthFixture.service.Confirmation(t.Context(), f.ref, f.f.business, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	f.core.calls = nil
	if _, err := f.resolve(t); !errors.Is(err, ErrBrowserDenied) {
		t.Fatal("fixed identity restarted", err)
	}
	// A legal short-lived fixture expires naturally; production DB guards stay enabled.
	q, _ := url.ParseQuery(f.f.query)
	q.Set("resource", f.f.store.PublicOrigin()+"/mcp/desktop/"+f.connection.ConnectionID)
	id := browserTestID()
	hash := sha256.Sum256([]byte(f.ref.Binding))
	_, err := f.f.pool.Exec(t.Context(), `INSERT INTO studio.oauth_browser_requests(request_id,station_id,connection_id,original_query,redirect_uri,original_state,browser_hash,created_at,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,clock_timestamp()-interval '4 minutes',clock_timestamp()+interval '300 milliseconds')`, id, f.connection.StationID, f.connection.ConnectionID, q.Encode(), q.Get("redirect_uri"), q.Get("state"), hash[:])
	if err != nil {
		t.Fatal(err)
	}
	f.ref.RequestID = id
	if _, err = f.f.pool.Exec(t.Context(), `SELECT pg_sleep(0.4)`); err != nil {
		t.Fatal(err)
	}
	if _, err = f.resolve(t); !errors.Is(err, ErrBrowserDenied) {
		t.Fatal("expired request accepted", err)
	}
	if len(f.core.calls) != 0 {
		t.Fatal("expired target called Core")
	}
}
func TestOAuthBrowserTargetConfigClosedBoundary(t *testing.T) {
	// No listener, database or Core call. Controlled file is re-read each time.
	station, org := browserTestID(), browserTestID()
	store, _ := desktopconnection.New(&pgxpool.Pool{}, station, "https://studio.example.invalid", "dev", nil, nil)
	service := &OAuthBrowserService{station: station, core: &OAuthBrowserClient{station: station, origin: store.PublicOrigin()}}
	path := filepath.Join(t.TempDir(), "controlled.json")
	target := &OAuthBrowserTargets{service: service, connections: store, configPath: path}
	valid := browserTargetConfig{nil, 1, station, store.PublicOrigin(), "dev", time.Now().Add(time.Minute), []browserTargetRegistration{{org, "provider", "issuer", "recipient", "callback", "external"}}}
	raw, _ := json.Marshal(valid)
	for _, payload := range [][]byte{nil, []byte(`{}`), []byte(`null`), append(raw, []byte(` {}`)...), bytes.Replace(raw, []byte(`"schema_version":1`), []byte(`"schema_version":1,"schema_version":1`), 1), bytes.Replace(raw, []byte(`"provider_ref"`), []byte(`"Provider_ref"`), 1), append([]byte(strings.Repeat(" ", maxBrowserTargetConfig)), raw...)} {
		if e := os.WriteFile(path, payload, 0600); e != nil {
			t.Fatal(e)
		}
		if _, _, e := target.readConfig(t.Context()); !errors.Is(e, ErrUnavailable) {
			t.Fatal("malformed registration accepted", e)
		}
	}
	for _, mutate := range []func(*browserTargetConfig){func(c *browserTargetConfig) { c.SchemaVersion = 2 }, func(c *browserTargetConfig) { c.StationID = browserTestID() }, func(c *browserTargetConfig) { c.EnvironmentRef = "other" }, func(c *browserTargetConfig) { c.PublicOrigin = "https://other.example.invalid" }, func(c *browserTargetConfig) { c.ExpiresAt = time.Now().Add(-time.Second) }, func(c *browserTargetConfig) { c.Registrations = append(c.Registrations, c.Registrations[0]) }, func(c *browserTargetConfig) { c.Registrations[0].Issuer = "bad issuer" }} {
		c := valid
		c.Registrations = append([]browserTargetRegistration(nil), valid.Registrations...)
		mutate(&c)
		b, _ := json.Marshal(c)
		if os.WriteFile(path, b, 0600) != nil {
			t.Fatal("write")
		}
		if _, _, e := target.readConfig(t.Context()); !errors.Is(e, ErrUnavailable) {
			t.Fatal("invalid registration accepted", e)
		}
	}
	if os.WriteFile(path, raw, 0600) != nil {
		t.Fatal("write")
	}
	if _, _, e := target.readConfig(t.Context()); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, e := target.readConfig(ctx); !errors.Is(e, ErrUnavailable) {
		t.Fatal("cancellation ignored")
	}
}
func TestOAuthBrowserTargetHTTPPreparationRequiresOriginalCookie(t *testing.T) {
	f := newNativeTargetFixture(t)
	h, err := NewBrowserHTTPHandler(f.f.store.PublicOrigin(), f.f.flowFixture.service, f.f.h.sources, f.target, []BrowserNavigation{{f.f.start.ProviderRef, "https://provider.example.invalid", "/fixture-login", "fixture_request", "fixture_state", BrowserNavigationQuery}}, f.f.h.logger)
	if err != nil {
		t.Fatal(err)
	}
	request := func(binding string, duplicate bool) *http.Request {
		r := f.f.oauthHTTPFixture.request("POST", BrowserHTTPRoot+"prepare", `{"target_ref":"`+oauthTargetPrefix+f.ref.RequestID+`"}`)
		r.Header.Del("Cookie")
		for _, c := range f.f.cookies {
			if strings.HasPrefix(c.Name, browserCSRFCookiePrefix) {
				r.AddCookie(c)
			}
		}
		if binding != "" {
			r.AddCookie(&http.Cookie{Name: oauthRequestCookiePrefix + f.ref.RequestID, Value: binding})
		}
		if duplicate {
			r.AddCookie(&http.Cookie{Name: oauthRequestCookiePrefix + f.ref.RequestID, Value: binding})
		}
		return r
	}
	for _, r := range []*http.Request{request("", false), request(browserTestSecret(), false), request(f.ref.Binding, true)} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("unbound HTTP prepare", w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request(f.ref.Binding, false))
	if w.Code != 201 || len(w.Result().Cookies()) != 1 || len(f.core.calls) != 0 {
		t.Fatal("bound HTTP prepare failed", w.Code)
	}
	for _, s := range []string{f.ref.Binding, f.f.business, "fixture-external-org"} {
		if strings.Contains(w.Body.String(), s) || strings.Contains(f.f.logs.String(), s) {
			t.Fatal("target material leaked")
		}
	}
}

func TestOAuthBrowserTargetTLSFlowRechecksOriginalCookieAndLiveContext(t *testing.T) {
	for _, mode := range []string{"valid", "connection-change", "registration-change"} {
		t.Run(mode, func(t *testing.T) {
			f := newNativeTargetFixture(t)
			h, err := NewBrowserHTTPHandler(f.f.store.PublicOrigin(), f.f.flowFixture.service, f.f.h.sources, f.target, []BrowserNavigation{{f.f.start.ProviderRef, "https://provider.example.invalid", "/fixture-login", "fixture_request", "fixture_state", BrowserNavigationQuery}}, f.f.h.logger)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewTLSServer(h)
			defer server.Close()
			client := server.Client()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			cookies := []*http.Cookie{{Name: oauthRequestCookiePrefix + f.ref.RequestID, Value: f.ref.Binding}}
			for _, c := range f.f.cookies {
				if strings.HasPrefix(c.Name, browserCSRFCookiePrefix) {
					cookies = append(cookies, c)
				}
			}
			lastLocation := ""
			send := func(method, path, body string, original bool) (int, []byte, []*http.Cookie) {
				t.Helper()
				req, e := http.NewRequest(method, server.URL+BrowserHTTPRoot+path, strings.NewReader(body))
				if e != nil {
					t.Fatal(e)
				}
				req.Host = "studio.example.invalid"
				if method == "POST" {
					req.Header.Set("Origin", f.f.store.PublicOrigin())
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("X-CSRF-ID", f.f.proof.ID)
					req.Header.Set("X-CSRF-Token", f.f.proof.Proof)
				}
				for _, c := range cookies {
					if original || !strings.HasPrefix(c.Name, oauthRequestCookiePrefix) {
						req.AddCookie(c)
					}
				}
				response, e := client.Do(req)
				if e != nil {
					t.Fatal("fixture TLS transport failed")
				}
				defer response.Body.Close()
				raw, e := io.ReadAll(response.Body)
				if e != nil {
					t.Fatal(e)
				}
				lastLocation = response.Header.Get("Location")
				return response.StatusCode, raw, response.Cookies()
			}
			status, raw, set := send("POST", "prepare", `{"target_ref":"`+oauthTargetPrefix+f.ref.RequestID+`"}`, true)
			var prep struct {
				Intent string `json:"intent_id"`
				State  string `json:"state"`
			}
			if status != 201 || json.Unmarshal(raw, &prep) != nil || !browserID(prep.Intent) {
				t.Fatal("TLS prepare failed", status)
			}
			cookies = append(cookies, set...)
			start := `{"intent_id":"` + prep.Intent + `","state":"` + prep.State + `"}`
			if status, _, _ = send("POST", "start", start, false); status != 403 {
				t.Fatal("start accepted missing original cookie", status)
			}
			if len(f.core.calls) != 0 {
				t.Fatal("rejected start called Core")
			}
			if mode == "connection-change" {
				_, e := f.f.pool.Exec(t.Context(), `UPDATE studio.desktop_connections SET revision=revision+1,authorization_epoch=authorization_epoch+1 WHERE connection_id=$1`, f.connection.ConnectionID)
				if e != nil {
					t.Fatal(e)
				}
			} else if mode == "registration-change" {
				f.config.Registrations[0].RecipientClientRef = "changed-recipient"
				f.write(t)
			}
			status, _, _ = send("POST", "start", start, true)
			if mode != "valid" {
				if status != 403 || len(f.core.calls) != 0 {
					t.Fatal("changed context reused", status)
				}
				return
			}
			if status != 200 {
				t.Fatal("TLS start failed", status)
			}
			callback := "callback?" + url.Values{"intent_id": {prep.Intent}, "state": {prep.State}, "handoff_ref": {"fixture-handoff"}}.Encode()
			prior := len(f.core.calls)
			if status, _, _ = send("GET", callback, "", false); status != 403 || len(f.core.calls) != prior {
				t.Fatal("callback accepted missing original cookie", status)
			}
			status, _, set = send("GET", callback, "", true)
			if status != 303 || len(set) != 1 || set[0].Name != browserCookieName || lastLocation != "/#/settings?browser_intent="+prep.Intent+"&oauth_request="+f.ref.RequestID {
				t.Fatal("TLS callback failed", status)
			}
			cookies = append(cookies, set...)
			confirm := `{"intent_id":"` + prep.Intent + `"}`
			prior = len(f.core.calls)
			if status, _, _ = send("POST", "confirm-delivery", confirm, false); status != 403 || len(f.core.calls) != prior {
				t.Fatal("delivery accepted missing original cookie", status)
			}
			if status, _, _ = send("POST", "confirm-delivery", confirm, true); status != 200 {
				t.Fatal("TLS delivery failed", status)
			}
			for _, secret := range []string{f.ref.Binding, prep.State, "fixture-handoff"} {
				if strings.Contains(f.f.logs.String(), secret) {
					t.Fatal("private target material logged")
				}
			}
		})
	}
}

func TestOAuthBrowserTargetRejectsFetchingAndDecidingRequests(t *testing.T) {
	for _, state := range []string{"fetching", "deciding", "decided"} {
		t.Run(state, func(t *testing.T) {
			f := newNativeTargetFixture(t)
			service := f.f.oauthFixture.service
			if state == "fetching" {
				if _, _, err := service.claimModel(t.Context(), f.ref, f.f.business); err != nil {
					t.Fatal(err)
				}
			} else {
				model, err := service.Confirmation(t.Context(), f.ref, f.f.business, strings.Repeat("a", 64))
				if err != nil {
					t.Fatal(err)
				}
				if state == "deciding" {
					if _, err = service.claimDecision(t.Context(), f.ref, f.connection.ConnectionID, model.RequestID, f.f.business, "allow"); err != nil {
						t.Fatal(err)
					}
				} else if _, err = service.Decide(t.Context(), f.ref, f.connection.ConnectionID, model.RequestID, f.f.business, "allow", model.CSRFProof, strings.Repeat("a", 64)); err != nil {
					t.Fatal(err)
				}
			}
			f.core.calls = nil
			if _, err := f.resolve(t); !errors.Is(err, ErrBrowserDenied) {
				t.Fatal("identity-bound request used to login", err)
			}
			if len(f.core.calls) != 0 {
				t.Fatal("identity-bound target called Core")
			}
		})
	}
}
