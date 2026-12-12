package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestVideoGenerationProjectScope(t *testing.T) {
	snapshot := desktopSnapshotFixture()
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	g := NewGatewayWithClient(nil)
	const name = "videoh3.generate"
	projectCalls, videoCalls := 0, 0
	denied := false
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID {
			t.Error("lost verified identity")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", p.RequestID)
		switch r.URL.Path {
		case "/internal/v1/project/open":
			projectCalls++
			var q struct {
				ProjectID    string `json:"project_id"`
				RequireWrite bool   `json:"require_write"`
			}
			if json.NewDecoder(r.Body).Decode(&q) != nil || q.ProjectID != snapshot.ProjectID || !q.RequireWrite {
				t.Error("wrong membership check")
			}
			if denied {
				w.WriteHeader(403)
				json.NewEncoder(w).Encode(map[string]string{"code": "PERMISSION_DENIED", "message": "access denied", "request_id": p.RequestID})
				return
			}
			json.NewEncoder(w).Encode(snapshot)
		case "/mcp":
			videoCalls++
			if r.Header.Get("X-Project-Id") != snapshot.ProjectID {
				t.Error("wrong engine project")
			}
			json.NewEncoder(w).Encode(map[string]any{"id": p.RequestID, "jsonrpc": "2.0", "result": map[string]bool{"ok": true}})
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}))
	defer peer.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", peer.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	g.services["videoh3"] = ServiceRegistration{Domain: "videoh3", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: name}}}
	args := map[string]any{"project_id": snapshot.ProjectID}
	for _, header := range []string{"", snapshot.ProjectID} {
		if _, s, e := g.CallVerified(t.Context(), name, args, p, header); s != 200 || e != nil {
			t.Fatalf("writer: %d %v", s, e)
		}
	}
	denied = true
	if _, s, _ := g.CallVerified(t.Context(), name, args, p, ""); s != 403 {
		t.Fatalf("revoked: %d", s)
	}
	if _, s, _ := g.CallVerified(t.Context(), name, args, p, desktopArtifactID()); s != 400 {
		t.Fatalf("conflict: %d", s)
	}
	if _, s, _ := g.CallVerified(t.Context(), name, nil, p, ""); s != 400 {
		t.Fatalf("missing: %d", s)
	}
	if _, s, _ := g.CallTool(t.Context(), name, args, nil); s != 403 {
		t.Fatalf("unverified: %d", s)
	}
	if projectCalls != 3 || videoCalls != 2 {
		t.Fatalf("calls project=%d video=%d", projectCalls, videoCalls)
	}
}
