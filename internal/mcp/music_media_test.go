package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestMusicTaskMedia(t *testing.T) {
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid, task := desktopArtifactID(), "task_0123456789ab"
	v := project.ContentVersion{SchemaVersion: 2, ContentRef: project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}, OrganizationID: p.OrganizationID, VersionNo: 1, CreatedAt: time.Now(), CreatedBy: p.SubjectID, Size: 5, MIME: "audio/wav", SHA256: strings.Repeat("a", 64), Source: project.Source{Kind: "task_output", ServiceID: "music", RunID: task, ProjectID: pid}}
	fixed := "vfa1_" + v.VersionID
	reads := 0
	hidden := false
	hideOnDownload := false
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Organization-Id") != p.OrganizationID || r.Header.Get("X-User-Id") != p.SubjectID {
			t.Error("principal")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mcp":
			if r.Header.Get("X-Project-Id") != pid {
				t.Error("project")
			}
			tracks := []musicTrack{{ID: fixed, MIME: v.MIME, SHA: v.SHA256, Size: v.Size}}
			if hidden {
				tracks = nil
			}
			data := map[string]any{"task_id": task, "status": "completed", "delivery_status": "completed", "project_id": pid, "artifacts": tracks}
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"structuredContent": data}})
		case "/v2/artifacts/media/resolve":
			if r.Header.Get("X-Project-Id") != pid {
				t.Error("scope")
			}
			json.NewEncoder(w).Encode(v)
		case "/v2/artifacts/" + v.VersionID + "/content":
			if r.URL.Query().Get("store_id") != v.StoreID || r.URL.Query().Get("artifact_id") != v.ArtifactID {
				t.Error("unexpected reference")
			}
			reads++
			if hideOnDownload {
				hidden = true
			}
			w.Header().Set("Content-Type", v.MIME)
			w.Write([]byte("audio"))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	g.httpClient = peer.Client()
	g.services["music"] = ServiceRegistration{Domain: "music", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "music.result"}}}
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.read"}}}
	t.Setenv("STUDIO_ARTIFACT_URL", peer.URL)
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("s", 48))
	t.Setenv("STUDIO_MUSIC_TOKEN", strings.Repeat("m", 48))
	current, status, err := g.MusicMedia(t.Context(), p, pid, task, fixed)
	if err != nil || status != 200 || current.ContentRef != v.ContentRef {
		t.Fatal(status, err)
	}
	if _, status, _ := g.MusicMedia(t.Context(), p, pid, task, "vfa1_"+desktopArtifactID()); status != 403 {
		t.Fatal("wrong version", status)
	}
	// The exact authorized task receipt can be read by another organization
	// member. An old handle cannot follow a change of the stored author.
	v.CreatedBy = desktopArtifactID()
	if _, status, _ := g.DownloadMusicMedia(t.Context(), p, pid, task, current); status != 403 || reads != 0 {
		t.Fatal("changed author", status)
	}
	current, status, err = g.MusicMedia(t.Context(), p, pid, task, fixed)
	if err != nil || status != 200 || current.CreatedBy != v.CreatedBy {
		t.Fatal("peer receipt", status, err)
	}
	resp, status, err := g.DownloadMusicMedia(t.Context(), p, pid, task, current)
	if err != nil || status != 200 || reads != 1 {
		t.Fatal(status, err, reads)
	}
	resp.Body.Close()
	v.Source.RunID = "task_abcdef012345"
	if _, status, _ := g.DownloadMusicMedia(t.Context(), p, pid, task, current); status != 403 || reads != 1 {
		t.Fatal("wrong source", status)
	}
	v.Source.RunID = task
	hidden = true
	if _, status, _ := g.DownloadMusicMedia(t.Context(), p, pid, task, current); status != 403 || reads != 1 {
		t.Fatal("revoked", status)
	}
	hidden, hideOnDownload = false, true
	if resp, status, err := g.DownloadMusicMedia(t.Context(), p, pid, task, current); resp != nil || status != 403 || err == nil || reads != 2 {
		t.Fatal("track hidden while opening the stream", status, reads)
	}
}
