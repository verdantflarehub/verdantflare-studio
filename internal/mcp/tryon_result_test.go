package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestTryonAuxiliaryResults(t *testing.T) {
	task := desktopArtifactID()
	check := func(name string, d, args map[string]any, want bool, keep string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"isError": false, "structuredContent": d, "content": "private", "url": "private"})
		result, ok := tryonReply(raw, name, args, "")
		data, _ := json.Marshal(result)
		if ok != want || strings.Contains(string(data), "private/") || strings.Contains(string(data), "\"private\"") || !strings.Contains(string(data), keep) {
			t.Fatalf("%s: accepted=%v", name, ok)
		}
	}
	cap := map[string]any{"default_engine": "google", "prompt_version": "tryon-3", "max_count": 4, "public_transport_ready": true, "seed_control": false,
		"engines": map[string]any{"google": map[string]any{"available": true, "models": []string{"gemini"}, "token": "private"},
			"openai": map[string]any{"available": false, "models": []string{}}, "face_lock": true, "tryon_private_photo": true, "path": "private"}}
	check("tryon.capabilities", cap, nil, true, "tryon_private_photo")
	cap["prompt_version"] = "private/path"
	check("tryon.capabilities", cap, nil, false, "")
	revoke := map[string]any{"task_id": task, "reuse_revoked": true, "physical_deletion": "pending", "error": map[string]any{"code": "CLEANUP_PENDING", "message": "private"}, "upload": "private"}
	args := map[string]any{"task_id": task}
	check("tryon.delete_upload", revoke, args, true, "CLEANUP_PENDING")
	revoke["physical_deletion"] = "deleted"
	revoke["error"] = nil
	check("tryon.delete_upload", revoke, args, true, "deleted")
	revoke["task_id"] = desktopArtifactID()
	check("tryon.delete_upload", revoke, args, false, "")
	quote := map[string]any{"tool": "tryon.create", "estimated_at": "2026-12-27T09:00:00Z", "status": "partial", "reason": "private", "points": nil,
		"items": []any{map[string]any{"source": "google", "amount": "0.110000", "unit": "USD", "url": "private"}, map[string]any{"source": "facefusion", "amount": nil, "unit": nil}},
		"basis": map[string]any{"engine": "google", "count": 2, "face_lock": true, "facefusion_count": 2, "photo": "private"}}
	args = map[string]any{"tool": "tryon.create", "arguments": map[string]any{"count": 2, "face_lock": true}}
	check("tryon.budget", quote, args, true, "0.110000")
	check("tryon.budget", quote, map[string]any{"tool": "tryon.create", "arguments": map[string]any{"count": 1, "face_lock": true}}, false, "")
	quote["status"] = "free"
	check("tryon.budget", quote, args, false, "")
	quote["items"] = []any{}
	check("tryon.budget", quote, args, false, "")
	quote["tool"] = "tryon.retry"
	quote["basis"] = map[string]any{"count": 1, "index": 0, "engine": "google", "face_lock": true, "facefusion_count": 0}
	args = map[string]any{"tool": "tryon.retry", "arguments": map[string]any{"index": 0}}
	check("tryon.budget", quote, args, true, "free")
	quote["basis"].(map[string]any)["index"] = 1
	check("tryon.budget", quote, args, false, "")
}

func TestTryonInvalidTransportNeverReturnsTask(t *testing.T) {
	const name = "tryon.get"
	p := project.Principal{RequestID: desktopArtifactID(), SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID()}
	t.Setenv("STUDIO_TRYON_TOKEN", "internal")
	for _, status := range []int{200, 201, 403} {
		peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := p.RequestID
			if status == 200 {
				id = desktopArtifactID()
			}
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]any{"id": id, "jsonrpc": "2.0", "result": map[string]any{"isError": false, "structuredContent": map[string]any{"input": "private"}}})
		}))
		g := NewGatewayWithClient(nil)
		g.services["tryon"] = ServiceRegistration{Domain: "tryon", Endpoint: peer.URL, Tools: []ToolDefinition{{Name: name}}}
		result, code, err := g.CallVerified(t.Context(), name, map[string]any{"task_id": desktopArtifactID()}, p, "")
		peer.Close()
		if result != nil || code != 502 || err == nil {
			t.Fatal(status, code, err)
		}
	}
}
