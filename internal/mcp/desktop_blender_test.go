package mcp

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

func desktopBlenderFixtureTools(t *testing.T) ([]ToolDefinition, string) {
	t.Helper()
	raw, err := os.ReadFile("testdata/desktop-blender-tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var tools []ToolDefinition
	if json.Unmarshal(raw, &tools) != nil {
		t.Fatal("source snapshot")
	}
	tools, digest, err := desktopNamedDefinitions(ServiceRegistration{Domain: "blender", Version: "0.1.20", Tools: tools}, "blender", desktopBlenderNames)
	if err != nil {
		t.Fatal(err)
	}
	return tools, digest
}

func TestDesktopBlenderBoundaryOriginalSchemasAndClosedWrappers(t *testing.T) {
	tools, digest := desktopBlenderFixtureTools(t)
	for _, tool := range tools {
		compiler := desktopSchemaCompiler()
		if compiler.AddResource("vf://blender/"+tool.Name, tool.InputSchema) != nil {
			t.Fatal(tool.Name)
		}
		if _, err := compiler.Compile("vf://blender/" + tool.Name); err != nil {
			t.Fatal(tool.Name, err)
		}
	}
	p := DesktopBlenderPolicy{"https://blender.test", "0.1.20", digest}
	d, err := NewDesktopBlender(&Gateway{httpClient: &http.Client{}}, &desktopconnection.CredentialConsumer{}, p)
	if err != nil || len(d.Tools()) != 3 {
		t.Fatal(err)
	}
	for _, origin := range []string{"https://blender.test/", "https://blender.test?", "https://blender.test#", "https://user:password@blender.test", "https://blender.test/path", "file:///blender", "https://blender.test/#x"} {
		bad := p
		bad.Origin = origin
		if ValidateDesktopBlenderPolicy(bad) == nil {
			t.Fatal("unsafe origin", origin)
		}
	}
	for _, raw := range []string{`null`, `{"instance_alias":"blenderA/../../other","tool_name":"scene.get","arguments":{}}`, `{"instance_alias":"blenderA","tool_name":"instance.destroy","arguments":{}}`, `{"instance_alias":"blenderA","tool_name":"scene.get","arguments":{},"origin":"https://other.test"}`, `{"instance_alias":"blenderA","instance_alias":"blenderB","tool_name":"scene.get","arguments":{}}`} {
		if _, err := d.arguments("blender.call", []byte(raw)); err == nil {
			t.Fatal("invalid wrapper", raw)
		}
	}
	listed := d.Tools()
	listed[0].InputSchema["properties"] = nil
	if _, err := d.arguments("blender.call", []byte(`{"instance_alias":"blenderA","tool_name":"scene.get","arguments":{"editing_session_id":"original"}}`)); err != nil {
		t.Fatal("caller changed definitions", err)
	}
}

// Production dispatcher, TLS and disposable PostgreSQL; Blender and identity
// peers are protocol fixtures. Real application ACL tests are separate.
func TestDesktopBlenderTLSOneConnectionScopesAndPinnedCalls(t *testing.T) {
	for _, scope := range []string{desktopconnection.WorkBuddyImageScope, desktopconnection.WorkBuddyVideoScope, desktopconnection.WorkBuddyMediaScope} {
		t.Run(scope, func(t *testing.T) {
			f := newDesktopImageFixtureScope(t, scope)
			original, _ := desktopBlenderFixtureTools(t)
			original = append(original, ToolDefinition{Name: blenderBudget, Description: "Quote", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"tool": map[string]any{"type": "string"}, "arguments": map[string]any{"type": "object"}}}})
			original, digest, dirErr := desktopNamedDefinitions(ServiceRegistration{Domain: "blender", Version: "0.1.20", Tools: original}, "blender", blenderCatalogNames(len(original)))
			if dirErr != nil {
				t.Fatal(dirErr)
			}
			var writes, requests atomic.Int32
			var drift, revoke, protocolError, invalidMedia atomic.Bool
			base, g := desktopPeer(t, f, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("b", 32) || r.Header.Get("X-User-Id") != f.identity.SubjectID || r.Header.Get("X-Organization-Id") != f.identity.OrganizationID || r.Header.Get("X-Request-Id") != f.requestID || r.Header.Get("Cookie") != "" || r.Header.Get("X-Project-Id") != "" {
					t.Error("instance service identity changed")
				}
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/internal/instances" {
					json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "capabilities": map[string]any{"create": true}, "instances": []map[string]any{{"alias": "blenderA", "instance_id": desktopArtifactID(), "name": "Approved instance", "project_id": desktopArtifactID(), "access": "edit", "status": "running", "_resource_binding": map[string]string{"pod": "PRIVATE_BACKEND"}, "endpoint": "PRIVATE_BACKEND"}}})
					return
				}
				if r.URL.Path != "/internal/mcp/blenderA" {
					w.WriteHeader(404)
					json.NewEncoder(w).Encode(map[string]string{"code": "INSTANCE_NOT_FOUND"})
					return
				}
				var rpc struct {
					ID     string `json:"id"`
					Method string `json:"method"`
					Params struct {
						Name      string         `json:"name"`
						Arguments map[string]any `json:"arguments"`
					} `json:"params"`
				}
				decoder := json.NewDecoder(r.Body)
				decoder.UseNumber()
				if decoder.Decode(&rpc) != nil {
					t.Error("request decode")
				}
				var result any
				switch rpc.Method {
				case "initialize":
					result = map[string]any{"serverInfo": map[string]string{"name": "verdantflare-blender-blenderA", "version": "0.1.20"}}
				case "tools/list":
					copy := append([]ToolDefinition(nil), original...)
					if drift.Load() {
						copy[0].Description += " drift"
					}
					result = map[string]any{"tools": copy}
				case "tools/call":
					if rpc.Params.Name == blenderBudget {
						if rpc.Params.Arguments["tool"] != "scene.get" {
							t.Error("wrong target")
						}
						result = map[string]any{"isError": false, "structuredContent": map[string]any{"tool": "scene.get", "estimated_at": "2026-12-26T00:00:00Z", "status": "unknown", "basis": map[string]any{"count": 1, "operation": "scene.get", "instance_alias": "blenderA"}, "items": []any{map[string]any{"source": "blender", "unit": nil, "amount": nil}}, "reason": "No rate", "points": nil}}
						break
					}
					writes.Add(1)
					if rpc.Params.Name == "object.create" && (rpc.Params.Arguments["idempotency_key"] != "original-key" || rpc.Params.Arguments["editing_session_id"] != "original-session" || rpc.Params.Arguments["scene_version"] != json.Number("9007199254740993")) {
						t.Error("original instance request changed")
					}
					if revoke.Load() {
						f.core.mu.Lock()
						f.core.denied = true
						f.core.mu.Unlock()
					}
					result = json.RawMessage(`{"content":[{"type":"text","text":"{\"operation_id\":\"original-operation\",\"state\":\"completed\"}"}],"isError":false}`)
					if invalidMedia.Load() {
						result = json.RawMessage(`{"content":[{"type":"text","text":"{\"error\":{\"data\":{\"bytes\":[0]}}}"}],"isError":true}`)
					}
				default:
					t.Error("unexpected method", rpc.Method)
				}
				id := rpc.ID
				if protocolError.Load() {
					id = "unrelated-request"
				}
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
			})
			video := desktopVideoRegistration(t)
			video.Endpoint = g.services["image"].Endpoint
			g.services["video"] = video
			_, videoDigest, _ := videoDefinitions(video)
			for domain, r := range desktopAudioRegistrations(t, video.Endpoint) {
				g.services[domain] = r
			}
			projectRegistration, projectPin := desktopCompleteProject(t, g.services["project"])
			g.services["project"] = projectRegistration
			policy := base.policy
			policy.Project = projectPin
			d, err := NewDiscoveringDesktopWithBlender(g, f.consumer, base.artifact, policy, base.image.policy, DesktopVideoPolicy{video.Version, videoDigest}, desktopAudioFixturePolicy(t, g.audioSnapshot()), DesktopBlenderPolicy{strings.TrimSuffix(video.Endpoint, "/mcp"), "0.1.20", digest})
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("STUDIO_BLENDER_SERVICE_TOKEN", strings.Repeat("b", 32))
			tools, err := d.Tools(t.Context(), f.resolve)
			want := map[string]int{desktopconnection.WorkBuddyImageScope: 27, desktopconnection.WorkBuddyVideoScope: 27 + 39, desktopconnection.WorkBuddyMediaScope: 27 + 39 + 33 + 11}[scope]
			if err != nil || len(tools) != want {
				t.Fatal("scope directory", len(tools), err)
			}
			call := func(name, raw string) (any, int, error) { return d.Call(t.Context(), f.resolve, name, []byte(raw)) }
			if scope != desktopconnection.WorkBuddyMediaScope {
				if _, _, err = call("blender.instances", `{}`); err == nil || requests.Load() != 0 {
					t.Fatal("earlier profile gained instances")
				}
				return
			}
			quoted, status, err := call("blender.budget", `{"tool":"blender.call","arguments":{"instance_alias":"blenderA","tool_name":"scene.get","arguments":{}}}`)
			if err == nil || status != 404 || quoted != nil || writes.Load() != 0 || requests.Load() != 0 {
				t.Fatal("withdrawn Blender quote reached provider", status, err)
			}
			value, status, err := call("blender.instances", `{}`)
			encoded, _ := json.Marshal(value)
			if err != nil || status != 200 || strings.Contains(string(encoded), "PRIVATE_BACKEND") || strings.Contains(string(encoded), "capabilities") {
				t.Fatal("instance directory projection", status, err)
			}
			if _, status, err = call("blender.tools", `{"instance_alias":"blenderA"}`); err != nil || status != 200 {
				t.Fatal("original directory", status, err)
			}
			raw := `{"instance_alias":"blenderA","tool_name":"object.create","arguments":{"object_id":"ReviewCube","primitive":"cube","scene_version":9007199254740993,"editing_session_id":"original-session","idempotency_key":"original-key"}}`
			if _, status, err = call("blender.call", raw); err != nil || status != 200 || writes.Load() != 1 {
				t.Fatal("original call", status, err)
			}
			invalidMedia.Store(true)
			if value, status, err = call("blender.call", raw); err == nil || status != 502 || value != nil || writes.Load() != 2 {
				t.Fatal("invalid failure returned or replayed", status, err, writes.Load())
			}
			invalidMedia.Store(false)
			before := writes.Load()
			if _, _, err = call("blender.call", strings.Replace(raw, `"primitive":"cube"`, `"primitive":"unknown"`, 1)); err == nil || writes.Load() != before {
				t.Fatal("invalid original parameters dispatched")
			}
			drift.Store(true)
			if _, _, err = call("blender.call", raw); err == nil || writes.Load() != before {
				t.Fatal("schema drift dispatched")
			}
			drift.Store(false)
			if _, _, err = call("blender.call", strings.Replace(raw, "blenderA", "blenderB", 1)); err == nil || writes.Load() != before {
				t.Fatal("unauthorized instance or fallback")
			}
			protocolError.Store(true)
			if _, _, err = call("blender.call", raw); err == nil || writes.Load() != before {
				t.Fatal("unrelated protocol response trusted")
			}
			protocolError.Store(false)
			t.Setenv("STUDIO_BLENDER_SERVICE_TOKEN", "")
			previousRequests := requests.Load()
			if _, _, err = call("blender.call", raw); err == nil || requests.Load() != previousRequests {
				t.Fatal("missing service credential fell back")
			}
			t.Setenv("STUDIO_BLENDER_SERVICE_TOKEN", strings.Repeat("b", 32))
			revoke.Store(true)
			if value, status, err = call("blender.call", raw); err == nil || value != nil || status != 403 || writes.Load() != before+1 {
				t.Fatal("revoked call returned or repeated effect", status, err)
			}
		})
	}
}
