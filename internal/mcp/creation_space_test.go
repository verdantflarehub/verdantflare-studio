package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestCreationSpaceMediaBoundary(t *testing.T) {
	worldMediaTestEnv(t)
	const name = "project.creation_space"
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid := desktopArtifactID()
	var calls atomic.Int32
	var reply atomic.Value
	set := func(status int, data map[string]any) {
		reply.Store(func(w http.ResponseWriter) {
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"structuredContent": data, "isError": status >= 400, "content": []any{map[string]any{"type": "text", "text": "private"}}}})
		})
	}
	set(200, map[string]any{"state": "ready", "project_id": pid})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		reply.Load().(func(http.ResponseWriter))(w)
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	tools := []ToolDefinition{{Name: name, InputSchema: map[string]any{"type": "object"}}}
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: peer.URL, Tools: tools}
	headers := map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}
	audio := map[string]any{"kind": "emotion", "artifact_id": "vfa1_" + desktopArtifactID(), "commit_id": desktopArtifactID(), "expected_revision_id": desktopArtifactID(), "sha256": strings.Repeat("a", 64)}
	args := map[string]any{"action": "register_audio", "audio": audio}
	unwrap := func() error {
		_, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args})
		return err
	}
	if unwrap() != nil {
		t.Fatal("valid audio hidden")
	}
	for _, key := range []string{"content_ref", "input_stream", "output_stream", "chunk_index", "download_url", "bytes", "return_file"} {
		audio[key] = []any{1, 2}
		if unwrap() == nil {
			t.Errorf("dynamic accepted %s", key)
		}
		if _, status, _ := g.CallVerified(t.Context(), name, args, p, ""); status != 400 {
			t.Errorf("verified %s: %d", key, status)
		}
		if _, status, _ := g.call(t.Context(), name, args, headers); status != 400 {
			t.Errorf("proxy %s: %d", key, status)
		}
		delete(audio, key)
		unsafe := ToolDefinition{Name: name, InputSchema: map[string]any{"properties": map[string]any{"audio": map[string]any{"properties": map[string]any{key: map[string]any{"type": "string"}}}}}}
		if fixedBusinessDefinition(unsafe) {
			t.Errorf("directory accepted %s", key)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("invalid forwarded: %d", calls.Load())
	}
	check := func(want int, contains string) {
		t.Helper()
		before := calls.Load()
		result, status, err := g.CallVerified(t.Context(), name, args, p, "")
		raw, _ := json.Marshal(result)
		if status != want || calls.Load() != before+1 || strings.Contains(string(raw), "private") || !strings.Contains(string(raw), contains) || want == 502 && err == nil {
			t.Errorf("want %d got %d err=%v calls=%d result=%s", want, status, err, calls.Load()-before, raw)
		}
	}
	check(200, pid)
	set(200, map[string]any{"state": "ready", "project_id": pid, "audio": map[string]any{"bytes": []any{1, 2}}})
	check(502, "")
	set(200, map[string]any{"state": "ready"})
	check(502, "")
	set(409, map[string]any{"code": "REVISION_CONFLICT", "message": "Project request failed", "request_id": p.RequestID, "details": map[string]any{"current_revision_id": pid}})
	check(409, pid)
	set(409, map[string]any{"code": "REVISION_CONFLICT", "message": "Project request failed", "request_id": p.RequestID, "details": map[string]any{"download_url": "private"}})
	check(502, "")
}

func TestCreationSpaceVersionAndLabel(t *testing.T) {
	const name = "project.creation_space"
	audio := map[string]any{"kind": "voice", "engine": "cosyvoice3", "label": strings.Repeat("声", 64), "model_manifest_sha256": strings.Repeat("1", 64), "artifact_id": "vfa1_" + desktopArtifactID(), "commit_id": desktopArtifactID(), "expected_revision_id": desktopArtifactID(), "sha256": strings.Repeat("a", 64)}
	args := map[string]any{"action": "register_audio", "audio": audio}
	if !validCreationSpaceArguments(name, args, "") || validCreationSpaceArguments(name, args, desktopArtifactID()) {
		t.Fatal("voice scope")
	}
	for _, label := range []string{"data:audio/wav;base64,AAAA", strings.Repeat("声", 65), " "} {
		audio["label"] = label
		if validCreationSpaceArguments(name, args, "") {
			t.Fatal("invalid label")
		}
	}
	audio["label"] = "voice"
	audio["artifact_id"] = desktopArtifactID()
	if validCreationSpaceArguments(name, args, "") {
		t.Fatal("legacy ID")
	}
}

func TestProjectMediaDirectory(t *testing.T) {
	for _, name := range []string{"project.creation_space", "project.production_apply", "project.production_read"} {
		for _, field := range []string{"input_stream", "output_stream", "audio_bytes", "download_url", "chunk_index", "content_ref", "return_file"} {
			tool := ToolDefinition{Name: name, InputSchema: map[string]any{"allOf": []any{map[string]any{"required": []any{field}}}}}
			g := NewGatewayWithClient(nil)
			g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: "http://127.0.0.1", Tools: []ToolDefinition{tool}}
			if len(g.ListTools()) != 0 {
				t.Errorf("%s exposed %s", name, field)
			}
			if _, _, _, err := UnwrapInvocation([]ToolDefinition{tool}, map[string]any{"name": name, "arguments": map[string]any{"action": "lookup"}}); err == nil {
				t.Errorf("%s accepted %s", name, field)
			}
		}
	}
}
