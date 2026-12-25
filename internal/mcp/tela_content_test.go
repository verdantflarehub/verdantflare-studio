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

func TestTelaContentProof(t *testing.T) {
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid, task := desktopArtifactID(), "tela-20261225000000-0001"
	v := project.ContentVersion{SchemaVersion: 2, ContentRef: project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}, OrganizationID: p.OrganizationID, VersionNo: 1, CreatedAt: time.Now(), CreatedBy: p.SubjectID, Size: 5, MIME: "image/png", SHA256: strings.Repeat("a", 64), Source: project.Source{Kind: "user_import", ProjectID: pid}}
	fixed := "vfa1_" + v.VersionID
	a := project.Access{ProjectID: pid, RevisionID: desktopArtifactID()}
	calls, reads := 0, 0
	denied := false
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Organization-Id") != p.OrganizationID || r.URL.Path != "/internal/v1/project/authorize_content" && r.Header.Get("X-Project-Id") != pid || r.Header.Get("X-User-Id") != p.SubjectID {
			t.Error("wrong identity")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mcp":
			data := map[string]any{"task_id": task, "project_id": pid, "status": "running", "fixed_inputs": map[string]string{"first": fixed}}
			if denied {
				delete(data, "fixed_inputs")
			}
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"structuredContent": data}})
		case "/v2/artifacts/media/resolve":
			calls++
			json.NewEncoder(w).Encode(v)
		case "/internal/v1/project/authorize_content":
			var prm project.Permission
			if json.NewDecoder(r.Body).Decode(&prm) != nil || prm.Access == nil || *prm.Access != a || prm.Version == nil || prm.Version.ContentRef != v.ContentRef {
				w.WriteHeader(403)
				return
			}
			w.Header().Set("X-Request-Id", p.RequestID)

			reads++
			json.NewEncoder(w).Encode(map[string]bool{"allowed": true})
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	g.httpClient = peer.Client()
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "project.open"}}}
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", peer.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	g.services["tela"] = ServiceRegistration{Domain: "tela", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "tela.status"}}}
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.read"}}}
	t.Setenv("STUDIO_ARTIFACT_URL", peer.URL)
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("s", 48))
	for _, role := range []string{"last", "output"} {
		if _, _, status, _ := g.TelaMedia(t.Context(), p, a, task, role, fixed); status != 403 || calls != 0 {
			t.Fatal("wrong role", status)
		}
	}
	if _, _, status, _ := g.TelaMedia(t.Context(), p, a, task, "first", "vfa1_"+desktopArtifactID()); status != 403 || calls != 0 {
		t.Fatal("wrong id")
	}
	_, rev, status, err := g.TelaMedia(t.Context(), p, a, task, "first", fixed)
	if status != 200 || err != nil || calls != 1 || reads != 1 {
		t.Fatal(status, err, calls, reads)
	}
	if rev != a.RevisionID {
		t.Fatal("revision")
	}
	denied = true
	if _, _, status, _ := g.TelaMedia(t.Context(), p, a, task, "first", fixed); status != 403 || calls != 1 || reads != 1 {
		t.Fatal("revoked", status)
	}
}
