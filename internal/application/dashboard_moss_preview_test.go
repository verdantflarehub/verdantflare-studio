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

func TestDashboardMossPreview(t *testing.T) {
	for _, state := range []string{"valid", "revoked", "wrongApp", "wrongSpace", "changedSpace", "extra", "noGrant"} {
		t.Run(state, func(t *testing.T) {
			f, _, source, stub, _ := uploadFixture(t)
			app := "video-mcp"
			if state == "wrongApp" {
				app = "image-mcp"
			}
			source.binding.AppID = app
			source.binding.Declaration.AppID = app
			if state != "noGrant" {
				source.binding.Grants = append(source.binding.Grants, "video.creation")
				source.binding.Declaration.Dashboard.OptionalCapabilities = []string{"video.creation"}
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
			req := map[string]string{"task_id": "imgtask-0123456789abcdef", "project_id": stub.in.Source.ProjectID, "artifact_id": "vfa1_" + stub.u.VersionID, "sha256": stub.in.SHA256}
			if state == "extra" {
				req["url"] = "other"
			}
			raw, _ := json.Marshal(req)
			data, mime, out := f.service.PreviewMoss(ctx, "test-session", launch.DashboardSessionID, bytes.NewReader(raw), g)
			if state == "valid" {
				if out.Status != 200 || string(data) != "image" || mime != "image/png" || g.calls != 1 {
					t.Fatal(out.Status, g.calls)
				}
			} else if out.Status == 200 || data != nil || mime != "" || ((state == "revoked" || state == "changedSpace") != (g.calls == 1)) {
				t.Fatal(out.Status, g.calls)
			}
		})
	}
}
