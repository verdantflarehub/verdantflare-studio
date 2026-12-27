package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestTelaTextAndQuoteBoundary(t *testing.T) {
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	snapshot := desktopSnapshotFixture()
	snapshot.AccessSources = []snapshotAccessSource{{Kind: "personal", Role: "owner"}}
	checks, calls := 0, 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", p.RequestID)
		switch r.URL.Path {
		case "/internal/v1/project/open":
			checks++
			json.NewEncoder(w).Encode(snapshot)
			return
		case projectBudgetAccessPath:
			checks++
			w.Write([]byte(`{"tool":"project.open","status":"free","estimated_at":"2026-12-27T00:00:00Z","basis":{"operation":"open","count":1,"require_write":true},"items":[],"points":null,"reason":null}`))
			return
		}
		calls++
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer peer.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", peer.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	g := NewGatewayWithClient(nil)
	g.services["tela"] = ServiceRegistration{Domain: "tela", Endpoint: peer.URL, Tools: []ToolDefinition{
		{Name: "tela.render", InputSchema: map[string]any{"properties": map[string]any{"project_id": map[string]any{}, "prompt": map[string]any{}, "first": map[string]any{}}}},
		{Name: "tela.budget"},
	}}
	first := "vfa1_" + desktopArtifactID()
	for _, name := range []string{"tela.render", "tela.budget"} {
		args := func(key, text string) map[string]any {
			input := map[string]any{"project_id": snapshot.ProjectID, "first": first, "mode": "I2VA", key: text}
			if name == "tela.budget" {
				return map[string]any{"tool": "tela.render", "arguments": input}
			}
			return input
		}
		unwrap := func(a map[string]any) error {
			_, _, _, err := UnwrapInvocation(g.ListTools(), map[string]any{"name": name, "arguments": a})
			return err
		}
		if err := unwrap(args("prompt", "Show https://example.org as a caption")); err != nil {
			t.Fatalf("%s single frame: %v", name, err)
		}
		for key, text := range map[string]string{
			"prompt": "frame data:image/png;BASE64,AA==", "revision": "data:audio/wav; base64,AA==",
			"request_id": "https://example.org/file", "version": "file:///clip.mp4",
		} {
			a := args(key, text)
			if unwrap(a) == nil {
				t.Errorf("%s accepted %s in dynamic invocation", name, key)
			}
			if _, code, _ := g.CallVerified(t.Context(), name, a, p, ""); code != 400 {
				t.Errorf("%s direct %s: %d", name, key, code)
			}
			headers := map[string]string{"X-Request-Id": p.RequestID, "X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Project-Id": snapshot.ProjectID}
			if _, code, _ := g.call(t.Context(), name, a, headers); code != 400 {
				t.Errorf("%s proxy %s: %d", name, key, code)
			}
			if _, code, _ := g.CallTool(t.Context(), name, a, nil); code != 403 {
				t.Errorf("%s unverified: %d", name, code)
			}
		}
	}
	if checks != 0 || calls != 0 {
		t.Fatalf("unexpected project checks: %d, upstream requests: %d", checks, calls)
	}
}

func TestTelaGatewayBoundaries(t *testing.T) {
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid := desktopArtifactID()
	id := "tela-20261225000000-0001"
	fixed := "vfa1_" + desktopArtifactID()
	calls := 0
	reply := map[string]any{"task_id": id, "project_id": pid, "status": "succeeded", "artifact_id": fixed, "output_artifact_id": fixed, "output_sha256": strings.Repeat("a", 64), "stage_outputs": map[string]any{"content_base64": "private"}, "download_path": "/private"}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"structuredContent": reply, "content": []any{map[string]any{"type": "image", "data": "private"}}}})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	legacy := map[string]any{"properties": map[string]any{
		"project_id":     map[string]any{"type": "string"},
		"first":          map[string]any{"type": "string", "pattern": "^art_"},
		"content_base64": map[string]any{"type": "string"},
		"prompt":         map[string]any{"type": "object", "properties": map[string]any{"private": true}},
	}}
	g.services["tela"] = ServiceRegistration{Domain: "tela", Endpoint: peer.URL, Tools: []ToolDefinition{{Name: "tela.status"}, {Name: "tela.render", InputSchema: legacy}, {Name: "tela.upload"}}}
	hidden := []string{"video.tela.render", "video.tela.archive", "video.tela.revalidate"}
	var tools []ToolDefinition
	for _, name := range hidden {
		tools = append(tools, ToolDefinition{Name: name})
	}
	g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: peer.URL, Tools: tools}
	if got := g.ListTools(); len(got) != 2 {
		t.Fatal(got)
	}
	catalog, _ := json.Marshal(g.ListTools())
	if strings.Contains(string(catalog), "content_base64") || strings.Contains(string(catalog), "private") || strings.Contains(string(catalog), "^art_") || !strings.Contains(string(catalog), "^vfa1_") {
		t.Fatal(string(catalog))
	}
	if _, _, _, err := UnwrapInvocation(g.ListTools(), map[string]any{"name": "tela.render", "arguments": map[string]any{"project_id": pid, "first": fixed}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range append(hidden, "tela.upload") {
		if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": map[string]any{}}); err == nil {
			t.Fatal("private invocation", name)
		}
		if siteBusinessTool(name) {
			t.Fatal(name)
		}
		if _, code, _ := g.CallVerified(t.Context(), name, nil, p, ""); code != 404 {
			t.Fatal(name, code)
		}
		if _, code, _ := g.CallTool(t.Context(), name, nil, nil); code < 400 {
			t.Fatal(name)
		}
	}
	for _, args := range []map[string]any{{"first": "art_native"}, {"source_2": "http://private"}, {"audio_17": fixed}, {"source": map[string]string{"content_base64": "private"}}, {"prompt": []string{"private"}}, {"content_path": "private"}} {
		args["project_id"] = pid
		if _, _, _, err := UnwrapInvocation(g.ListTools(), map[string]any{"name": "tela.render", "arguments": args}); err == nil {
			t.Fatal("invalid dynamic request", args)
		}
		if _, code, _ := g.CallVerified(t.Context(), "tela.render", args, p, ""); code != 400 {
			t.Fatal(code, args)
		}
	}
	if !validTelaArguments("tela.render", map[string]any{"first": fixed, "last": fixed, "reference_8": fixed, "source_16": fixed, "audio_10": fixed, "mask": fixed}) || calls != 0 {
		t.Fatal("role validation", calls)
	}
	args := map[string]any{"task_id": id, "project_id": pid}
	read := func(want string) {
		t.Helper()
		result, code, err := g.CallVerified(t.Context(), "tela.status", args, p, pid)
		raw, _ := json.Marshal(result)
		if err != nil || code != 200 || strings.Contains(string(raw), "private") || !strings.Contains(string(raw), want) {
			t.Fatal(code, err, string(raw))
		}
	}
	read(fixed)
	reply["artifact_id"] = "art_private"
	read("unavailable")
	reply["project_id"] = desktopArtifactID()
	if _, code, _ := g.CallVerified(t.Context(), "tela.status", args, p, pid); code != 502 {
		t.Fatal("project swap", code)
	}
}
