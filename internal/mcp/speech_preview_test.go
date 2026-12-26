package mcp

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestSpeechPreview(t *testing.T) {
	for _, kind := range []string{"voice", "output"} {
		for _, state := range []string{"ok", "wrongScope", "duplicate", "source", "revoked", "damaged"} {
			t.Run(kind+"/"+state, func(t *testing.T) {
				p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
				pid, run := desktopArtifactID(), desktopArtifactID()
				task, revision, voice, name := "", desktopArtifactID(), "v-"+desktopArtifactID(), ""
				tool := "speech.voices"
				source := project.Source{Kind: "user_import", ProjectID: pid}
				if kind == "output" {
					task, revision, voice, name = desktopArtifactID(), "", "", "original.wav"
					tool = "speech.result"
					source = project.Source{Kind: "task_output", ProjectID: pid, TaskID: task, ServiceID: "speech", RunID: run}
				}
				body := strings.Repeat("a", 50)
				sha := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
				v := project.ContentVersion{SchemaVersion: 2, ContentRef: project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}, OrganizationID: p.OrganizationID, VersionNo: 1, CreatedAt: time.Now(), CreatedBy: p.SubjectID, Size: 50, MIME: "audio/wav", SHA256: sha, Source: source}
				if state == "source" {
					v.Source.RunID = desktopArtifactID()
				}
				fixed := "vfa1_" + v.VersionID
				reads, checks := 0, 0
				peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case "/mcp":
						checks++
						var rpc struct {
							Params struct {
								Name      string
								Arguments map[string]string
							}
						}
						if json.NewDecoder(r.Body).Decode(&rpc) != nil || rpc.Params.Name != tool || rpc.Params.Arguments["project_id"] != pid || rpc.Params.Arguments["task_id"] != task || rpc.Params.Arguments["revision_id"] != revision || r.Header.Get("X-Project-Id") != pid {
							t.Error("wrong selector")
						}
						entry := map[string]any{"artifact_id": fixed, "sha256": sha}
						key := "voices"
						if kind == "voice" {
							entry = map[string]any{"voice_id": voice, "path": "speech/voices/" + voice + "/profile.json", "voice_source": "project_candidate", "compatible": true, "reference": entry}
						} else {
							key = "outputs"
							entry["name"], entry["mime"], entry["size"] = name, v.MIME, v.Size
						}
						items := []any{entry}
						if state == "duplicate" {
							items = append(items, entry)
						}
						d := map[string]any{"project_id": pid, "task_id": task, "runtime_task_id": run, "status": "succeeded", "revision_id": revision, key: items}
						if state == "wrongScope" {
							d["project_id"] = desktopArtifactID()
						}
						json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"isError": state == "revoked" && checks > 1, "structuredContent": d}})
					case "/v2/artifacts/media/resolve":
						json.NewEncoder(w).Encode(v)
					case "/v2/artifacts/" + v.VersionID + "/content":
						reads++
						w.Header().Set("Content-Type", v.MIME)
						if state == "damaged" {
							w.Write([]byte(strings.Repeat("b", 50)))
						} else {
							w.Write([]byte(body))
						}
					default:
						t.Error(r.URL.Path)
					}
				}))
				defer peer.Close()
				g := NewGatewayWithClient(nil)
				g.httpClient = peer.Client()
				g.services["speech"] = ServiceRegistration{Domain: "speech", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: tool}}}
				g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.read"}}}
				t.Setenv("STUDIO_ARTIFACT_URL", peer.URL)
				t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 48))
				t.Setenv("STUDIO_SPEECH_TOKEN", strings.Repeat("s", 48))
				data, mime, err := g.SpeechPreview(t.Context(), p, pid, task, revision, voice, name, fixed, sha)
				if state == "ok" {
					if err != nil || string(data) != body || mime != v.MIME || reads != 1 || checks != 2 {
						t.Fatal(err, reads, checks)
					}
				} else if err == nil || data != nil || mime != "" || ((state == "revoked" || state == "damaged") != (reads == 1)) {
					t.Fatal(err, reads, checks)
				}
			})
		}
	}
}
