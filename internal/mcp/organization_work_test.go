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

func TestOrganizationWork(t *testing.T) {
	for _, app := range []string{"image", "speech"} {
		states := []string{"ok", "denied", "revoked", "wrong-output", "wrong-source", "other-org", "duplicate", "private"}
		if app == "image" {
			states = append(states, "wrong-slot", "task-instead-of-order", "missing-worker")
		}
		for _, state := range states {
			t.Run(app+"/"+state, func(t *testing.T) {
				viewer := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
				pid, task, run, mime := desktopArtifactID(), "imgtask-0123456789abcdef", "order", "image/png"
				if app == "speech" {
					task, run, mime = desktopArtifactID(), desktopArtifactID(), "audio/wav"
				}
				body := strings.Repeat("a", 50)
				sha := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
				ref := project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}
				v := project.ContentVersion{SchemaVersion: 2, VersionNo: 1, CreatedAt: time.Now(), CreatedBy: desktopArtifactID(), OrganizationID: viewer.OrganizationID, ContentRef: ref, SHA256: sha, Size: 50, MIME: mime,
					Source: project.Source{Kind: "task_output", ProjectID: pid, ServiceID: app, RunID: run, TaskID: desktopArtifactID()}}
				if app == "speech" {
					v.Source.TaskID = task
				}
				if state == "other-org" {
					v.OrganizationID = desktopArtifactID()
				}
				if state == "wrong-source" {
					v.Source.RunID = desktopArtifactID()
				}
				if state == "task-instead-of-order" {
					v.Source.RunID = task
				}
				if state == "missing-worker" {
					v.Source.TaskID = ""
				}
				if state == "private" {
					v.Source = project.Source{Kind: "user_import", ProjectID: pid}
				}
				fixed := "vfa1_" + ref.VersionID
				reads, checks := 0, 0
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("X-User-Id") != viewer.SubjectID || r.Header.Get("X-Organization-Id") != viewer.OrganizationID {
						t.Error("viewer identity changed")
					}
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case "/api/tasks/" + task:
						checks++
						if r.Method != "GET" || state == "denied" || state == "revoked" && checks > 1 {
							w.WriteHeader(403)
							return
						}
						id := fixed
						if state == "wrong-output" {
							id = "vfa1_" + desktopArtifactID()
						}
						slot := map[string]any{"name": "editing.wav", "mime": mime, "sha256": sha, "size": 50, "artifact_id": id}
						if app == "image" {
							slot = map[string]any{"index": 0, "artifact_id": id, "size_bytes": 50, "media_type": mime, "sha256": sha, "station_receipt": slot}
							if state == "wrong-slot" {
								slot["artifact_id"] = "vfa1_" + desktopArtifactID()
							}
						}
						outputs := []any{slot}
						if state == "duplicate" {
							outputs = append(outputs, slot)
						}
						detail := map[string]any{"task_id": task, "project_id": pid, "order_id": run, "engine": "gemini", "status": "completed", "outputs": outputs}
						if app == "speech" {
							detail["status"] = "succeeded"
							detail["runtime_task_id"] = run
							detail = map[string]any{"task_id": task, "task": detail}
						}
						json.NewEncoder(w).Encode(detail)
					case "/v2/artifacts/media/resolve":
						json.NewEncoder(w).Encode(v)
					case "/v2/artifacts/" + ref.VersionID + "/content":
						reads++
						w.Header().Set("Content-Type", mime)
						w.Write([]byte(body))
					default:
						t.Error("unexpected call", r.URL.Path)
						w.WriteHeader(403)
					}
				}))
				defer server.Close()
				g := NewGatewayWithClient(nil)
				g.httpClient = server.Client()
				for _, domain := range []string{app, "artifact"} {
					tool := domain + ".result"
					if domain == "artifact" {
						tool = "artifact.read"
					}
					g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: server.URL + "/mcp", Tools: []ToolDefinition{{Name: tool}}}
				}
				t.Setenv("STUDIO_ARTIFACT_URL", server.URL)
				t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("s", 48))
				t.Setenv("STUDIO_"+strings.ToUpper(app)+"_TOKEN", strings.Repeat("m", 48))
				var data []byte
				var typ string
				var err error
				if app == "image" {
					data, typ, err = g.ImageOriginalPreview(t.Context(), viewer, pid, task, fixed, sha, 0)
				} else {
					data, typ, err = g.SpeechPreview(t.Context(), viewer, pid, task, "", "", "editing.wav", fixed, sha)
				}
				if state == "ok" {
					if err != nil || string(data) != body || typ != mime || checks != 2 || reads != 1 {
						t.Fatal(err, checks, reads)
					}
				} else if err == nil || data != nil || typ != "" || (state == "revoked") != (reads == 1) {
					t.Fatal(err, checks, reads)
				}
			})
		}
	}
}
