package desktopoauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

// One explicit Core protocol peer multiplexes the existing peers. Persistence,
// public adapters, browser/credential consumers and upload registry are real;
// provider, release intent, evidence and tool execution are NOT real services.
type publicHTTPCore struct {
	flow       *flowCoreFixture
	oauth      *oauthCoreFixture
	credential *desktopMCPCore
	station    string
	calls      []string
	err        error
}

func (*publicHTTPCore) Receiver() string { return "core" }
func (c *publicHTTPCore) Call(ctx context.Context, path string, input any) ([]byte, error) {
	c.calls = append(c.calls, path)
	if c.err != nil {
		return nil, c.err
	}
	switch {
	case strings.HasPrefix(path, browserServicePrefix):
		return c.flow.Call(ctx, path, input)
	case path == internalRegistrationPath:
		return success(), nil
	case path == "/internal/identity/desktop-oauth/v1/token":
		return tokenEnvelopeFixture(), nil
	case path == "/internal/identity/desktop-oauth/v1/revoke":
		return envelope(200, struct{}{}, nil), nil
	case strings.HasPrefix(path, "/internal/identity/desktop-oauth/v1/"):
		return c.oauth.Call(ctx, path, input)
	case path == "/internal/identity/content-credentials/resolve/v1":
		return json.Marshal(map[string]string{"station_id": c.station, "kind": "business_mcp"})
	default:
		return c.credential.Call(ctx, path, input)
	}
}

type publicHTTPFixture struct {
	http.Handler
	handlers    PublicHandlers
	core        *publicHTTPCore
	f           *connectionHTTPFixture
	legacyCalls *int
}

func newPublicHTTPFixture(t *testing.T) publicHTTPFixture {
	t.Helper()
	desktop, peer, f := newDesktopMCPFixture(t)
	enableVerificationFixture(t, f)
	core := &publicHTTPCore{flow: f.flowFixture.peer, oauth: f.core, credential: peer.core, station: f.store.StationID()}
	f.flowFixture.service.core.core = core
	f.oauthHTTPFixture.h.service.core.core = core
	consumer, err := desktopconnection.NewCredentialConsumer(f.store, core)
	if err != nil {
		t.Fatal(err)
	}
	peer.consumer = consumer
	gateway := mcp.NewGatewayWithClient(nil)
	registry, err := desktopconnection.NewUploadRegistry(consumer, gateway)
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := mcp.NewDesktopArtifact(gateway, registry, browserTestID())
	if err != nil {
		t.Fatal(err)
	}
	legacyCalls := new(int)
	legacy := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { *legacyCalls++; w.WriteHeader(418) })
	content, err := NewDesktopContentHandler(f.store.PublicOrigin(), f.flowFixture.service, f.h.sources, consumer, artifact, legacy)
	if err != nil {
		t.Fatal(err)
	}
	target := &browserTargetFixture{station: core.station, ref: "fixture-original-ref", fact: BrowserTarget{f.start.OrganizationID, f.start.ProviderRef, f.start.ContextSHA256, time.Now().Add(time.Minute)}}
	browser, err := NewBrowserHTTPHandler(f.store.PublicOrigin(), f.flowFixture.service, f.h.sources, target, []BrowserNavigation{{f.start.ProviderRef, "https://provider.example.invalid", "/fixture-login", "fixture_request", "fixture_state", BrowserNavigationQuery}}, f.h.logger)
	if err != nil {
		t.Fatal(err)
	}
	registration, err := NewRegistrationHandler(core.station, core, f.h.sources)
	if err != nil {
		t.Fatal(err)
	}
	forms, err := NewFormHandler(core.station, f.store.PublicOrigin(), core, f.h.sources)
	if err != nil {
		t.Fatal(err)
	}
	h := PublicHandlers{browser, f.oauthHTTPFixture.h, registration, forms, f.h, desktop, content}
	public, err := NewPublicHTTPHandler(h)
	if err != nil {
		t.Fatal(err)
	}
	return publicHTTPFixture{public, h, core, f, legacyCalls}
}

func TestPublicHTTPBoundaryAndNilConstruction(t *testing.T) {
	if _, err := NewPublicHTTPHandler(PublicHandlers{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	core := &publicHTTPCore{}
	if !sameCoreCaller(core, core) || sameCoreCaller(core, &publicHTTPCore{}) || sameCoreCaller(core, (*publicHTTPCore)(nil)) || sameCoreCaller(coreFixture{}, coreFixture{}) {
		t.Fatal("Core instance boundary")
	}
	for _, path := range []string{RegistrationPath, BrowserHTTPRoot + "csrf", ConnectionHTTPRoot, "/connections/invalid/oauth/confirm", "/mcp", "/internal/identity", DesktopAuthorizationMetadataPath} {
		if !reservedPublicHTTPPath(path) {
			t.Fatal("unreserved", path)
		}
	}
	for _, path := range []string{"/", "/connections", "/connections/anything", "/connections/anything/other", "/identity/desktop/oauth-other"} {
		if reservedPublicHTTPPath(path) {
			t.Fatal("legacy path taken", path)
		}
	}
}

func TestPublicHTTPRejectsMixedRuntimeConstruction(t *testing.T) {
	f := newPublicHTTPFixture(t)
	for _, mutate := range []func(*PublicHandlers){
		func(h *PublicHandlers) { h.Browser = nil },
		func(h *PublicHandlers) { c := *h.Connections; c.verifications = nil; h.Connections = &c },
		func(h *PublicHandlers) { c := *h.Forms; c.core = &publicHTTPCore{}; h.Forms = &c },
		func(h *PublicHandlers) { c := *h.Registration; c.core = &publicHTTPCore{}; h.Registration = &c },
		func(h *PublicHandlers) { c := *h.Forms; c.origin = "https://other.invalid"; h.Forms = &c },
		func(h *PublicHandlers) { c := *h.Forms; c.station = browserTestID(); h.Forms = &c },
		func(h *PublicHandlers) { c := *h.Content; s := *c.sources; c.sources = &s; h.Content = &c },
		func(h *PublicHandlers) { c := *h.MCP; s := *c.flows; c.flows = &s; h.MCP = &c },
		func(h *PublicHandlers) { c := *h.OAuth; s := *c.service; s.pool = nil; c.service = &s; h.OAuth = &c },
		func(h *PublicHandlers) {
			c := *h.OAuth
			s := *c.service
			core := *s.core
			core.core = &publicHTTPCore{}
			s.core = &core
			c.service = &s
			h.OAuth = &c
		},
		func(h *PublicHandlers) {
			c := *h.Connections
			s, err := desktopconnection.New(f.f.pool, f.f.store.StationID(), f.f.store.PublicOrigin(), "dev", f.f.flowFixture.service.core, f.f.intent)
			if err != nil {
				t.Fatal(err)
			}
			c.store = s
			h.Connections = &c
		},
		func(h *PublicHandlers) {
			c := *h.Connections
			s, err := desktopconnection.New(f.f.pool, f.f.store.StationID(), f.f.store.PublicOrigin(), "dev", nil, f.f.intent)
			if err != nil {
				t.Fatal(err)
			}
			c.store = s
			h.Connections = &c
		},
	} {
		h := f.handlers
		mutate(&h)
		if _, err := NewPublicHTTPHandler(h); !errors.Is(err, ErrInvalid) {
			t.Fatal("mixed runtime composed", err)
		}
	}
}

func TestPublicHTTPUnknownAliasesAndHostNeverReadOrFallback(t *testing.T) {
	f := newPublicHTTPFixture(t)
	for _, path := range []string{"/identity/business-browser", BrowserHTTPRoot + "unknown", "/identity/desktop/oauth", TokenPath + "/unknown", RegistrationPath + "/", "/studio/desktop-connections/v2", ConnectionHTTPRoot + "/unknown", "/connections/invalid/oauth/confirm", "/connections/" + browserTestID() + "/oauth/unknown", "/internal/identity/anything", "//identity/desktop/oauth/token", "/else/../identity/business-browser/csrf", "/studio//desktop-connections/v1", "/connections//oauth/confirm"} {
		body := &browserHTTPTrackedBody{Reader: strings.NewReader("untouched")}
		r := desktopMCPRequest(path, "")
		r.Body = body
		w := publicContentServe(f, r)
		if w.Code < 400 || body.reads != 0 || *f.legacyCalls != 0 || len(f.core.calls) != 0 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("reserved route escaped", path, w.Code, body.reads)
		}
	}
	for _, mutate := range []func(*http.Request){func(r *http.Request) { r.Host = "other.invalid" }, func(r *http.Request) { r.URL.RawPath = r.URL.Path }, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") }, func(r *http.Request) {
		r.Header.Add("Origin", "https://studio.example.invalid")
		r.Header.Add("Origin", "https://studio.example.invalid")
	}} {
		r := desktopMCPRequest(RegistrationPath, "")
		body := &browserHTTPTrackedBody{Reader: strings.NewReader(metadata)}
		r.Body = body
		mutate(r)
		if w := publicContentServe(f, r); w.Code != 400 || body.reads != 0 || len(f.core.calls) != 0 || *f.legacyCalls != 0 {
			t.Fatal("outer boundary read or called Core", w.Code)
		}
	}
	for _, path := range []string{"/", "/mcp", "/connections/" + browserTestID(), "/identity/legacy"} {
		if w := publicContentServe(f, desktopMCPRequest(path, "")); w.Code != 418 {
			t.Fatal("legacy route missing", path, w.Code)
		}
	}
	if *f.legacyCalls != 4 {
		t.Fatal("legacy count")
	}
}

func TestPublicHTTPAnonymousProtocolAndBrowserCSRF(t *testing.T) {
	f := newPublicHTTPFixture(t)
	r := request(metadata)
	r.Host = "studio.example.invalid"
	if w := publicContentServe(f, r); w.Code != 201 || len(f.core.calls) != 1 {
		t.Fatal("anonymous registration", w.Code)
	}
	r = formRequestFixture(TokenPath, nativeFormFixture().Encode())
	r.Host = "studio.example.invalid"
	if w := publicContentServe(f, r); w.Code != 200 || !strings.Contains(w.Body.String(), "access_token") {
		t.Fatal("anonymous token", w.Code)
	}
	r = formRequestFixture(RevokePath, url.Values{"client_id": {"fixture"}, "token": {"fixture"}}.Encode())
	r.Host = "studio.example.invalid"
	if w := publicContentServe(f, r); w.Code != 200 {
		t.Fatal("anonymous revoke", w.Code)
	}
	r = httptest.NewRequest("GET", "https://studio.example.invalid"+BrowserHTTPRoot+"csrf", nil)
	r.RemoteAddr = "192.0.2.9:1234"
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Sec-Fetch-Dest", "empty")
	r.Header.Set("Sec-Fetch-Mode", "same-origin")
	r.Header.Set("X-VF-Browser-Request", "csrf")
	w := publicContentServe(f, r)
	var proof BrowserCSRFIssue
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &proof) != nil || !browserSecret(proof.Proof) || len(w.Result().Cookies()) != 1 || len(f.core.calls) != 3 || *f.legacyCalls != 0 {
		t.Fatal("browser CSRF missing", w.Code)
	}
}

func TestPublicHTTPOAuthDecisionAndConnectionsVerification(t *testing.T) {
	f := newPublicHTTPFixture(t)
	w := publicContentServe(f, f.f.oauthHTTPFixture.request("POST", OAuthConfirmationPath, f.f.confirmationBody()))
	var m OAuthConfirmation
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &m) != nil {
		t.Fatal("confirmation", w.Code)
	}
	path := "/connections/" + f.f.protocol.ConnectionID + "/oauth/confirm"
	w = publicContentServe(f, f.f.oauthHTTPFixture.request("POST", path, f.f.decisionBody(m)))
	if w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), f.f.protocol.RedirectURI+"?") {
		t.Fatal("decision", w.Code)
	}
	w = publicContentServe(f, f.f.oauthHTTPFixture.request("POST", path, f.f.decisionBody(m)))
	if w.Code != 403 || f.f.core.calls["decision"] != 1 {
		t.Fatal("decision replay", w.Code)
	}
	w = publicContentServe(f, f.f.req("GET", ConnectionHTTPRoot, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "connection_id") {
		t.Fatal("connection list", w.Code)
	}
	// Create a different real connection through the public route.
	input := f.f.create
	input.DeviceID = "public-composition-device"
	w = publicContentServe(f, f.f.req("POST", ConnectionHTTPRoot, input))
	var c desktopconnection.Connection
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &c) != nil {
		t.Fatal("connection create", w.Code)
	}
	r := f.f.req("POST", ConnectionHTTPRoot+"/"+c.ConnectionID+"/verifications", map[string]string{"config_sha256": strings.Repeat("c", 64)})
	r.Header.Set("If-Match", `"1"`)
	w = publicContentServe(f, r)
	var v desktopconnection.Verification
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Status != "pending" {
		t.Fatal("verification start", w.Code)
	}
	evidence := desktopconnection.ObservationRequest{ObservationID: browserTestID(), Kind: "connected", EvidenceRef: desktopconnection.EvidenceRef{StoreID: browserTestID(), ArtifactID: browserTestID(), VersionID: browserTestID()}, EvidenceSHA256: strings.Repeat("d", 64)}
	r = f.f.req("POST", ConnectionHTTPRoot+"/"+c.ConnectionID+"/verifications/"+v.VerificationID+"/observations", evidence)
	r.Header.Del("Idempotency-Key")
	w = publicContentServe(f, r)
	if w.Code != 202 || !strings.Contains(w.Body.String(), "local_reported") || strings.Contains(w.Body.String(), "host_verified") {
		t.Fatal("local evidence promoted", w.Code)
	}
	r = f.f.req("PATCH", ConnectionHTTPRoot+"/"+c.ConnectionID, map[string]string{"label": "Public connection renamed"})
	r.Header.Set("If-Match", `"1"`)
	w = publicContentServe(f, r)
	if w.Code != 200 || w.Header().Get("ETag") != `"2"` {
		t.Fatal("public conditional update", w.Code)
	}
	r = f.f.req("DELETE", ConnectionHTTPRoot+"/"+c.ConnectionID, struct{}{})
	r.Header.Set("If-Match", `"2"`)
	w = publicContentServe(f, r)
	if w.Code != 202 {
		t.Fatal("public delete/outbox", w.Code)
	}
	if *f.legacyCalls != 0 {
		t.Fatal("authorization fell back")
	}
}

func TestPublicHTTPSharedQuotaBeforeCoreAndBody(t *testing.T) {
	f := newPublicHTTPFixture(t)
	r := f.f.oauthHTTPFixture.request("GET", OAuthAuthorizePath+"?"+f.f.query, "")
	if w := publicContentServe(f, r); w.Code != 303 {
		t.Fatal(w.Code)
	}
	if _, err := f.f.pool.Exec(t.Context(), `UPDATE studio.business_browser_rate_buckets SET available=0,updated_at=clock_timestamp()`); err != nil {
		t.Fatal(err)
	}
	f.core.calls = nil
	for _, r := range []*http.Request{
		contentRequest("/v2/artifacts/uploads/" + browserTestID() + "/content"),
		f.f.req("GET", ConnectionHTTPRoot, nil),
		f.f.oauthHTTPFixture.request("POST", OAuthConfirmationPath, f.f.confirmationBody()),
	} {
		body := &browserHTTPTrackedBody{Reader: strings.NewReader("untouched")}
		r.Body = body
		w := publicContentServe(f, r)
		if w.Code != 429 || body.reads != 0 || len(f.core.calls) != 0 || *f.legacyCalls != 0 {
			t.Fatal("cross-handler quota bypass", r.URL.Path, w.Code, body.reads)
		}
	}
}

func TestPublicHTTPBusinessMCPAndPersistentUploadDenial(t *testing.T) {
	f := newPublicHTTPFixture(t)
	peer := f.handlers.MCP.desktop.(*desktopMCPPeer)
	path := DesktopMCPRoot + peer.connection.ConnectionID
	w := publicContentServe(f, desktopMCPRequest(path, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "2025-06-18") {
		t.Fatal("full public initialize", w.Code)
	}
	w = publicContentServe(f, desktopMCPRequest(path, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "project.list") {
		t.Fatal("full public tools", w.Code)
	}
	uploadPath := "/v2/artifacts/uploads/" + browserTestID() + "/content"
	body := &browserHTTPTrackedBody{Reader: strings.NewReader("unregistered upload")}
	r := contentRequest(uploadPath)
	r.Body = body
	w = publicContentServe(f, r)
	if w.Code != 404 || body.reads != 0 {
		t.Fatal("unknown persistent upload read", w.Code, body.reads)
	}
	// Fresh Core denial rejects both protocols without legacy authentication.
	f.core.err = serviceidentity.ErrDenied
	w = publicContentServe(f, desktopMCPRequest(path, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`))
	if w.Code != 401 {
		t.Fatal("fresh denial ignored", w.Code)
	}
	body = &browserHTTPTrackedBody{Reader: strings.NewReader("unregistered upload")}
	r = contentRequest(uploadPath)
	r.Body = body
	w = publicContentServe(f, r)
	if w.Code != 401 || body.reads != 0 || *f.legacyCalls != 0 {
		t.Fatal("content denial read or fell back", w.Code)
	}
}

func TestPublicHTTPPreservesStreamingWriterAndAbort(t *testing.T) {
	f := newPublicHTTPFixture(t)
	w := &desktopMCPWriter{ResponseRecorder: httptest.NewRecorder()}
	called := false
	f.handlers.Content.business = http.HandlerFunc(func(got http.ResponseWriter, _ *http.Request) {
		called = true
		if got != w {
			t.Fatal("public composition wrapped streaming writer")
		}
		got.WriteHeader(200)
		_, _ = got.Write([]byte("partial"))
		panic(http.ErrAbortHandler)
	})
	func() {
		defer func() {
			if recover() != http.ErrAbortHandler {
				t.Fatal("stream abort swallowed")
			}
		}()
		f.ServeHTTP(w, contentRequest("/v2/artifacts/uploads/"+browserTestID()+"/content"))
	}()
	if !called || *f.legacyCalls != 0 || w.Body.String() != "partial" {
		t.Fatal("stream replayed or replaced")
	}
}

func TestPublicHTTPTLSMetadataAndAnonymousAuthorization(t *testing.T) {
	f := newPublicHTTPFixture(t)
	server := httptest.NewTLSServer(f)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, tc := range []struct {
		path   string
		status int
	}{
		{DesktopAuthorizationMetadataPath, 200},
		{OAuthAuthorizePath + "?" + f.f.query, 303},
		{RegistrationPath + "/unknown", 404},
		{"/internal/identity/business-browser/v1/resolve", 404},
	} {
		r, err := http.NewRequest("GET", server.URL+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Host = "studio.example.invalid"
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status || response.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("HTTPS routing", tc.path, response.StatusCode)
		}
	}
	if *f.legacyCalls != 0 || len(f.core.calls) != 0 {
		t.Fatal("anonymous routes called identity or legacy")
	}
}
