package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type previewFixture struct {
	*mediaUploadGateway
	after func()
	calls int
}

type historyFixture struct {
	*previewFixture
	task, name string
}

func (f *historyFixture) SpeechPreview(_ context.Context, p project.Principal, pid, task, revision, voice, name, id, sha string) ([]byte, string, error) {
	if !p.Valid() || pid != f.in.Source.ProjectID || task != f.task || revision != "" || voice != "" ||
		name != f.name || id != "vfa1_"+f.u.VersionID || sha != f.in.SHA256 {
		f.t.Fatal("history did not bind the original task and project")
	}
	f.calls++
	return make([]byte, 48), "audio/wav", nil
}

func TestImageTaskOriginalPreview(t *testing.T) {
	for _, state := range []string{"valid", "project", "mixed", "missing", "wrongIndex", "changedProject", "changedVersion", "revoked"} {
		t.Run(state, func(t *testing.T) {
			f, _, source, stub, _ := uploadFixture(t)
			task, pid := "imgtask-0123456789abcdef", uuid.Must(uuid.NewV7()).String()
			stub.in.Source = project.Source{ProjectID: pid}
			b := &source.binding
			b.AppID, b.Declaration.AppID = "image-mcp", "image-mcp"
			b.Grants = []string{"artifact.read", "image.creation", "app.request"}
			b.Declaration.Dashboard.OptionalCapabilities = []string{"image.creation", "app.request"}
			path := "/api/tasks/" + task
			b.Rules = []dashboard.Rule{{Method: "GET", Path: path, UpstreamPath: path}}
			b.Backend = &dashboard.Backend{Origin: "http://sample.verdantflare-app.svc.cluster.local:8080", TokenEnv: "STUDIO_APP_SAMPLE_TOKEN",
				DeclarationPath: "/internal/dashboard/declaration", IndexPath: "/internal/dashboard/index", AssetPath: "/internal/dashboard/assets/", AssetPrefix: "dashboard/"}
			ctx, actor, _ := f.service.begin(t.Context(), "test-session")
			launch, err := f.service.resolver.Open(ctx, actor, f.installation.InstallationID)
			if err != nil {
				t.Fatal(err)
			}
			g := &previewFixture{mediaUploadGateway: &mediaUploadGateway{stub, "wrongSpace"}, after: func() {}}
			fixed := "vfa1_" + stub.u.VersionID
			checks := 0
			f.service.source.SetCredentialReader(func(string) string { return strings.Repeat("x", 32) })
			f.service.source.SetHTTPClient(&http.Client{Transport: dashboardIdentityTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" || r.URL.Path != path || r.Header.Get("X-User-Id") != actor.UserID {
					t.Fatal("wrong task lookup")
				}
				checks++
				projectID, version, status := pid, fixed, 200
				if checks == 2 {
					switch state {
					case "revoked":
						status = 403
					case "changedProject":
						projectID = uuid.Must(uuid.NewV7()).String()
					case "changedVersion":
						version = "vfa1_" + uuid.Must(uuid.NewV7()).String()
					}
				}
				slot := map[string]any{"index": 2, "artifact_id": "art-0123456789abcdef", "size_bytes": 5, "sha256": stub.in.SHA256,
					"station_receipt": map[string]any{"artifact_id": version, "size": 5, "sha256": stub.in.SHA256}}
				if state == "missing" {
					delete(slot, "station_receipt")
				}
				if state == "wrongIndex" {
					slot["index"] = 1
				}
				body, _ := json.Marshal(map[string]any{"task_id": task, "project_id": projectID, "status": "completed", "outputs": []any{slot}})
				return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(body)), Header: http.Header{"Content-Type": {"application/json"}}, Request: r}, nil
			})})
			req := map[string]any{"image_task_index": 2, "artifact_id": fixed, "task_id": task, "sha256": stub.in.SHA256}
			if state == "project" {
				req["project_id"] = pid
			}
			if state == "mixed" {
				req["video_index"] = 0
			}
			raw, _ := json.Marshal(req)
			data, mime, out := f.service.PreviewReference(ctx, "test-session", launch.DashboardSessionID, bytes.NewReader(raw), g)
			wantChecks, wantReads := 2, 1
			switch state {
			case "project", "mixed":
				wantChecks, wantReads = 0, 0
			case "wrongIndex", "missing":
				wantChecks, wantReads = 1, 0
			}
			if checks != wantChecks || g.calls != wantReads {
				t.Fatal(out.Status, checks, g.calls)
			}
			if state == "valid" {
				if out.Status != 200 || string(data) != "image" || mime != "image/png" {
					t.Fatal(out.Status)
				}
			} else if out.Status < 400 || data != nil || mime != "" {
				t.Fatal(out.Status)
			}
		})
	}
}

func TestSpeechHistoryPreview(t *testing.T) {
	for _, state := range []string{"original", "editing", "project", "voice", "legacy", "noGrant", "missing", "duplicate", "changed", "mismatch", "revoked"} {
		t.Run(state, func(t *testing.T) {
			f, _, source, stub, _ := uploadFixture(t)
			task, pid := uuid.Must(uuid.NewV7()).String(), uuid.Must(uuid.NewV7()).String()
			name := "editing.wav"
			if state == "original" {
				name = "original.wav"
			}
			stub.in.Source = project.Source{ProjectID: pid}
			b := &source.binding
			b.AppID, b.Declaration.AppID = "speech-mcp", "speech-mcp"
			b.Grants = []string{"artifact.read", "speech.creation", "app.request"}
			if state == "noGrant" {
				b.Grants = b.Grants[:2]
			}
			b.Declaration.Dashboard.OptionalCapabilities = []string{"speech.creation", "app.request"}
			path := "/api/tasks/" + task
			b.Rules = []dashboard.Rule{{Method: "GET", Path: path, UpstreamPath: path}}
			b.Backend = &dashboard.Backend{
				Origin: "http://sample.verdantflare-app.svc.cluster.local:8080", TokenEnv: "STUDIO_APP_SAMPLE_TOKEN",
				DeclarationPath: "/internal/dashboard/declaration", IndexPath: "/internal/dashboard/index",
				AssetPath: "/internal/dashboard/assets/", AssetPrefix: "dashboard/",
			}
			ctx, actor, _ := f.service.begin(t.Context(), "test-session")
			launch, err := f.service.resolver.Open(ctx, actor, f.installation.InstallationID)
			if err != nil {
				t.Fatal(err)
			}
			g := &historyFixture{&previewFixture{mediaUploadGateway: &mediaUploadGateway{stub, "wrongSpace"}}, task, name}
			fixed := "vfa1_" + stub.u.VersionID
			checks := 0
			f.service.source.SetCredentialReader(func(string) string { return strings.Repeat("x", 32) })
			f.service.source.SetHTTPClient(&http.Client{Transport: dashboardIdentityTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != path || r.Method != "GET" || r.Header.Get("X-User-Id") != actor.UserID {
					t.Fatal("invalid history lookup")
				}
				checks++
				status := 200
				projectID := pid
				if checks == 2 && state == "revoked" {
					status = 403
				}
				if checks == 2 && state == "changed" {
					projectID = uuid.Must(uuid.NewV7()).String()
				}
				slot := map[string]any{"name": name, "artifact_id": fixed, "mime": "audio/wav", "size": 48, "sha256": stub.in.SHA256}
				slots := []any{slot}
				if state == "missing" {
					slots = nil
				}
				if state == "duplicate" {
					slots = append(slots, slot)
				}
				if state == "mismatch" {
					slot["size"] = 47
				}
				body, _ := json.Marshal(map[string]any{"task_id": task, "task": map[string]any{"task_id": task, "project_id": projectID, "status": "succeeded", "outputs": slots}})
				return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(body)), Header: http.Header{"Content-Type": {"application/json"}}, Request: r}, nil
			})})
			sel := map[string]any{"history": true, "name": name, "size": 48}
			req := map[string]any{"speech": sel, "artifact_id": fixed, "task_id": task, "sha256": stub.in.SHA256}
			if state == "project" {
				req["project_id"] = pid
			}
			if state == "legacy" {
				req["artifact_id"] = stub.u.VersionID
			}
			if state == "voice" {
				sel["voice_id"] = "v-" + task
			}
			raw, _ := json.Marshal(req)
			data, mime, out := f.service.PreviewReference(ctx, "test-session", launch.DashboardSessionID, bytes.NewReader(raw), g)
			switch state {
			case "original", "editing":
				if out.Status == 200 && len(data) == 48 && mime == "audio/wav" && g.calls == 1 && checks == 2 {
					return
				}
			case "revoked", "changed":
				if out.Status == 403 && data == nil && g.calls == 1 && checks == 2 {
					return
				}
			case "missing", "duplicate", "mismatch":
				if out.Status == 403 && data == nil && g.calls == 0 && checks == 1 {
					return
				}
			default:
				if out.Status >= 400 && data == nil && g.calls == 0 && checks == 0 {
					return
				}
			}
			t.Fatal(out.Status, checks, g.calls)
		})
	}
}

func (f *previewFixture) MossPreview(_ context.Context, p project.Principal, pid, task, id, sha string) ([]byte, string, error) {
	if !p.Valid() || pid != f.in.Source.ProjectID || task != "imgtask-0123456789abcdef" || id != "vfa1_"+f.u.VersionID || sha != f.in.SHA256 {
		f.t.Fatal("wrong preview")
	}
	f.calls++
	f.after()
	return []byte("image"), "image/png", nil
}

func (f *previewFixture) VideoReferencePreview(ctx context.Context, p project.Principal, pid, task, id, sha string, index int) ([]byte, string, error) {
	if index != 0 || task != "vec-20261201000000-0012" {
		f.t.Fatal("wrong slot")
	}
	return f.MossPreview(ctx, p, pid, "imgtask-0123456789abcdef", id, sha)
}

func (f *previewFixture) SpeechPreview(ctx context.Context, p project.Principal, pid, task, revision, voice, name, id, sha string) ([]byte, string, error) {
	if name != "original.wav" || !project.ValidID(task) || revision != "" || voice != "" {
		f.t.Fatal("wrong speech selection")
	}
	_, _, err := f.MossPreview(ctx, p, pid, "imgtask-0123456789abcdef", id, sha)
	return []byte("wave"), "audio/wav", err
}

func (f *previewFixture) ImageOriginalPreview(ctx context.Context, p project.Principal, pid, task, id, sha string, index int) ([]byte, string, error) {
	if index != 2 {
		f.t.Fatal("wrong image slot")
	}
	return f.MossPreview(ctx, p, pid, task, id, sha)
}

func TestDashboardMossPreview(t *testing.T) {
	t.Run("original", func(t *testing.T) { checkPreview(t, "image-mcp", "video-mcp", "image.creation", true) })
	t.Run("speech", func(t *testing.T) { checkPreview(t, "speech-mcp", "image-mcp", "speech.creation", false) })
	t.Run("moss", func(t *testing.T) { checkPreview(t, "video-mcp", "image-mcp", "video.creation", false) })
	t.Run("video", func(t *testing.T) { checkPreview(t, "image-mcp", "video-mcp", "image.creation", false) })
}
func checkPreview(t *testing.T, expected, other, capability string, original bool) {
	states := []string{"valid", "revoked", "wrongApp", "wrongSpace", "changedSpace", "extra", "noGrant"}
	if original {
		states = append(states, "negative", "mixedVideo", "mixedSpeech")
	}
	for _, state := range states {
		t.Run(state, func(t *testing.T) {
			f, _, source, stub, _ := uploadFixture(t)
			app := expected
			if state == "wrongApp" {
				app = other
			}
			source.binding.AppID = app
			source.binding.Declaration.AppID = app
			if state != "noGrant" {
				source.binding.Grants = append(source.binding.Grants, capability)
				source.binding.Declaration.Dashboard.OptionalCapabilities = []string{capability}
			}
			ctx, actor, _ := f.service.begin(t.Context(), "test-session")
			launch, err := f.service.resolver.Open(ctx, actor, f.installation.InstallationID)
			if err != nil {
				t.Fatal(err)
			}
			stub.in.Source = project.Source{Kind: "user_import", ProjectID: uuid.Must(uuid.NewV7()).String()}
			g := &previewFixture{mediaUploadGateway: &mediaUploadGateway{stub, state}}
			g.after = func() {
				if state == "revoked" {
					source.binding.Grants = nil
				}
				if state == "changedSpace" {
					g.state = "wrongSpace"
				}
			}
			req := map[string]any{"task_id": "imgtask-0123456789abcdef", "project_id": stub.in.Source.ProjectID, "artifact_id": "vfa1_" + stub.u.VersionID, "sha256": stub.in.SHA256}
			if original {
				req["image_index"] = 2
				switch state {
				case "negative":
					req["image_index"] = -1
				case "mixedVideo":
					req["video_index"] = 0
				case "mixedSpeech":
					req["speech"] = map[string]any{"name": "original.wav"}
				}
			} else if expected == "image-mcp" {
				req["task_id"] = "vec-20261201000000-0012"
				req["video_index"] = 0
			}
			wantData, wantType := "image", "image/png"
			if expected == "speech-mcp" {
				req["task_id"] = uuid.Must(uuid.NewV7()).String()
				req["speech"] = map[string]any{"name": "original.wav"}
				wantData, wantType = "wave", "audio/wav"
			}
			if state == "extra" {
				req["url"] = "other"
			}
			raw, _ := json.Marshal(req)
			data, mime, out := f.service.PreviewReference(ctx, "test-session", launch.DashboardSessionID, bytes.NewReader(raw), g)
			if state == "valid" {
				if out.Status != 200 || string(data) != wantData || mime != wantType || g.calls != 1 {
					t.Fatal(out.Status, g.calls)
				}
			} else if out.Status == 200 || data != nil || mime != "" || ((state == "revoked" || state == "changedSpace") != (g.calls == 1)) {
				t.Fatal(out.Status, g.calls)
			}
		})
	}
}
