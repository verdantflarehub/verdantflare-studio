package application

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type previewFixture struct {
	*mediaUploadGateway
	after func()
	calls int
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

func TestDashboardMossPreview(t *testing.T) {
	t.Run("speech", func(t *testing.T) { checkPreview(t, "speech-mcp", "image-mcp", "speech.creation") })
	t.Run("moss", func(t *testing.T) { checkPreview(t, "video-mcp", "image-mcp", "video.creation") })
	t.Run("video", func(t *testing.T) { checkPreview(t, "image-mcp", "video-mcp", "image.creation") })
}
func checkPreview(t *testing.T, expected, other, capability string) {
	for _, state := range []string{"valid", "revoked", "wrongApp", "wrongSpace", "changedSpace", "extra", "noGrant"} {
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
			if expected == "image-mcp" {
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
