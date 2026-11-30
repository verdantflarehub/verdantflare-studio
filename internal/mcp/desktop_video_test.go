package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// Captured with MCPServer.list_tools from the current real Video source in an
// isolated 5090 directory, with outbound sockets disabled and no inference.
func desktopVideoRegistration(t *testing.T) ServiceRegistration {
	t.Helper()
	raw, err := os.ReadFile("testdata/desktop-video-tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var tools []ToolDefinition
	if json.Unmarshal(raw, &tools) != nil {
		t.Fatal("actual Video tool snapshot")
	}
	return ServiceRegistration{Domain: "video", Version: "0.17.108", Tools: tools}
}

func TestDesktopVideoBoundaryActualSchemasAndAdmission(t *testing.T) {
	r := desktopVideoRegistration(t)
	_, digest, err := videoDefinitions(r)
	if err != nil || len(r.Tools) != 44 || !sort.StringsAreSorted(desktopVideoNames) {
		t.Fatal("actual exact directory", err)
	}
	g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{"video": r}}
	d, err := NewDesktopVideo(g, &desktopconnection.CredentialConsumer{}, DesktopVideoPolicy{r.Version, digest})
	if err != nil || len(d.validators) != 44 {
		t.Fatal("original schemas must compile", err)
	}
	valid := map[string]string{
		"video.capabilities": `{}`, "video.status": `{"task_id":"native-task"}`,
		"video.result":        `{"video_task_id":"native-task","execution_proof_only":true}`,
		"video.generate":      `{"project_id":"project","idempotency_key":"original-key","model":"minimax-h3-ref2va","prompt":"move","duration_seconds":5,"aspect_ratio":"16:9","references":{},"route":"h3-fasth3"}`,
		"video.create":        `{"project_id":"project","idempotency_key":"original-key","prompt":"move","route":"h3-fasth3"}`,
		"video.import_chunk":  `{"project_id":"project","import_id":"original-import","offset":0,"content_base64":"eA==","sha256":"` + strings.Repeat("a", 64) + `"}`,
		"video.import_status": `{"project_id":"project","import_id":"original-import"}`,
	}
	for name, raw := range valid {
		if _, err := d.arguments(name, []byte(raw)); err != nil {
			t.Fatal(name, err)
		}
	}
	for _, name := range []string{"artifact.import", "video.hidden", "video.channel_config", "Video.generate", "video.generate.extra"} {
		if _, err := d.arguments(name, []byte(`{}`)); !errors.Is(err, project.ErrForbidden) {
			t.Fatal("uncompiled tool admitted", name, err)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{"task_id":1}`, `{"task_id":"a","task_id":"b"}`, `{} {}`, `{"task_id":"a","channel_authority":{}}`, `{"task_id":"a","unknown":true}`} {
		if _, err := d.arguments("video.status", []byte(raw)); err == nil {
			t.Fatal("invalid input admitted", raw)
		}
	}
	// Caller-owned discovery maps cannot mutate the compiled schema snapshot.
	r.Tools[0].InputSchema["type"] = "null"
	if _, err := d.arguments("video.cancel", []byte(`{"task_id":"original-task"}`)); err != nil {
		t.Fatal("caller changed compiled definition", err)
	}
	if err := d.current(); err == nil {
		t.Fatal("current registry drift ignored")
	}
}

func TestDesktopVideoBoundaryPinningAndSchemaFailures(t *testing.T) {
	r := desktopVideoRegistration(t)
	_, digest, _ := videoDefinitions(r)
	for i, mutate := range []func(*ServiceRegistration){
		func(r *ServiceRegistration) { r.Version = "0.17.109" },
		func(r *ServiceRegistration) { r.Tools = r.Tools[1:] },
		func(r *ServiceRegistration) { r.Tools = append(r.Tools, r.Tools[0]) },
		func(r *ServiceRegistration) {
			r.Tools[0].InputSchema = map[string]any{"$ref": "https://external.invalid/schema"}
		},
	} {
		r = desktopVideoRegistration(t)
		mutate(&r)
		pin := digest
		if i == 3 {
			_, pin, _ = videoDefinitions(r)
		}
		g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{"video": r}}
		if _, err := NewDesktopVideo(g, &desktopconnection.CredentialConsumer{}, DesktopVideoPolicy{"0.17.108", pin}); err == nil {
			t.Fatal("changed policy accepted")
		}
	}
	r = desktopVideoRegistration(t)
	r.Tools = append(r.Tools, ToolDefinition{Name: "video.hidden", InputSchema: map[string]any{"type": "object"}})
	tools, actual, err := videoDefinitions(r)
	if err != nil || actual != digest || len(tools) != 44 {
		t.Fatal("discovery expanded fixed admission", err)
	}
}

// Actual CredentialConsumer/PostgreSQL and TLS dispatch; Core identity and the
// media peer are explicit protocol fixtures, not Hub/WorkBuddy/GPU acceptance.
func TestDesktopVideoTLSScopedDirectoryAndDispatch(t *testing.T) {
	for _, scope := range []string{desktopconnection.WorkBuddyImageScope, desktopconnection.WorkBuddyVideoScope} {
		t.Run(scope, func(t *testing.T) {
			f := newDesktopImageFixtureScope(t, scope)
			var calls atomic.Int32
			var revoke atomic.Bool
			base, g := desktopPeer(t, f, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("v", 32) || r.Header.Get("X-User-Id") != f.identity.SubjectID || r.Header.Get("X-Organization-Id") != f.identity.OrganizationID || r.Header.Get("X-Request-Id") != f.requestID || r.Header.Get("Cookie") != "" || r.Header.Get("X-Project-Id") != "" {
					t.Error("service identity boundary changed")
				}
				var rpc struct {
					Params struct {
						Name      string         `json:"name"`
						Arguments map[string]any `json:"arguments"`
					} `json:"params"`
					ID any `json:"id"`
				}
				if json.NewDecoder(r.Body).Decode(&rpc) != nil {
					t.Error("invalid peer input")
				}
				var result any = json.RawMessage(`{"content":[{"type":"text","text":"native-result"}],"structuredContent":{"task_id":"original-task","extension":9007199254740993},"isError":false}`)
				if rpc.Params.Name == "video.capabilities" {
					result = json.RawMessage(videoCapabilitiesEnvelope(t, videoCapabilitiesExample(), false, false))
				}
				if rpc.Params.Name == "video.generate" && rpc.Params.Arguments["idempotency_key"] != "original-key" {
					t.Error("original idempotency key lost")
				}
				if revoke.Load() {
					f.core.mu.Lock()
					f.core.denied = true
					f.core.mu.Unlock()
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": result})
			})
			r := desktopVideoRegistration(t)
			r.Endpoint = g.services["image"].Endpoint
			g.services["video"] = r
			_, digest, _ := videoDefinitions(r)
			t.Setenv("STUDIO_VIDEO_TOKEN", strings.Repeat("v", 32))
			d, err := NewDiscoveringDesktopWithVideo(g, f.consumer, base.artifact, base.policy, base.image.policy, DesktopVideoPolicy{r.Version, digest})
			if err != nil {
				t.Fatal(err)
			}
			tools, err := d.Tools(t.Context(), f.resolve)
			want := 27
			if scope == desktopconnection.WorkBuddyVideoScope {
				want += 44
			}
			if err != nil || len(tools) != want {
				t.Fatal("scope directory", len(tools), err)
			}
			if scope == desktopconnection.WorkBuddyImageScope {
				if _, _, err := d.Call(t.Context(), f.resolve, "video.status", []byte(`{"task_id":"original-task"}`)); !errors.Is(err, project.ErrForbidden) || calls.Load() != 0 {
					t.Fatal("B01 gained Video", err)
				}
				return
			}
			value, status, err := d.Call(t.Context(), f.resolve, "video.status", []byte(`{"task_id":"original-task"}`))
			if err != nil || status != 200 || calls.Load() != 1 || !strings.Contains(string(value.(json.RawMessage)), "9007199254740993") {
				t.Fatal("native result changed", status, err)
			}
			value, status, err = d.Call(t.Context(), f.resolve, "video.capabilities", []byte(`{}`))
			if err != nil || status != 200 || strings.Contains(string(imageJSON(t, value)), "PRIVATE_BACKEND_CANARY") {
				t.Fatal("capability projection", status, err)
			}
			value, status, err = d.Call(t.Context(), f.resolve, "video.depth.status", []byte(`{"video_task_id":"original-task"}`))
			if err != nil || status != 200 || !strings.Contains(string(value.(json.RawMessage)), "original-task") {
				t.Fatal("actual multi-segment operation blocked", status, err)
			}
			before := calls.Load()
			if _, _, err = d.Call(t.Context(), f.resolve, "video.status", []byte(`{"task_id":"a","unknown":true}`)); err == nil || calls.Load() != before {
				t.Fatal("invalid arguments dispatched")
			}
			revoke.Store(true)
			value, status, err = d.Call(t.Context(), f.resolve, "video.generate", []byte(`{"project_id":"project","idempotency_key":"original-key","model":"minimax-h3-ref2va","prompt":"move","duration_seconds":5,"aspect_ratio":"16:9","references":{},"route":"h3-fasth3"}`))
			if value != nil || status != 403 || err == nil || calls.Load() != before+1 {
				t.Fatal("revoked response returned or accepted work retried", status, err)
			}
			if _, err = d.Tools(t.Context(), f.resolve); err == nil {
				t.Fatal("revoked directory returned")
			}
		})
	}
}
