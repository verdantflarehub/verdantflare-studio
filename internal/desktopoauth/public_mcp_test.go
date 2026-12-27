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

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

func contentRequest(path string) *http.Request {
	r := httptest.NewRequest("PUT", "https://studio.example.invalid"+path, strings.NewReader("untouched upload"))
	r.RemoteAddr = "192.0.2.9:1234"
	r.Header.Set("Authorization", "Bearer opaque-fixture")
	r.Header.Set("Content-Type", "application/octet-stream")
	return r
}

type browserHTTPTrackedBody struct {
	Reader *strings.Reader
	reads  int
}

func (b *browserHTTPTrackedBody) Read(p []byte) (int, error) { b.reads++; return b.Reader.Read(p) }
func (*browserHTTPTrackedBody) Close() error                 { return nil }

func TestPublicContentBoundary(t *testing.T) {
	path := "/v2/artifacts/uploads/" + browserTestID() + "/content"
	if !desktopContentBoundary("https://studio.example.invalid", contentRequest(path)) {
		t.Fatal("valid content boundary")
	}
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("X-World-Draft-Id", browserTestID()) },
		func(r *http.Request) { r.Header.Set("X-Project-Id", "") },
		func(r *http.Request) { r.Host = "other.invalid" }, func(r *http.Request) { r.URL.RawPath = r.URL.Path },
		func(r *http.Request) { r.URL.ForceQuery = true }, func(r *http.Request) { r.URL.RawQuery = "project_id=" + browserTestID() },
		func(r *http.Request) { r.URL.Path = "/v2/artifacts/uploads/../content" }, func(r *http.Request) { r.Method = "POST" },
		func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") }, func(r *http.Request) { r.Header.Set("Cookie", "admin=fixture") },
		func(r *http.Request) { r.Header.Set("Range", "") }, func(r *http.Request) { r.Header.Set("Content-Encoding", "identity") },
		func(r *http.Request) { r.Header.Set("X-User-Id", browserTestID()) }, func(r *http.Request) { r.Header.Set("X-Organization-Id", browserTestID()) },
		func(r *http.Request) { r.Header.Set("X-Connection-Id", browserTestID()) }, func(r *http.Request) { r.Header.Set("X-Project-Id", browserTestID()) },
		func(r *http.Request) { r.TransferEncoding = []string{"chunked"} }, func(r *http.Request) { r.ContentLength = -1 },
	} {
		r := contentRequest(path)
		mutate(r)
		if desktopContentBoundary("https://studio.example.invalid", r) {
			t.Fatal("ambiguous content accepted")
		}
	}
	get := contentRequest("/v2/artifacts/" + browserTestID() + "/content?store_id=" + browserTestID() + "&artifact_id=" + browserTestID())
	get.Method = "GET"
	get.Body = nil
	get.ContentLength = 0
	if !desktopContentBoundary("https://studio.example.invalid", get) {
		t.Fatal("original object query rejected")
	}
	if _, err := NewPublicMCPHandler(nil, nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

type contentRoutingCore struct {
	principal     map[string]any
	station, kind string
	err           error
	calls         []string
}

func (*contentRoutingCore) Receiver() string { return "core" }
func (c *contentRoutingCore) Call(_ context.Context, route string, _ any) ([]byte, error) {
	c.calls = append(c.calls, route)
	if c.err != nil {
		return nil, c.err
	}
	if route == "/internal/identity/content-credentials/resolve/v1" {
		return json.Marshal(map[string]string{"station_id": c.station, "kind": c.kind})
	}
	return json.Marshal(c.principal)
}

type publicContentFixture struct {
	content    *DesktopContentHandler
	public     http.Handler
	core       *contentRoutingCore
	management *int
	connection *connectionHTTPFixture
}

// PostgreSQL, the credential consumer, the persistent upload registry, the
// Artifact HTTP coordinator and public composition are real. Core and legacy
// management responses are explicit peers; no downstream object exists here.
func newPublicContentFixture(t *testing.T) publicContentFixture {
	t.Helper()
	desktop, peer, f := newDesktopMCPFixture(t)
	core := &contentRoutingCore{principal: peer.core.reply, station: peer.StationID(), kind: "business_mcp"}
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
	management := new(int)
	legacy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { *management++; w.WriteHeader(401) })
	content, err := NewDesktopContentHandler("https://studio.example.invalid", f.flowFixture.service, f.h.sources, consumer, artifact, legacy)
	if err != nil {
		t.Fatal(err)
	}
	public, err := NewPublicMCPHandler(desktop, content)
	if err != nil {
		t.Fatal(err)
	}
	otherConsumer, _ := desktopconnection.NewCredentialConsumer(f.store, core)
	if _, err = NewDesktopContentHandler("https://studio.example.invalid", f.flowFixture.service, f.h.sources, otherConsumer, artifact, legacy); !errors.Is(err, ErrInvalid) {
		t.Fatal("foreign artifact consumer composed", err)
	}
	return publicContentFixture{content, public, core, management, f}
}

func publicContentServe(h http.Handler, r *http.Request) *desktopMCPWriter {
	w := &desktopMCPWriter{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(w, r)
	return w
}

func TestPublicContentRealRegistryNoReadAndNoAuthFallback(t *testing.T) {
	f := newPublicContentFixture(t)
	path := "/v2/artifacts/uploads/" + browserTestID() + "/content"
	tracked := &browserHTTPTrackedBody{Reader: strings.NewReader("untouched upload")}
	r := contentRequest(path)
	r.Body = tracked
	w := publicContentServe(f.public, r)
	if w.Code != 404 || tracked.reads != 0 || *f.management != 0 || len(f.core.calls) != 3 {
		t.Fatal("unknown upload read or manager fallback", w.Code, tracked.reads, len(f.core.calls))
	}
	// A valid management classification still runs the original manager handler;
	// its rejection must never trigger the business handler or another Core call.
	f.core.kind = "management"
	f.core.calls = nil
	w = publicContentServe(f.public, contentRequest(path))
	if w.Code != 401 || *f.management != 1 || len(f.core.calls) != 1 {
		t.Fatal("management rejection retried", w.Code)
	}
	f.core.err = serviceidentity.ErrUnavailable
	f.core.calls = nil
	w = publicContentServe(f.public, contentRequest(path))
	if w.Code != 503 || *f.management != 1 || len(f.core.calls) != 1 {
		t.Fatal("dependency fell back", w.Code)
	}
	f.core.err = serviceidentity.ErrDenied
	f.core.calls = nil
	w = publicContentServe(f.public, contentRequest(path))
	if w.Code != 401 || *f.management != 1 || len(f.core.calls) != 1 {
		t.Fatal("identity denial fell back", w.Code)
	}
}

func TestPublicContentReservedRoutesAndReadBeforeAuth(t *testing.T) {
	f := newPublicContentFixture(t)
	for _, path := range []string{"/v2/artifacts", "/v2/artifacts/uploads", "/v2/artifacts/other", "/mcp/desktop", "/mcp/desktop/not-a-connection", "/mcp/unknown", "/internal/identity", "/internal/identity/content-credentials/resolve/v1", "/.well-known/oauth-protected-resource/unknown", "/.well-known/oauth-authorization-server/other", "//mcp/desktop/unknown", "/else/../internal/identity", "/else/../v2/artifacts", "/v2//artifacts/uploads/unknown/content"} {
		tracked := &browserHTTPTrackedBody{Reader: strings.NewReader("untrusted")}
		r := contentRequest(path)
		r.Body = tracked
		w := publicContentServe(f.public, r)
		if w.Code < 400 || *f.management != 0 || len(f.core.calls) != 0 || tracked.reads != 0 {
			t.Fatal("reserved route fell back or consumed body", path, w.Code)
		}
	}
	for _, mutate := range []func(*http.Request){func(r *http.Request) { r.Header.Del("Authorization") }, func(r *http.Request) { r.Header.Add("Authorization", "Bearer other") }, func(r *http.Request) { r.Header.Set("Cookie", "admin=fixture") }, func(r *http.Request) { r.Header.Set("X-User-Id", browserTestID()) }, func(r *http.Request) { r.Host = "other.invalid" }} {
		r := contentRequest("/v2/artifacts/uploads/" + browserTestID() + "/content")
		tracked := &browserHTTPTrackedBody{Reader: strings.NewReader("untrusted")}
		r.Body = tracked
		mutate(r)
		w := publicContentServe(f.public, r)
		if w.Code < 400 || *f.management != 0 || len(f.core.calls) != 0 || tracked.reads != 0 {
			t.Fatal("invalid identity consumed body", w.Code)
		}
	}
	for _, path := range []string{"/mcp", "/", "/identity/desktop/oauth/token"} {
		w := publicContentServe(f.public, contentRequest(path))
		if w.Code != 401 {
			t.Fatal("original application missing")
		}
	}
	if *f.management != 3 {
		t.Fatal("original routes changed")
	}
}

func TestPublicContentTLSFreshClassification(t *testing.T) {
	f := newPublicContentFixture(t)
	server := httptest.NewTLSServer(f.public)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	path := "/v2/artifacts/uploads/" + browserTestID() + "/content"
	for _, tc := range []struct {
		kind   string
		err    error
		status int
	}{{"business_mcp", nil, 404}, {"management", nil, 401}, {"business_mcp", serviceidentity.ErrUnavailable, 503}} {
		f.core.kind = tc.kind
		f.core.err = tc.err
		f.core.calls = nil
		r, err := http.NewRequest("PUT", server.URL+path, strings.NewReader("unregistered upload"))
		if err != nil {
			t.Fatal(err)
		}
		r.Host = "studio.example.invalid"
		r.Header.Set("Authorization", "Bearer opaque-fixture")
		r.Header.Set("Content-Type", "application/octet-stream")
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status || len(f.core.calls) == 0 {
			t.Fatal("TLS route result", response.StatusCode)
		}
	}
	if *f.management != 1 {
		t.Fatal("TLS fallback crossed identity boundary")
	}
}

func TestPublicContentSharesPersistentSourceBudget(t *testing.T) {
	f := newPublicContentFixture(t)
	path := "/v2/artifacts/uploads/" + browserTestID() + "/content"
	f.core.kind = "management"
	if w := publicContentServe(f.public, contentRequest(path)); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if _, err := f.connection.flowFixture.service.pool.Exec(t.Context(), `UPDATE studio.business_browser_rate_buckets SET available=0,updated_at=clock_timestamp()`); err != nil {
		t.Fatal(err)
	}
	f.core.calls = nil
	w := publicContentServe(f.public, contentRequest(path))
	if w.Code != 429 || len(f.core.calls) != 0 || *f.management != 1 {
		t.Fatal("shared source budget bypassed", w.Code)
	}
}
