package application

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type videoStub struct {
	*contentGatewayStub
	deny      bool
	comfyTask string
}

func (g *videoStub) VideoMedia(_ context.Context, p project.Principal, pid, task, role, fixed string) (project.ContentVersion, int, error) {
	g.calls++
	wantTask := g.version.Source.RunID
	if g.comfyTask != "" {
		wantTask = g.comfyTask
	}
	if g.deny || !p.Valid() || pid != g.version.Source.ProjectID || task != wantTask || fixed != "vfa1_"+g.version.VersionID {
		return project.ContentVersion{}, 403, project.ErrForbidden
	}

	return g.version, 200, nil
}

func (g *videoStub) DownloadVideoMedia(ctx context.Context, p project.Principal, pid, task, role string, v project.ContentVersion) (*http.Response, int, error) {
	if _, status, err := g.VideoMedia(ctx, p, pid, task, role, "vfa1_"+v.VersionID); err != nil {
		return nil, status, err
	}
	g.transfers++
	return &http.Response{Body: io.NopCloser(strings.NewReader(g.text)), ContentLength: v.Size, Header: http.Header{"Content-Type": {v.MIME}}}, 200, nil
}

func TestVideoDashboardContent(t *testing.T) {
	f, other, source, stub := contentFixture(t)
	stub.version.Source = project.Source{Kind: "task_output", ProjectID: stub.input.Access.ProjectID, RunID: "video_task_0123456789abcdef0123456789abcdef", ServiceID: "video"}
	stub.version.MIME = "video/mp4"
	g := &videoStub{contentGatewayStub: stub}
	raw := map[string]string{"mode": "download", "video_task_id": "video_task_0123456789abcdef0123456789abcdef", "project_id": stub.input.Access.ProjectID, "artifact_id": "vfa1_" + stub.version.VersionID}
	data, _ := json.Marshal(raw)
	in, err := DecodeDashboardContent(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	raw["revision_id"] = stub.input.Access.RevisionID
	mixed, _ := json.Marshal(raw)
	if _, err = DecodeDashboardContent(strings.NewReader(string(mixed))); err == nil {
		t.Fatal("mixed scope")
	}
	ctx, actor, _ := f.service.begin(t.Context(), "test-session")
	if out := f.service.ReadContent(ctx, "test-session", other, in, g); out.Status != 403 || g.calls != 0 {
		t.Fatal("wrong app", out.Status)
	}
	source.binding.AppID = "video-mcp"
	source.binding.Declaration.AppID = "video-mcp"
	launch, err := f.service.resolver.Open(ctx, actor, f.installation.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	sid := launch.DashboardSessionID
	if out := f.service.ReadContent(ctx, "test-session", sid, stub.input, g); out.Status != 403 || g.calls != 0 {
		t.Fatal("legacy read")
	}
	out := f.service.ReadContent(ctx, "test-session", sid, in, g)
	var receipt dashboardMediaReceipt
	if out.Status != 200 || json.Unmarshal(out.Data, &receipt) != nil || receipt.ArtifactID != in.MediaID || strings.Contains(string(out.Data), stub.version.StoreID) {
		t.Fatal(out.Status)
	}
	key := strings.TrimPrefix(receipt.ContentPath, "/studio/dashboards/"+sid+"/content/")
	r, got := f.service.DownloadContent(ctx, "test-session", sid, key, g)
	if got.Status != 200 || g.transfers != 1 {
		t.Fatal(got.Status)
	}
	r.Body.Close()
	for _, role := range []string{"original", "corrected", "invalid"} {
		delete(raw, "revision_id")
		raw["video_role"] = role
		body, _ := json.Marshal(raw)
		scoped, err := DecodeDashboardContent(strings.NewReader(string(body)))
		if role == "invalid" {
			if err == nil {
				t.Fatal("invalid role")
			}
			continue
		}
		if err != nil || scoped.VideoRole != role {
			t.Fatal(err)
		}
		out := f.service.ReadContent(ctx, "test-session", sid, scoped, g)
		var next dashboardMediaReceipt
		if out.Status != 200 || json.Unmarshal(out.Data, &next) != nil || next.ContentPath == receipt.ContentPath {
			t.Fatal("role conflation", role, out.Status)
		}
	}
	in.VideoTask = "vec-20261226000000-0001"
	if !in.validVideoMedia() {
		t.Fatal("operator film")
	}
	in.VideoRole = "corrected"
	if in.validVideoMedia() {
		t.Fatal("operator correction")
	}
	in.VideoTask = "tela-20261226000000-0001"
	if in.validVideoMedia() {
		t.Fatal("tela correction")
	}
	in.VideoRole = ""
	if !in.validVideoMedia() {
		t.Fatal("tela playback")
	}
	g.deny = true
	if _, got = f.service.DownloadContent(ctx, "test-session", sid, key, g); got.Status != 403 || g.transfers != 1 {
		t.Fatal("revoked read", got.Status)
	}
	g.deny = false
	stub.version.Source.RunID = in.VideoTask
	stub.version.VersionID = uuid.Must(uuid.NewV7()).String()
	in.MediaID = "vfa1_" + stub.version.VersionID
	out = f.service.ReadContent(ctx, "test-session", sid, in, g)
	var tela dashboardMediaReceipt
	if out.Status != 200 || json.Unmarshal(out.Data, &tela) != nil || tela.ArtifactID != in.MediaID {
		t.Fatal("tela receipt", out.Status)
	}
	key = strings.TrimPrefix(tela.ContentPath, "/studio/dashboards/"+sid+"/content/")
	r, got = f.service.DownloadContent(ctx, "test-session", sid, key, g)
	if got.Status != 200 || g.transfers != 2 {
		t.Fatal("tela download", got.Status)
	}
	r.Body.Close()
	g.deny = true
	if _, got = f.service.DownloadContent(ctx, "test-session", sid, key, g); got.Status != 403 || g.transfers != 2 {
		t.Fatal("revoked tela download", got.Status)
	}
	g.deny = false
	g.comfyTask = raw["video_task_id"]
	in.VideoTask = g.comfyTask
	stub.version.Source.ServiceID = "comfyui"
	stub.version.Source.RunID = uuid.NewString()
	stub.version.VersionID = uuid.Must(uuid.NewV7()).String()
	stub.version.MIME = "video/webm"
	in.MediaID = "vfa1_" + stub.version.VersionID
	out = f.service.ReadContent(ctx, "test-session", sid, in, g)
	var comfy dashboardMediaReceipt
	if out.Status != 200 || json.Unmarshal(out.Data, &comfy) != nil || comfy.MIME != "video/webm" || comfy.ArtifactID != in.MediaID {
		t.Fatal("comfy receipt", out.Status)
	}
	key = strings.TrimPrefix(comfy.ContentPath, "/studio/dashboards/"+sid+"/content/")
	r, got = f.service.DownloadContent(ctx, "test-session", sid, key, g)
	if got.Status != 200 || g.transfers != 3 {
		t.Fatal("comfy download", got.Status)
	}
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil || string(body) != stub.text {
		t.Fatal("comfy bytes", err)
	}
	g.deny = true
	if _, got = f.service.DownloadContent(ctx, "test-session", sid, key, g); got.Status != 403 || g.transfers != 3 {
		t.Fatal("comfy revoked", got.Status)
	}
}
