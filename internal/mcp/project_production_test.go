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

func TestProductionGateway(t *testing.T) {
	const read, apply = "project.production_read", "project.production_apply"
	const fixed = "vfa1_" + shotAttempt
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	g := NewGatewayWithClient(nil)
	tools := []ToolDefinition{}
	for _, name := range []string{read, apply, "project.budget"} {
		tools = append(tools, ToolDefinition{Name: name, InputSchema: map[string]any{"type": "object"}})
	}
	var calls atomic.Int32
	var response atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": response.Load()})
	}))
	defer server.Close()
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: server.URL, Tools: tools}
	args := map[string]any{"project_id": shotProject}
	headers := map[string]string{"X-Project-Id": shotProject, "X-Request-Id": p.RequestID}
	ref := map[string]any{"store_id": shotProject, "artifact_id": shotProject, "version_id": shotAttempt}
	cut := map[string]any{"edit_id": shotAttempt, "file_id": shotProject, "timeline_file_id": shotProject, "content_ref": ref}
	prod := map[string]any{"phase": "cut", "cut": cut, "takes": []any{map[string]any{"content_ref": ref, "take_key": "S01"}}}
	data := map[string]any{"project_id": shotProject, "revision": shotAttempt, "production": prod}
	cut["internal_note"] = "PRIVATE"
	prod["opaque"] = map[string]any{"media": "PRIVATE"}
	set := func(data map[string]any) {
		b, err := json.Marshal(map[string]any{"structuredContent": data, "content": []any{map[string]any{"type": "text", "text": "PRIVATE"}}, "isError": false})
		if err != nil {
			t.Fatal(err)
		}
		response.Store(json.RawMessage(b))
	}
	for _, legacy := range []bool{true, false} {
		if !legacy {
			delete(cut, "content_ref")
			cut["artifact_id"] = fixed
		}
		set(data)
		out, status, err := g.CallVerified(t.Context(), read, args, p, shotProject)
		if err != nil || status != 200 {
			t.Fatal(status, err)
		}
		linked := AddShotLink("https://studio.example.org/mcp", read, args, out)
		raw, _ := json.Marshal(linked)
		s := string(raw)
		if strings.Contains(s, "PRIVATE") || strings.Contains(s, "content_ref") || strings.Count(s, fixed) != 4 || strings.Count(s, "tab=delivery") != 2 {
			t.Fatal("incorrect delivery reply", s)
		}
	}
	cut["content_ref"] = ref
	for _, bad := range []string{"conflict", "partial", "scope"} {
		switch bad {
		case "conflict":
			cut["artifact_id"] = "vfa1_" + shotProject
		case "partial":
			delete(cut, "artifact_id")
			delete(ref, "store_id")
		case "scope":
			ref["store_id"] = shotProject
			data["project_id"] = shotAttempt
		}
		set(data)
		if _, status, _ := g.CallVerified(t.Context(), read, args, p, shotProject); status != 502 {
			t.Fatal(bad, status)
		}
	}
	frame := map[string]any{"artifact_id": fixed, "image_task_id": "imgtask-1", "sha256": strings.Repeat("a", 64)}
	draft := map[string]any{"project_id": shotProject, "action": "draft", "shot": map[string]any{"frame": frame}}
	set(map[string]any{"project_id": shotProject, "revision": shotAttempt, "production": map[string]any{"shot": draft["shot"]}})
	out, status, err := g.CallVerified(t.Context(), apply, draft, p, shotProject)
	raw, _ := json.Marshal(out)
	if status != 200 || err != nil || strings.Count(string(raw), fixed) != 2 {
		t.Fatal("single frame", status, err)
	}
	before := calls.Load()
	for _, key := range []string{"content_ref", "import_id", "image_base64", "chunk_index", "url"} {
		frame[key] = "PRIVATE"
		for name, a := range map[string]map[string]any{apply: draft, "project.budget": {"tool": apply, "arguments": draft}} {
			if _, status, _ := g.CallVerified(t.Context(), name, a, p, shotProject); status != 400 {
				t.Fatal(name, key, status)
			}
			if _, status, _ := g.call(t.Context(), name, a, headers); status != 400 {
				t.Fatal(name, key, status)
			}
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": a}); err != ErrInvalidMediaArguments {
				t.Fatal(name, key, err)
			}
		}
		delete(frame, key)
	}
	if calls.Load() != before {
		t.Fatal("invalid requests reached Project")
	}
}

func TestProductionRehearsalAndErrors(t *testing.T) {
	args := map[string]any{"action": "rehearse", "project_id": shotProject}
	for _, pair := range [][2]string{
		{`{"structuredContent":{"phase":"rehearsal","rehearsal_receipt":"receipt","shot":{"beats":[{"action":"move"}]},"used":[{"role":"editor","source":"guide"}],"prompt_preview":"demo-value","private":"PRIVATE"}}`, "demo-value"},
		{`{"isError":true,"structuredContent":{"code":"REVISION_CONFLICT","message":"PRIVATE","details":{"current_revision_id":"` + shotAttempt + `","debug":"PRIVATE"}}}`, shotAttempt},
	} {
		result, ok := businessMediaReply(json.RawMessage(pair[0]), "project.production_apply", args)
		b, _ := json.Marshal(result)
		if !ok || strings.Contains(string(b), "PRIVATE") || strings.Count(string(b), pair[1]) != 2 {
			t.Fatal("invalid rehearsal or error projection", string(b))
		}
	}
}
