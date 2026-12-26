package mcp

import (
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const singleFrameInput = `{"project_id":"019ac000-1111-7000-8000-000000000004","prompt":"move","route":"jimeng","model":"seedance_2_6","mode":"first_last_frame_to_video","duration_seconds":8,"aspect_ratio":"16:9","references":{"images":[{"purpose":"first_frame","artifact_id":"vfa1_019b1234-4321-7123-8123-123456789abc"}]}}`

func TestVideoMigrationPins(t *testing.T) {
	old := desktopVideoRegistration(t)
	_, oldHash, _ := videoDefinitions(old)
	r := old
	r.Tools = nil
	for _, tool := range old.Tools {
		if !legacyVideoImport(tool.Name) {
			r.Tools = append(r.Tools, tool)
		}
	}
	checkCurrentVideo(t, r)
	mixed := r
	mixed.Tools = append(mixed.Tools, ToolDefinition{Name: "video.import_chunk", InputSchema: map[string]any{}})
	if _, _, err := videoDefinitions(mixed); err == nil {
		t.Fatal("partial import directory")
	}
	g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{"video": r}}
	if _, err := NewDesktopVideo(g, &desktopconnection.CredentialConsumer{}, DesktopVideoPolicy{r.Version, oldHash}); err == nil {
		t.Fatal("silent pin change")
	}
	r.Tools = r.Tools[1:]
	if _, _, err := videoDefinitions(r); err == nil {
		t.Fatal("missing operation")
	}
}

func checkCurrentVideo(t *testing.T, r ServiceRegistration) {
	t.Helper()
	_, digest, err := videoDefinitions(r)
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{"video": r}}
	d, err := NewDesktopVideo(g, &desktopconnection.CredentialConsumer{}, DesktopVideoPolicy{r.Version, digest})
	if err != nil || len(d.validators) != 39 {
		t.Fatal("current directory", err)
	}
	if _, err = d.arguments("video.preflight", []byte(singleFrameInput)); err != nil {
		t.Fatal("single frame", err)
	}
}

func TestVideoMediaBoundaries(t *testing.T) {
	hits := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write([]byte(`{"jsonrpc":"2.0","result":{"structuredContent":{"tasks":[{"task_id":"one","content_ref":"private","media":{"download_url":"private","size":9007199254740993},"artifact_id":"art_private"}]},"content":[{"type":"text","text":"private"}]}}`))
	}))
	defer s.Close()
	g := NewGatewayWithClient(nil)
	r := desktopVideoRegistration(t)
	r.Endpoint = s.URL
	r.Tools = append(r.Tools, ToolDefinition{Name: "artifact.import"})
	g.services["video"] = r
	tools := g.ListTools()
	if natureAvailable(tools) {
		t.Fatal("legacy handoff advertised")
	}
	for _, tool := range tools {
		if legacyVideoImport(tool.Name) || tool.Name == "artifact.import" {
			t.Fatal(tool.Name)
		}
	}
	for name, args := range map[string]map[string]any{
		"video.import": {}, "video.import_status": {}, "video.import_chunk": {}, "video.import_commit": {}, "video.import_prepare": {},
		"video.result": {"original": false}, "video.generate": {"references": map[string]any{"images": []any{map[string]any{"artifact_id": "art_old"}}}},
		"video.create": {"workflow_params": map[string]any{"content_base64": "private"}}, "video.preflight": {"source_url": "private"},
	} {
		if _, _, err := g.call(t.Context(), name, args, nil); err == nil {
			t.Fatal(name)
		}
		if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args}); err == nil {
			t.Fatal("dynamic", name)
		}
	}
	if hits != 0 {
		t.Fatal("invalid request forwarded")
	}
	out, _, err := g.call(t.Context(), "video.list", map[string]any{}, nil)
	raw, _ := json.Marshal(out)
	if err != nil || hits != 1 || strings.Contains(string(raw), "private") || strings.Count(string(raw), "9007199254740993") != 2 {
		t.Fatal(string(raw), err)
	}
}
