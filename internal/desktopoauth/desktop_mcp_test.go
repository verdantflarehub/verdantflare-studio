package desktopoauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

func desktopMCPRequest(path, body string) *http.Request {
	r := httptest.NewRequest("POST", "https://studio.example.invalid"+path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.9:1234"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer fixture-business-token")
	return r
}
func TestDesktopMCPBoundaryPathOriginAndBearer(t *testing.T) {
	id := browserTestID()
	if _, ok := desktopMCPConnection(DesktopMCPRoot+id, DesktopMCPRoot); !ok {
		t.Fatal("canonical path")
	}
	for _, path := range []string{DesktopMCPRoot + id + "/", DesktopMCPRoot + strings.ToUpper(id), DesktopMCPRoot + "../" + id, DesktopMCPRoot + id + "/other", "/mcp/" + id} {
		if _, ok := desktopMCPConnection(path, DesktopMCPRoot); ok {
			t.Fatal("alias path", path)
		}
	}
	for _, change := range []func(*http.Request){func(r *http.Request) { r.Host = "other.invalid" }, func(r *http.Request) { r.URL.RawPath = r.URL.Path }, func(r *http.Request) { r.URL.ForceQuery = true }, func(r *http.Request) { r.URL.RawQuery = "x=1" }, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") }, func(r *http.Request) {
		r.Header.Add("Origin", "https://studio.example.invalid")
		r.Header.Add("Origin", "https://studio.example.invalid")
	}, func(r *http.Request) { r.Header.Set("Cookie", "x=y") }, func(r *http.Request) { r.Header.Set("X-User-Id", id) }, func(r *http.Request) { r.Header.Set("X-Project-Id", id) }, func(r *http.Request) { r.Header.Set("Content-Encoding", "identity") }} {
		r := desktopMCPRequest(DesktopMCPRoot+id, `{}`)
		change(r)
		if desktopMCPBoundary("https://studio.example.invalid", r) {
			t.Fatal("unsafe public boundary")
		}
	}
	r := desktopMCPRequest(DesktopMCPRoot+id, `{}`)
	if _, ok := desktopMCPBearer(r); !ok {
		t.Fatal("valid bearer")
	}
	for _, bad := range []string{"", "bearer x", "Bearer ", "Bearer x y", "Bearer x\t", "Bearer " + strings.Repeat("x", 4097)} {
		r.Header.Set("Authorization", bad)
		if _, ok := desktopMCPBearer(r); ok {
			t.Fatal("bad bearer")
		}
	}
	r.Header.Set("Authorization", "Bearer x")
	r.Header.Add("Authorization", "Bearer x")
	if _, ok := desktopMCPBearer(r); ok {
		t.Fatal("multiple bearers")
	}
}

// The RPC dispatcher is an explicit fixture; identity, local connection and
// shared source budgets below use real consumers and PostgreSQL persistence.
type desktopMCPPeer struct {
	consumer    *desktopconnection.CredentialConsumer
	connection  desktopconnection.Connection
	core        *desktopMCPCore
	calls       int
	beforeCheck func()
}
type desktopMCPCore struct {
	reply  map[string]any
	denied bool
	calls  int
}

func (*desktopMCPCore) Receiver() string { return "core" }
func (c *desktopMCPCore) Call(context.Context, string, any) ([]byte, error) {
	c.calls++
	if c.denied {
		return nil, desktopconnection.ErrUnauthorized
	}
	return json.Marshal(c.reply)
}
func (d *desktopMCPPeer) StationID() string    { return d.consumer.StationID() }
func (d *desktopMCPPeer) PublicOrigin() string { return d.consumer.PublicOrigin() }
func (d *desktopMCPPeer) CredentialConsumer() *desktopconnection.CredentialConsumer {
	return d.consumer
}
func (d *desktopMCPPeer) Resolve(ctx context.Context, token, id, request string) (*desktopconnection.CredentialAuthorization, error) {
	return d.consumer.Resolve(ctx, token, id, request)
}
func (d *desktopMCPPeer) Check(ctx context.Context, resolve mcp.DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error) {
	if d.beforeCheck != nil {
		d.beforeCheck()
		d.beforeCheck = nil
	}
	a, e := resolve(ctx)
	if e != nil {
		return nil, e
	}
	if first != nil && !first.SameRequestBinding(a) {
		return nil, desktopconnection.ErrForbidden
	}
	return a, d.consumer.Recheck(ctx, a, a.Principal().RequestID)
}
func (d *desktopMCPPeer) Tools(ctx context.Context, resolve mcp.DesktopArtifactIdentity) ([]mcp.ToolDefinition, error) {
	_, e := d.Check(ctx, resolve, nil)
	return []mcp.ToolDefinition{{Name: "project.list", Description: "explicit protocol fixture", InputSchema: map[string]any{"type": "object"}}}, e
}
func (d *desktopMCPPeer) Call(ctx context.Context, resolve mcp.DesktopArtifactIdentity, name string, raw []byte) (any, int, error) {
	d.calls++
	_, e := d.Check(ctx, resolve, nil)
	return json.RawMessage(`{"content":[{"type":"text","text":"denied"}],"isError":true}`), 403, e
}

type desktopMCPWriter struct {
	*httptest.ResponseRecorder
	reads, writes []time.Time
}

func (w *desktopMCPWriter) SetReadDeadline(t time.Time) error {
	w.reads = append(w.reads, t)
	return nil
}
func (w *desktopMCPWriter) SetWriteDeadline(t time.Time) error {
	w.writes = append(w.writes, t)
	return nil
}
func desktopMCPServe(h *DesktopMCPHandler, r *http.Request) *desktopMCPWriter {
	w := &desktopMCPWriter{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(w, r)
	return w
}

func newDesktopMCPFixture(t *testing.T) (*DesktopMCPHandler, *desktopMCPPeer, *connectionHTTPFixture) {
	t.Helper()
	f := newConnectionHTTPFixture(t)
	f.create.ScopeID = "workbuddy-b01-v1"
	c := f.makeConnection(t)
	core := &desktopMCPCore{reply: map[string]any{"credential_id": browserTestID(), "kind": "business_mcp", "station_id": c.StationID, "organization_id": c.OrganizationID, "subject_id": c.OwnerUserID, "connection_id": c.ConnectionID, "device_id": c.DeviceID, "host_product_id": c.HostProductID, "resource": "https://studio.example.invalid" + DesktopMCPRoot + c.ConnectionID, "scope_id": c.ScopeID, "connection_revision": c.Revision, "authorization_epoch": c.AuthorizationEpoch, "mapping_id": browserTestID(), "mapping_epoch": 1, "expires_at": time.Now().Add(time.Hour).UTC()}}
	consumer, e := desktopconnection.NewCredentialConsumer(f.store, core)
	if e != nil {
		t.Fatal(e)
	}
	d := &desktopMCPPeer{consumer: consumer, connection: c, core: core}
	h, e := NewDesktopMCPHandler("https://studio.example.invalid", f.flowFixture.service, f.h.sources, d)
	if e != nil {
		t.Fatal(e)
	}
	return h, d, f
}

func TestDesktopMCPHTTPDiscoveryWithoutConnectionOracle(t *testing.T) {
	h, d, _ := newDesktopMCPFixture(t)
	id := browserTestID() // Unknown connections still receive public metadata only.
	for _, path := range []string{DesktopAuthorizationMetadataPath, DesktopResourceMetadataRoot + id} {
		r := desktopMCPRequest(path, "")
		r.Method = "GET"
		r.Header.Del("Authorization")
		w := desktopMCPServe(h, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "https://studio.example.invalid/identity/desktop/oauth") || d.core.calls != 0 {
			t.Fatal("public discovery", w.Code)
		}
		if strings.Contains(w.Body.String(), "pending") || strings.Contains(w.Body.String(), "fixture-business-token") {
			t.Fatal("identity oracle")
		}
	}
	r := desktopMCPRequest(DesktopMCPRoot+id, `{}`)
	r.Header.Del("Authorization")
	w := desktopMCPServe(h, r)
	if w.Code != 401 || w.Header().Get("WWW-Authenticate") != `Bearer resource_metadata="https://studio.example.invalid`+DesktopResourceMetadataRoot+id+`", scope="vf:mcp"` {
		t.Fatal("exact resource challenge", w.Code)
	}
	for _, method := range []string{"GET", "DELETE", "OPTIONS"} {
		r = desktopMCPRequest(DesktopMCPRoot+id, "")
		r.Method = method
		w = desktopMCPServe(h, r)
		if w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Fatal("unimplemented method", method, w.Code)
		}
	}
}

func TestDesktopMCPHTTPProtocolAndNativeBusinessError(t *testing.T) {
	h, d, _ := newDesktopMCPFixture(t)
	path := DesktopMCPRoot + d.connection.ConnectionID
	for _, version := range []string{"2025-03-26", "2025-06-18"} {
		r := desktopMCPRequest(path, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+version+`","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`)
		w := desktopMCPServe(h, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), version) || w.Header().Get("Mcp-Session-Id") != "" || len(w.reads) != 2 || !w.reads[1].IsZero() {
			t.Fatal("stateless initialization/deadline", w.Code)
		}
	}
	w := desktopMCPServe(h, desktopMCPRequest(path, `{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if w.Code != 202 || w.Body.Len() != 0 {
		t.Fatal("notification reply")
	}
	w = desktopMCPServe(h, desktopMCPRequest(path, `{"jsonrpc":"2.0","id":"list","method":"tools/list"}`))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "project.list") {
		t.Fatal("tool discovery", w.Code)
	}
	w = desktopMCPServe(h, desktopMCPRequest(path, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"project.list","arguments":{"approval_id":null}}}`))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "unsupported_parameter: approval_id") || d.calls != 0 {
		t.Fatal("control reached dispatch", w.Code, d.calls)
	}
	w = desktopMCPServe(h, desktopMCPRequest(path, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"project.list","arguments":{}}}`))
	if w.Code != 403 || w.Result().Header.Get("Content-Type") != "application/json" || !strings.Contains(w.Body.String(), `"isError":true`) || d.calls != 1 {
		t.Fatal("native error changed", w.Code)
	}
	for _, body := range []string{`{"jsonrpc":"2.0","id":1,"method":"ping","method":"tools/list"}`, `[]`, `{"jsonrpc":"2.0","method":"tools/list"}`, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"project.list","arguments":null}}`} {
		w = desktopMCPServe(h, desktopMCPRequest(path, body))
		if w.Code != 400 {
			t.Fatal("malformed protocol", w.Code)
		}
	}
}

type desktopMCPBody struct {
	reads  int
	onRead func()
}

func (b *desktopMCPBody) Read([]byte) (int, error) {
	b.reads++
	if b.onRead != nil {
		b.onRead()
	}
	return 0, io.EOF
}
func (*desktopMCPBody) Close() error { return nil }
func TestDesktopMCPHTTPRejectsBeforeBodyAndDoesNotTrustHeaders(t *testing.T) {
	h, d, _ := newDesktopMCPFixture(t)
	path := DesktopMCPRoot + d.connection.ConnectionID
	for _, change := range []func(*http.Request){func(r *http.Request) { r.Header.Del("Authorization") }, func(r *http.Request) { r.Header.Set("Cookie", "x=y") }, func(r *http.Request) { r.Header.Set("X-User-Id", browserTestID()) }, func(r *http.Request) { r.Header.Set("X-VF-MCP-Tool-Names", "portable-v1") }, func(r *http.Request) { r.Header.Set("MCP-Protocol-Version", "future") }} {
		r := desktopMCPRequest(path, `{}`)
		body := &desktopMCPBody{}
		r.Body = body
		change(r)
		w := desktopMCPServe(h, r)
		if w.Code < 400 || body.reads != 0 || d.calls != 0 {
			t.Fatal("rejection read body or dispatched", w.Code)
		}
	}
	d.core.reply["connection_id"] = browserTestID()
	r := desktopMCPRequest(path, `{}`)
	body := &desktopMCPBody{}
	r.Body = body
	w := desktopMCPServe(h, r)
	if w.Code != 401 || body.reads != 0 || w.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("invalid credential read body", w.Code)
	}
}

func TestDesktopMCPHTTPFreshIdentityAfterBodyAndSharedSourceBudget(t *testing.T) {
	h, d, f := newDesktopMCPFixture(t)
	path := DesktopMCPRoot + d.connection.ConnectionID
	d.beforeCheck = func() { d.core.reply["mapping_id"] = browserTestID() }
	w := desktopMCPServe(h, desktopMCPRequest(path, `{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if w.Code != 403 || d.calls != 0 {
		t.Fatal("body-time identity drift", w.Code)
	}
	// Another handler replica sees the same durable exhausted source bucket.
	h2, e := NewDesktopMCPHandler("https://studio.example.invalid", h.flows, h.sources, d)
	if e != nil {
		t.Fatal(e)
	}
	r := desktopMCPRequest(path, `{}`)
	key, e := h.sources.Key(r)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.pool.Exec(t.Context(), `UPDATE studio.business_browser_rate_buckets SET available=0,updated_at=clock_timestamp() WHERE station_id=$1 AND bucket_key=$2`, h.flows.station, "source:"+key)
	if e != nil {
		t.Fatal(e)
	}
	body := &desktopMCPBody{}
	r.Body = body
	w = desktopMCPServe(h2, r)
	if w.Code != 429 || body.reads != 0 || d.calls != 0 {
		t.Fatal("shared budget bypass", w.Code)
	}
}

func TestDesktopMCPHTTPTLSLifecycle(t *testing.T) {
	h, d, _ := newDesktopMCPFixture(t)
	peer := httptest.NewTLSServer(h)
	defer peer.Close()
	path := DesktopMCPRoot + d.connection.ConnectionID
	for _, body := range []string{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`} {
		r, e := http.NewRequest("POST", peer.URL+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		r.Host = "studio.example.invalid"
		r.Header.Set("Authorization", "Bearer fixture-business-token")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("X-Request-Id", "untrusted-request")
		response, e := peer.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(response.Body)
		response.Body.Close()
		if e != nil || (response.StatusCode != 200 && response.StatusCode != 202) || !browserID(response.Header.Get("X-Request-Id")) || response.Header.Get("Mcp-Session-Id") != "" || strings.Contains(string(b), "fixture-business-token") || response.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("real TLS lifecycle", response.StatusCode, e)
		}
	}
}
