package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestCreationSpaceGateway(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	g := NewGatewayWithClient(nil)
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	const name = "project.creation_space"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID ||
			len(r.Header.Values("X-Project-Id")) != 0 || r.Header.Get("X-VF-Group-Admin") != "" {
			t.Error("invalid workspace identity")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]string{"state": "absent"}})
	}))
	defer s.Close()
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: s.URL, Tools: []ToolDefinition{{Name: name, InputSchema: map[string]any{"type": "object"}}}}
	for _, action := range []string{"lookup", "ensure", "register_audio"} {
		args := map[string]any{"action": action}
		if action == "register_audio" {
			audio := map[string]any{"kind": "voice", "engine": "indextts2", "label": "test", "model_manifest_sha256": strings.Repeat("1", 64), "commit_id": id(), "expected_revision_id": id(), "sha256": strings.Repeat("a", 64), "artifact_id": "vfa1_" + id()}
			args["audio"] = audio
			for _, key := range []string{"content_ref", "url", "bytes", "project_id"} {
				audio[key] = "invalid"
				if _, status, _ := g.CallVerified(t.Context(), name, args, p, ""); status != 400 {
					t.Fatal("unexpected registration field", key)
				}
				delete(audio, key)
			}
		}
		if _, status, err := g.CallVerified(t.Context(), name, args, p, ""); status != 200 || err != nil {
			t.Fatalf("verified space request: %d %v", status, err)
		}
		if _, status, _ := g.CallVerified(t.Context(), name, args, p, id()); status != 400 {
			t.Fatal("unexpected project header accepted")
		}
		args["user_id"] = id()
		if _, status, _ := g.CallVerified(t.Context(), name, args, p, ""); status != 400 {
			t.Fatal("caller-supplied owner accepted")
		}
	}
}

func TestMediaReceiptProjectScope(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	pid, other, fixed := id(), id(), "vfa1_"+id()
	task := "imgtask-0123456789abcdef"
	slot := map[string]any{"artifact_id": fixed, "sha256": strings.Repeat("a", 64), "size_bytes": 5, "media_type": "image/png", "index": 0}
	image := map[string]any{"task_id": task, "project_id": pid, "status": "completed", "received_count": 1, "outputs": []any{slot}}
	for k, v := range slot {
		image[k] = v
	}
	music := map[string]any{"task_id": task, "project_id": pid, "status": "completed", "delivery_status": "completed", "operation": "music.generate"}
	for _, tc := range []struct {
		name       string
		args, data map[string]any
	}{
		{"image.result", map[string]any{"task_id": task}, image},
		{"image.import", map[string]any{"project_id": pid, "artifact_id": fixed, "purpose": "source"}, map[string]any{"project_id": pid, "status": "completed", "artifact_id": fixed, "purpose": "source"}},
		{"music.result", map[string]any{"task_id": task}, music},
		{"music.status", map[string]any{"task_id": task}, music},
		{"music.list", map[string]any{"project_id": pid}, map[string]any{"tasks": []any{music}, "total": 1}},
		{"music.list", map[string]any{}, map[string]any{"tasks": []any{music}, "total": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			domain, _, _ := strings.Cut(tc.name, ".")
			t.Setenv("STUDIO_"+strings.ToUpper(domain)+"_TOKEN", "test-service")
			var calls atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("X-Project-Id") == "prj_studio_default" {
					t.Error("unexpected synthetic project")
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"structuredContent": tc.data}})
			}))
			defer peer.Close()
			g := NewGatewayWithClient(nil)
			reg := ServiceRegistration{Domain: domain, Tools: []ToolDefinition{{Name: tc.name}}}
			if domain == "image" {
				reg = fixedImageRegistration(t)
			}
			reg.Endpoint = peer.URL + "/mcp"
			g.services[domain] = reg
			for _, header := range []string{"", pid, other} {
				before := calls.Load()
				_, status, err := g.CallVerified(t.Context(), tc.name, tc.args, p, header)
				if header == other {
					if err == nil || tc.args["project_id"] != nil && (status != 400 || calls.Load() != before) {
						t.Errorf("project mismatch: %d", status)
					}
				} else if err != nil || status != 200 {
					t.Errorf("valid receipt: %d %v", status, err)
				}
			}
		})
	}
}

func TestPersonalMediaRouting(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	pid := id()
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID ||
			r.Header.Get("X-Request-Id") != p.RequestID || r.Header.Get("Authorization") != "Bearer test-service" {
			t.Error("missing verified caller or service credential")
		}
		var request struct {
			Params struct{ Arguments map[string]any }
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("invalid forwarded request")
		}
		args := request.Params.Arguments
		if args["scope"] == "personal" {
			if len(r.Header.Values("X-Project-Id")) != 0 || args["project_id"] != nil {
				t.Error("personal call carried a project")
			}
		} else {
			want := "prj_studio_default"
			if args["video_task_id"] != nil || args["task_id"] != nil {
				want = ""
			}
			if args["project_id"] == pid {
				want = pid
			}
			if r.Header.Get("X-Project-Id") != want {
				t.Error("legacy project changed")
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"isError": false, "structuredContent": map[string]any{"status": "running"}}})
	}))
	defer s.Close()
	for _, name := range []string{"image.create", "video.preflight", "video.generate", "image.status", "video.status", "video.result"} {
		t.Run(name, func(t *testing.T) {
			domain, _, _ := strings.Cut(name, ".")
			tokenEnv := "STUDIO_" + strings.ToUpper(domain) + "_TOKEN"
			t.Setenv(tokenEnv, "test-service")
			g := NewGatewayWithClient(nil)
			schema := map[string]any{"type": "object", "properties": map[string]any{
				"scope":           map[string]any{"type": "string", "enum": []any{"personal"}},
				"idempotency_key": map[string]any{"type": "string"},
			}}
			g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: s.URL, Tools: []ToolDefinition{{Name: name, InputSchema: schema}}}
			check := func(args map[string]any, header string, want int) {
				t.Helper()
				before := calls.Load()
				_, status, err := g.CallVerified(t.Context(), name, args, p, header)
				if status != want || (err == nil) != (want == 200) {
					t.Fatalf("got %d %v, want %d", status, err, want)
				}
				if want == 200 {
					before++
				}
				if calls.Load() != before {
					t.Fatal("unexpected downstream call count")
				}
			}
			personal := map[string]any{"scope": "personal"}
			if name == "image.create" || name == "video.generate" || strings.HasSuffix(name, ".status") {
				check(personal, "", 400)
				check(map[string]any{"scope": "personal", "idempotency_key": "  "}, "", 400)
				personal["idempotency_key"] = id()
			}
			if strings.HasSuffix(name, ".status") {
				check(map[string]any{"scope": "personal", "task_id": id()}, "", 200)
				check(map[string]any{"scope": "personal", "task_id": id(), "idempotency_key": id()}, "", 400)
			}
			check(personal, "", 200)
			check(personal, pid, 400)
			for _, k := range []string{"project_id", "user_id", "subject_id", "organization_id", "owner_id"} {
				personal[k] = ""
				check(personal, "", 400)
				delete(personal, k)
			}
			for _, bad := range []any{nil, "", "project", " personal", []any{"personal"}} {
				check(map[string]any{"scope": bad}, "", 400)
			}
			if _, status, _ := g.CallTool(t.Context(), name, personal, nil); status != 403 {
				t.Fatal("unverified scope was accepted")
			}
			t.Setenv(tokenEnv, "")
			t.Setenv(strings.ToUpper(domain)+"_MCP_BEARER_TOKEN", "")
			t.Setenv("INTERNAL_SERVICE_TOKEN", "")
			check(personal, "", 503)
			t.Setenv(tokenEnv, "test-service")
			schema["required"] = []any{"project_id"}
			check(personal, "", 409)
			delete(schema, "required")
			if _, keyed := personal["idempotency_key"]; keyed {
				delete(schema["properties"].(map[string]any), "idempotency_key")
				check(personal, "", 409)
			}
			delete(schema, "properties")
			check(personal, "", 409)
			check(map[string]any{"project_id": pid}, pid, 200)
			check(map[string]any{}, "", 200)
			if name == "image.status" {
				check(map[string]any{"task_id": id()}, "", 200)
			}
			if name == "video.status" || name == "image.status" {
				check(map[string]any{"project_id": pid, "idempotency_key": "recover"}, "", 200)
				check(map[string]any{"project_id": pid, "idempotency_key": "recover"}, id(), 400)
			}
			if name == "video.status" || name == "video.result" {
				check(map[string]any{"video_task_id": id()}, "", 200)
				check(map[string]any{"video_task_id": id(), "project_id": pid}, "", 200)
				check(map[string]any{"video_task_id": id(), "project_id": pid}, id(), 400)
			}
		})
	}
}
