package mcp

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMossPreview(t *testing.T) {
	for _, kind := range []string{"moss", "video", "original"} {
		t.Run(kind, func(t *testing.T) { checkReferencePreview(t, kind) })
	}
}
func checkReferencePreview(t *testing.T, kind string) {
	video := kind == "video"
	writeID := desktopArtifactID()
	const videoTask = "vec-20261201000000-0012"
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid, task := desktopArtifactID(), "imgtask-0123456789abcdef"
	sha := fmt.Sprintf("%x", sha256.Sum256([]byte("image")))
	v := project.ContentVersion{SchemaVersion: 2, ContentRef: project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}, OrganizationID: p.OrganizationID, VersionNo: 1, CreatedAt: time.Now(), CreatedBy: p.SubjectID, Size: 5, MIME: "image/png", SHA256: sha, Source: project.Source{Kind: "task_output", ServiceID: "image", RunID: task, ProjectID: pid}}
	fixed := "vfa1_" + v.VersionID
	states := []string{"valid", "wrongTask", "wrongSource", "wrongSlot", "revoked", "damaged", "wrongUser"}
	if kind == "original" {
		states = append(states, "duplicateIndex", "duplicateID", "worker", "workerMismatch", "missingWrite")
	} else {
		states = append(states, "wrongEngine")
	}
	for _, state := range states {
		t.Run(state, func(t *testing.T) {
			reads, checks := 0, 0
			peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Organization-Id") != p.OrganizationID || r.Header.Get("X-User-Id") != p.SubjectID {
					t.Error("principal")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/mcp":
					checks++
					if r.Header.Get("X-Project-Id") != pid {
						t.Error("project")
					}
					slot := map[string]any{"artifact_id": fixed, "index": 0, "size_bytes": 5, "media_type": v.MIME, "sha256": sha}
					d := map[string]any{"project_id": pid, "task_id": task, "engine": "moss-image", "status": "completed", "received_count": 1, "outputs": []any{slot}}
					for k, val := range slot {
						d[k] = val
					}
					if video {
						slot = map[string]any{"role": "images", "artifact_id": fixed, "sha256": sha}
						d = map[string]any{"project_id": pid, "task_id": videoTask, "video_task_id": videoTask, "reference_mapping": []any{slot}}
						if state == "wrongEngine" {
							slot["role"] = "videos"
						}
					}
					if state == "wrongTask" {
						d["task_id"] = "other"
					}
					if kind == "original" {
						first := map[string]any{"index": 0, "artifact_id": "vfa1_" + desktopArtifactID(), "sha256": sha, "size_bytes": 5, "media_type": v.MIME}
						for k, val := range first {
							d[k] = val
						}
						slot["index"] = 2
						d["received_count"], d["engine"], d["order_id"], d["outputs"] = 2, "", "order", []any{first, slot}
						if state == "duplicateIndex" {
							slot["index"] = 0
						}
						if state == "duplicateID" {
							first["artifact_id"], d["artifact_id"] = fixed, fixed
						}
					}
					if state == "wrongEngine" {
						d["engine"] = "other"
					}
					if state == "wrongSlot" {
						slot["artifact_id"] = "vfa1_" + desktopArtifactID()
					}
					json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"isError": state == "revoked" && checks > 1, "structuredContent": d}})
				case "/api/tasks/" + task:
					if state != "wrongUser" || kind != "original" {
						t.Error("unexpected shared task lookup")
					}
					w.WriteHeader(http.StatusForbidden)
				case "/v2/artifacts/media/resolve":
					ver := v
					if kind == "original" {
						ver.Source.TaskID = writeID
						ver.Source.RunID = "order"
						if state == "worker" || state == "workerMismatch" {
							ver.Source.ServiceID, ver.Source.RunID = "comfyui", writeID
							if state == "workerMismatch" {
								ver.Source.TaskID = "other"
							}
						}
						if state == "missingWrite" {
							ver.Source.TaskID = ""
						}
					}
					if video {
						ver.Source = project.Source{Kind: "user_import", ProjectID: pid}
					}
					if state == "wrongSource" {
						ver.Source.RunID = "other"
					}
					if state == "wrongUser" {
						ver.CreatedBy = desktopArtifactID()
					}
					json.NewEncoder(w).Encode(ver)
				case "/v2/artifacts/" + v.VersionID + "/content":
					if r.URL.Query().Get("store_id") != v.StoreID || r.URL.Query().Get("artifact_id") != v.ArtifactID {
						t.Error("reference")
					}
					reads++
					w.Header().Set("Content-Type", v.MIME)
					if state == "damaged" {
						w.Write([]byte("wrong"))
					} else {
						w.Write([]byte("image"))
					}
				default:
					t.Error(r.URL.Path)
				}
			}))
			defer peer.Close()
			g := NewGatewayWithClient(nil)
			g.httpClient = peer.Client()
			g.services["image"] = ServiceRegistration{Domain: "image", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "image.result"}}}
			g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.read"}}}
			t.Setenv("STUDIO_ARTIFACT_URL", peer.URL)
			t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("s", 48))
			t.Setenv("STUDIO_IMAGE_TOKEN", strings.Repeat("m", 48))
			var data []byte
			var mime string
			var err error
			if video {
				g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "video.status"}}}
				t.Setenv("STUDIO_VIDEO_TOKEN", strings.Repeat("v", 48))
				data, mime, err = g.VideoReferencePreview(t.Context(), p, pid, videoTask, fixed, sha, 0)
			} else if kind == "original" {
				data, mime, err = g.ImageOriginalPreview(t.Context(), p, pid, task, fixed, sha, 2)
			} else {
				data, mime, err = g.MossPreview(t.Context(), p, pid, task, fixed, sha)
			}
			if state == "valid" || state == "worker" {
				if err != nil || string(data) != "image" || mime != v.MIME || reads != 1 || checks != 2 {
					t.Fatal(err, reads, checks)
				}
			} else if err == nil || data != nil || mime != "" || ((state == "revoked" || state == "damaged") != (reads == 1)) {
				t.Fatal(err, reads, checks)
			}
		})
	}
}
