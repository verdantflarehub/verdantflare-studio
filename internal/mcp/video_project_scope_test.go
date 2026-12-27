package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestTelaSiteTools(t *testing.T) {
	if !siteBusinessTool("tela.render") || !siteBusinessTool("tela.status") || !siteBusinessTool("tela.budget") || siteBusinessTool("tela.admin") || siteBusinessTool("tela.render.extra") {
		t.Fatal("unexpected Tela tool visibility")
	}
	if operatorMediaDomain("", "tela", []string{"tela.render", "tela.status"}) != "video" {
		t.Fatal("missing video domain")
	}
}
func TestVideoGenerationProjectScope(t *testing.T) {
	snapshot := desktopSnapshotFixture()
	snapshot.AccessSources = []snapshotAccessSource{{Kind: "personal", Role: "owner"}}
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	g := NewGatewayWithClient(nil)
	projectCalls, videoCalls := 0, 0
	projectStatus := http.StatusOK
	engineProject := ""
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
			switch projectStatus {
			case http.StatusOK:
				json.NewEncoder(w).Encode(snapshot)
			case http.StatusForbidden:
				w.WriteHeader(403)
				json.NewEncoder(w).Encode(map[string]string{"code": "PERMISSION_DENIED", "message": "access denied", "request_id": p.RequestID})
			default:
				w.WriteHeader(projectStatus)
				code := "UNAVAILABLE"
				if projectStatus == http.StatusConflict {
					code = "CONTENT_NOT_READY"
				}
				json.NewEncoder(w).Encode(map[string]string{"code": code, "message": "unavailable", "request_id": p.RequestID})
			}
		case "/mcp":
			videoCalls++
			engineProject = r.Header.Get("X-Project-Id")
			var rpc struct{ Params struct{ Name string } }
			if json.NewDecoder(r.Body).Decode(&rpc) != nil {
				t.Error("missing request")
				return
			}
			var result any = map[string]bool{"ok": true}
			if publicTelaTool(rpc.Params.Name) {
				result = map[string]any{"structuredContent": map[string]string{"task_id": "tela-20261225000000-0001", "project_id": snapshot.ProjectID, "status": "queued"}}
			}
			json.NewEncoder(w).Encode(map[string]any{"id": p.RequestID, "jsonrpc": "2.0", "result": result})
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}))
	defer peer.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", peer.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	submit := []string{"tela.render", "videoh3.generate", "videoh3.regenerate2k", "videoh3.interpolate", "videoh3.depth", "h3charswap.swap", "h3motion.transfer", "videolipsync.sync"}
	reads := []string{"tela.status", "videoh3.status", "h3motion.status", "h3motion.result", "videolipsync.status"}
	register := func(domain string, names ...string) {
		tools := make([]ToolDefinition, 0, len(names))
		for _, name := range names {
			tools = append(tools, ToolDefinition{Name: name})
		}
		g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: peer.URL + "/mcp", Tools: tools}
	}
	register("tela", "tela.render", "tela.status")
	register("videoh3", "videoh3.generate", "videoh3.regenerate2k", "videoh3.interpolate", "videoh3.depth", "videoh3.status")
	register("h3charswap", "h3charswap.swap")
	register("h3motion", "h3motion.transfer", "h3motion.status", "h3motion.result")
	register("videolipsync", "videolipsync.sync", "videolipsync.status")
	args := map[string]any{"project_id": snapshot.ProjectID}

	// Writers reach the engine with the verified project, with or without a header.
	for _, name := range submit {
		for _, header := range []string{"", snapshot.ProjectID} {
			engineProject = ""
			if _, s, e := g.CallVerified(t.Context(), name, args, p, header); s != 200 || e != nil {
				t.Fatalf("%s writer: %d %v", name, s, e)
			}
			if engineProject != snapshot.ProjectID {
				t.Fatalf("%s engine project %q", name, engineProject)
			}
		}
	}
	if projectCalls != 2*len(submit) || videoCalls != 2*len(submit) {
		t.Fatalf("writer calls project=%d video=%d", projectCalls, videoCalls)
	}

	// Reads forward the named project, or no project at all, never the default.
	projectCalls, videoCalls = 0, 0
	for _, name := range reads {
		args := map[string]any{"project_id": snapshot.ProjectID}
		if name == "h3motion.result" {
			args["task_id"] = "t"
		}
		if name == "tela.status" {
			args["task_id"] = "tela-20261225000000-0001"
		}
		engineProject = "unset"
		if _, s, e := g.CallVerified(t.Context(), name, args, p, ""); s != 200 || e != nil || engineProject != snapshot.ProjectID {
			t.Fatalf("%s named read: %d %v %q", name, s, e, engineProject)
		}
		engineProject = "unset"
		taskID := "t"
		if name == "tela.status" {
			taskID = "tela-20261225000000-0001"
		}
		if _, s, e := g.CallVerified(t.Context(), name, map[string]any{"task_id": taskID}, p, ""); s != 200 || e != nil || engineProject != "" {
			t.Fatalf("%s unscoped read: %d %v %q", name, s, e, engineProject)
		}
		if _, s, _ := g.CallVerified(t.Context(), name, args, p, desktopArtifactID()); s != 400 {
			t.Fatalf("%s read conflict: %d", name, s)
		}
	}
	if projectCalls != 0 || videoCalls != 2*len(reads) {
		t.Fatalf("read calls project=%d video=%d", projectCalls, videoCalls)
	}

	// Rejections stop before the engine.
	projectCalls, videoCalls = 0, 0
	for _, name := range submit {
		for status, want := range map[int]int{http.StatusForbidden: 403, http.StatusConflict: 409, http.StatusBadGateway: 503} {
			projectStatus = status
			if _, s, _ := g.CallVerified(t.Context(), name, args, p, ""); s != want {
				t.Fatalf("%s project %d: got %d want %d", name, status, s, want)
			}
		}
		projectStatus = http.StatusOK
		if _, s, _ := g.CallVerified(t.Context(), name, args, p, desktopArtifactID()); s != 400 {
			t.Fatalf("%s conflict: %d", name, s)
		}
		if _, s, _ := g.CallVerified(t.Context(), name, nil, p, ""); s != 400 {
			t.Fatalf("%s missing: %d", name, s)
		}
		if _, s, _ := g.CallTool(t.Context(), name, args, nil); s != 403 {
			t.Fatalf("%s unverified: %d", name, s)
		}
	}
	if videoCalls != 0 {
		t.Fatalf("rejected requests reached the engine: %d", videoCalls)
	}
}
