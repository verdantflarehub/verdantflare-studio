package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

// HTTP peers are protocol fixtures. Run these integration tests in 5090 dev;
// they do not prove ordinary-member provisioning or a real Blender edit.
type blenderBridgeFixture struct {
	router  http.Handler
	server  *Server
	mode    atomic.Value
	revoked atomic.Bool
	epoch   atomic.Int32
	drift   atomic.Bool
	reads   atomic.Int32
	writes  atomic.Int32
	last    string
	user    string
	org     string
	request string
}

func newBlenderBridgeFixture(t *testing.T) *blenderBridgeFixture {
	t.Helper()
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	f := &blenderBridgeFixture{user: id(), org: id(), request: id()}
	f.mode.Store("")
	stationID, sessionID, issued := id(), id(), time.Now().Add(-time.Minute).UTC()
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/identity/me" || r.Header.Get("Authorization") != "Bearer actual-member-token" || f.revoked.Load() {
			w.WriteHeader(401)
			io.WriteString(w, `{"code":"UNAUTHENTICATED"}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"station_id": stationID, "session_id": sessionID, "user_id": f.user, "organization_id": f.org,
			"organization_name": "fixture", "request_id": r.Header.Get("X-Request-ID"), "username": "fixture-member", "roles": []string{"member"},
			"scopes": []string{"identity:read"}, "issued_at": issued, "expires_at": issued.Add(time.Hour), "revocation_version": f.epoch.Load(), "policy_version": 1})
	}))
	t.Cleanup(core.Close)
	fixture, err := os.ReadFile("../../mcp/testdata/desktop-blender-tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var definitions []mcp.ToolDefinition
	if json.Unmarshal(fixture, &definitions) != nil {
		t.Fatal("original schemas")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.reads.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("b", 32) || r.Header.Get("X-User-Id") != f.user || r.Header.Get("X-Organization-Id") != f.org || r.Header.Get("X-Request-Id") != f.request {
			t.Error("verified context missing")
		}
		for _, key := range []string{"Cookie", "Origin", "X-Instance-Id", "X-Project-Id", "X-Forwarded-Host", "Mcp-Session-Id"} {
			if r.Header.Get(key) != "" {
				t.Error("external header forwarded", key)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "private=must-not-leak")
		if f.mode.Load().(string) == "redirect" {
			w.Header().Set("Location", core.URL+"/must-not-follow")
			w.WriteHeader(302)
			io.WriteString(w, `{}`)
			return
		}
		if r.URL.Path == "/internal/instances" {
			json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "capabilities": map[string]bool{"create": true}, "instances": []map[string]any{
				{"alias": "blenderA", "instance_id": uuid.NewString(), "name": "Assigned test instance", "project_id": id(), "access": "edit", "status": "running", "endpoint": "PRIVATE_BACKEND", "_resource_binding": map[string]string{"pod": "PRIVATE_BACKEND"}},
			}})
			return
		}
		if r.URL.Path != "/internal/mcp/blenderA" {
			w.WriteHeader(403)
			io.WriteString(w, `{"code":"INSTANCE_ACCESS_DENIED"}`)
			return
		}
		var rpc struct {
			ID     string          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&rpc) != nil {
			t.Error("invalid internal request")
			w.WriteHeader(400)
			return
		}
		result := any(map[string]any{})
		switch rpc.Method {
		case "initialize":
			result = map[string]any{"serverInfo": map[string]string{"name": "verdantflare-blender-blenderA", "version": "0.1.21"}, "protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": definitions}
			switch f.mode.Load().(string) {
			case "quote":
				result = map[string]any{"tools": append(append([]mcp.ToolDefinition{}, definitions...), mcp.ToolDefinition{Name: "blender.budget", Description: "Quote", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"tool": map[string]any{"type": "string"}, "arguments": map[string]any{"type": "object"}}}})}
			case "revoke-after-directory":
				f.revoked.Store(true)
			case "epoch-after-directory":
				f.epoch.Add(1)
			case "target-after-directory":
				f.drift.Store(true)
			}
		case "tools/call":
			if f.mode.Load() == "quote" {
				var q struct {
					Name      string
					Arguments map[string]any
				}
				if json.Unmarshal(rpc.Params, &q) != nil || q.Name != "blender.budget" || q.Arguments["tool"] != "scene.get" {
					t.Error("unexpected Blender operation")
				}
				quote := map[string]any{"tool": "scene.get", "estimated_at": "2026-12-26T00:00:00Z", "status": "unknown", "basis": map[string]any{"count": 1, "operation": "scene.get", "instance_alias": "blenderA"}, "items": []any{map[string]any{"source": "blender", "unit": nil, "amount": nil}}, "reason": "No rate", "points": nil}
				text, _ := json.Marshal(quote)
				result = map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}, "isError": false, "structuredContent": quote}
				break
			}
			f.writes.Add(1)
			f.last = string(rpc.Params)
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": `{"operation_id":"original","state":"completed"}`}}, "isError": false}
			if f.mode.Load().(string) == "business-error" {
				result = map[string]any{"content": []map[string]string{{"type": "text", "text": `{"code":"INSTANCE_EDIT_LEASE_HELD"}`}}, "isError": true}
			}
			switch f.mode.Load().(string) {
			case "image-block":
				result = map[string]any{"content": []any{map[string]any{"type": "image", "data": "AA==", "mimeType": "image/png"}}, "isError": false}
			case "nested-text":
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"files":[{"content_base64":"AA=="}]}`}}, "isError": false}
			case "nested-structured":
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "{}"}}, "isError": true, "structuredContent": map[string]any{"files": []any{map[string]any{"download_url": "https://example.invalid/a"}}}}
			}
			if f.mode.Load().(string) == "malformed-result" {
				result = map[string]bool{"ok": true}
			}
		}
		switch f.mode.Load().(string) {
		case "wrong-id":
			rpc.ID = "wrong-request"
		case "duplicate-json":
			io.WriteString(w, `{"jsonrpc":"2.0","id":"same","id":"different","result":{}}`)
			return
		case "wrong-type":
			w.Header().Set("Content-Type", "text/html")
		case "compressed":
			w.Header().Set("Content-Encoding", "gzip")
		case "oversize":
			io.WriteString(w, strings.Repeat("x", (4<<20)+1))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": result})
	}))
	t.Cleanup(upstream.Close)
	station, err := application.NewStation(core.URL)
	if err != nil {
		t.Fatal(err)
	}
	router, server := NewServer(station, "https://studio.example", fstest.MapFS{})
	f.router, f.server = router, server
	server.blenderEndpoint = func() (string, bool) {
		if f.drift.Load() {
			return core.URL + "/internal/mcp", true
		}
		return upstream.URL + "/internal/mcp", true
	}
	t.Setenv("STUDIO_BLENDER_SERVICE_TOKEN", strings.Repeat("b", 32))
	return f
}

func (f *blenderBridgeFixture) call(t *testing.T, method, name, arguments, token string) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{"jsonrpc": "2.0", "id": "outer-request", "method": method}
	if method == "tools/call" {
		payload["params"] = map[string]any{"name": name, "arguments": json.RawMessage(arguments)}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Request-Id", f.request)
	r.Header.Set("X-Instance-Id", "untrusted-override")
	r.Header.Set("Cookie", "external=never-forward")
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, r)
	return w
}

const bridgeCreateArguments = `{"instance_alias":"blenderA","tool_name":"object.create","arguments":{"object_id":"test-object","primitive":"cube","scene_version":9007199254740993,"editing_session_id":"original-session","idempotency_key":"original-stable-key"}}`

func TestStationBlenderExecutionControls(t *testing.T) {
	f := newBlenderBridgeFixture(t)
	for _, field := range []string{"budget_limit", "budget_unit", "price_ceiling", "budget_per_call", "total_budget",
		"points", "platform_points", "budget", "quote_id", "approval", "approved", "approval_id", "budget_approved",
		"max_cost", "costLimit", "maxPrice", "budgetLimit"} {
		for _, value := range []string{`null`, `"do-not-echo"`} {
			args := strings.Replace(bridgeCreateArguments, `"arguments":{`, `"arguments":{"`+field+`":`+value+`,`, 1)
			w := f.call(t, "tools/call", "blender.call", args, "actual-member-token")
			if w.Code != 400 || !strings.Contains(w.Body.String(), "unsupported_parameter: arguments."+field+".") ||
				strings.Contains(w.Body.String(), "do-not-echo") || f.reads.Load() != 0 || f.writes.Load() != 0 {
				t.Fatalf("%s: status=%d reads=%d writes=%d", field, w.Code, f.reads.Load(), f.writes.Load())
			}
		}
	}
}

func TestStationBlenderBudget(t *testing.T) {
	f := newBlenderBridgeFixture(t)
	const args = `{"tool":"blender.call","arguments":{"instance_alias":"blenderA","tool_name":"scene.get","arguments":{}}}`
	w := f.call(t, "tools/call", "blender.budget", args, "actual-member-token")
	if w.Code == 200 || f.writes.Load() != 0 {
		t.Fatal("legacy directory accepted quote")
	}
	f.mode.Store("quote")
	w = f.call(t, "tools/call", "blender.budget", args, "actual-member-token")
	if w.Code != 404 || f.writes.Load() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestStationBlenderBridgeDiscoveryProjectionAndOriginalCall(t *testing.T) {
	f := newBlenderBridgeFixture(t)
	if w := f.call(t, "tools/call", "studio.discover_tools", `{"domain":"blender"}`, "actual-member-token"); w.Code != 200 || strings.Count(w.Body.String(), `"name":"blender.`) != 3 {
		t.Fatal("three wrapper directory missing", w.Code, w.Body.String())
	}
	w := f.call(t, "tools/call", "blender.instances", `{}`, "actual-member-token")
	if w.Code != 200 || strings.Contains(w.Body.String(), "PRIVATE_BACKEND") || strings.Contains(w.Body.String(), "capabilities") || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("instance directory not safely projected", w.Code, w.Body.String())
	}
	w = f.call(t, "tools/call", "blender.tools", `{"instance_alias":"blenderA"}`, "actual-member-token")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "scene.get") {
		t.Fatal("original directory missing", w.Code, w.Body.String())
	}
	w = f.call(t, "tools/call", "blender.call", bridgeCreateArguments, "actual-member-token")
	if w.Code != 200 || f.writes.Load() != 1 || !strings.Contains(f.last, "9007199254740993") || !strings.Contains(f.last, "original-session") || !strings.Contains(f.last, "original-stable-key") || !strings.Contains(w.Body.String(), `"id":"outer-request"`) {
		t.Fatal("original call changed or replayed", w.Code, f.writes.Load(), f.last)
	}
}

func TestStationBlenderBridgeMissingConflictAndInvalidRefusals(t *testing.T) {
	f := newBlenderBridgeFixture(t)
	for _, args := range []string{
		`{"instance_alias":"blenderA/../../other"}`, `{"instance_alias":"blenderA","origin":"https://other.invalid"}`,
		`{"instance_alias":"blenderA","tool_name":"instance.destroy","arguments":{}}`,
	} {
		if w := f.call(t, "tools/call", "blender.call", args, "actual-member-token"); w.Code != 400 || f.reads.Load() != 0 {
			t.Fatal("invalid wrapper reached service", w.Code, f.reads.Load())
		}
	}
	if w := f.call(t, "tools/call", "blender.instances", `{}`, "invalid"); w.Code != 401 || f.reads.Load() != 0 {
		t.Fatal("invalid identity reached service")
	}
	if w := f.call(t, "tools/call", "blender.tools", `{"instance_alias":"blenderB"}`, "actual-member-token"); w.Code != 403 || !strings.Contains(w.Body.String(), "INSTANCE_ACCESS_DENIED") {
		t.Fatal("instance ACL denial lost", w.Code, w.Body.String())
	}
	before := f.writes.Load()
	if w := f.call(t, "tools/call", "blender.call", `{"instance_alias":"blenderA","tool_name":"object.create","arguments":{}}`, "actual-member-token"); w.Code != 400 || f.writes.Load() != before {
		t.Fatal("invalid original arguments dispatched")
	}
	if tools := f.server.withBlenderBridgeTools([]mcp.ToolDefinition{{Name: "blender.call"}, {Name: "project.open"}}); len(tools) != 1 || tools[0].Name != "project.open" {
		t.Fatal("conflicting bridge shadowed provider or lost other domain")
	}
	t.Setenv("STUDIO_BLENDER_SERVICE_TOKEN", "")
	w := f.call(t, "tools/list", "", "", "actual-member-token")
	if w.Code != 200 || strings.Contains(w.Body.String(), "blender.") {
		t.Fatal("missing configuration advertised")
	}
	count := f.reads.Load()
	if w := f.call(t, "tools/call", "blender.instances", `{}`, "actual-member-token"); w.Code != 503 || f.reads.Load() != count {
		t.Fatal("missing configuration dispatched")
	}
}

func TestStationBlenderBridgeContinuousIdentityAndTarget(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		status int
	}{{"revoke-after-directory", 401}, {"epoch-after-directory", 403}, {"target-after-directory", 503}} {
		t.Run(tc.mode, func(t *testing.T) {
			f := newBlenderBridgeFixture(t)
			f.mode.Store(tc.mode)
			w := f.call(t, "tools/call", "blender.call", bridgeCreateArguments, "actual-member-token")
			if w.Code != tc.status || f.writes.Load() != 0 || f.reads.Load() != 2 {
				t.Fatal("changed authority dispatched a write", w.Code, f.reads.Load(), f.writes.Load())
			}
		})
	}
}

func TestStationBlenderBridgeProtocolAndBusinessFailure(t *testing.T) {
	for _, mode := range []string{"redirect", "wrong-id", "duplicate-json", "wrong-type", "compressed", "oversize", "malformed-result", "business-error", "image-block", "nested-text", "nested-structured"} {
		t.Run(mode, func(t *testing.T) {
			f := newBlenderBridgeFixture(t)
			f.mode.Store(mode)
			w := f.call(t, "tools/call", "blender.call", bridgeCreateArguments, "actual-member-token")
			switch mode {
			case "image-block", "nested-text", "nested-structured":
				if f.writes.Load() != 1 {
					t.Fatal("expected one upstream write", f.writes.Load())
				}
			}
			if mode == "business-error" {
				if w.Code != 200 || !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), "INSTANCE_EDIT_LEASE_HELD") || f.writes.Load() != 1 {
					t.Fatal("original business error lost or replayed", w.Code, w.Body.String())
				}
			} else if w.Code != 502 || f.writes.Load() > 1 {
				t.Fatal("invalid response accepted or replayed", w.Code, f.writes.Load())
			}
			if w.Header().Get("Set-Cookie") != "" {
				t.Fatal("backend cookie leaked")
			}
		})
	}
}
