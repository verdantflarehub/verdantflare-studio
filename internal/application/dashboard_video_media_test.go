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

type shotFilmStub struct {
	order string
	*videoStub
	revision string
	linked   bool
}

func (g *shotFilmStub) ProjectVideoMedia(ctx context.Context, p project.Principal, pid, task string) (project.ContentVersion, int, error) {
	return g.VideoMedia(ctx, p, pid, task, "", "vfa1_"+g.version.VersionID)
}
func (g *shotFilmStub) VideoWindow(_ context.Context, _ project.Principal, task string, v project.ContentVersion) []int64 {
	if task != g.comfyTask || v.ContentRef != g.version.ContentRef {
		g.t.Fatal("wrong timing scope")
	}
	return []int64{1000, 2000}
}
func (g *shotFilmStub) CallVerified(_ context.Context, name string, args map[string]any, p project.Principal, scope string) (any, int, error) {
	if name == "artifact.read" {
		return g.contentGatewayStub.CallVerified(context.Background(), name, args, p, scope)
	}
	pid, task := g.version.Source.ProjectID, g.comfyTask
	var data any
	run := task
	if g.order != "" {
		run = g.order
	}
	output := videoOrderOutput{Order: g.order, Task: task, Slot: "0", Generation: "completed", Collection: "stored", Integrity: "passed", Delivery: "validated"}
	if scope == pid && name == "project.open" && args["project_id"] == pid && args["revision_id"] == g.revision && g.linked {
		data = map[string]any{"project_id": pid, "revision_id": g.revision, "manifest": map[string]any{"run_refs": []any{map[string]any{"service_id": "video", "run_id": run}}}}
	} else if scope == pid && name == "video.list" && g.order != "" {
		data = map[string]any{"orders": []any{map[string]any{"order_id": run, "output_count": 1, "outputs": []any{output}}}, "total": 1, "limit": 50, "offset": 0}
	} else if name == "video.status" && args["task_id"] == task {
		data = map[string]any{"order_id": run, "order": output, "status": "succeeded", "task_id": task, "project_id": pid}
	} else if scope == pid && name == "video.result" && args["task_id"] == task && args["execution_proof_only"] == true {
		data = map[string]any{"execution_proof": map[string]any{"order_id": run, "task_id": task, "status": "succeeded", "sha256": strings.Repeat("a", 64)}}
	} else if scope == pid && name == "video.result" && args["task_id"] == task {
		g.t.Fatal("playback must not trigger video.result collection")
	} else {
		return nil, 403, project.ErrForbidden
	}
	return map[string]any{"structuredContent": data}, 200, nil
}

func TestProjectVideoPlayback(t *testing.T) {
	t.Run("direct", func(t *testing.T) { testProjectVideoPlayback(t, "") })
	t.Run("stored order", func(t *testing.T) { testProjectVideoPlayback(t, "video_order_"+strings.Repeat("a", 32)) })
}
func testProjectVideoPlayback(t *testing.T, order string) {
	f, _, source, stub := contentFixture(t)
	pid := stub.input.Access.ProjectID
	task := "vec-20261230102430-0001"
	run := task
	if order != "" {
		task = "video_task_" + strings.Repeat("b", 32)
		run = order
	}
	stub.version.Source = project.Source{Kind: "task_output", ServiceID: "video", RunID: run, ProjectID: pid}
	stub.version.MIME = "video/mp4"
	g := &shotFilmStub{order, &videoStub{contentGatewayStub: stub, comfyTask: task}, stub.input.Access.RevisionID, true}
	source.binding.AppID = "project"
	source.binding.Declaration.AppID = "project"
	ctx, actor, _ := f.service.begin(t.Context(), "test-session")
	launch, err := f.service.resolver.Open(ctx, actor, f.installation.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	sid := launch.DashboardSessionID
	req := map[string]string{"mode": "metadata", "project_id": pid, "project_revision_id": g.revision, "project_video_run_id": run}
	metadata, _ := json.Marshal(req)
	probe, err := DecodeDashboardContent(strings.NewReader(string(metadata)))
	if err != nil {
		t.Fatal(err)
	}
	var info dashboardMediaReceipt
	if out := f.service.ReadContent(ctx, "test-session", sid, probe, g); out.Status != 200 || json.Unmarshal(out.Data, &info) != nil ||
		!strings.Contains(string(out.Data), `"video_window":[1000,2000]`) || info.ArtifactID != "vfa1_"+g.version.VersionID || info.ContentPath != "" || g.transfers != 0 {
		t.Fatal("metadata", out.Status)
	}
	g.mode = "metadata"
	attached := g.input
	attached.Mode = "metadata"
	if out := f.service.ReadContent(ctx, "test-session", sid, attached, g); out.Status != 200 || !strings.Contains(string(out.Data), `"video_window":[1000,2000]`) || g.transfers != 0 {
		t.Fatal("attached timing", out.Status)
	}
	probe.VideoTask = "vec-20261230102430-0002"
	if out := f.service.ReadContent(ctx, "test-session", sid, probe, g); out.Status != 403 {
		t.Fatal("unlinked metadata", out.Status)
	}
	req["mode"] = "download"
	data, _ := json.Marshal(req)
	in, err := DecodeDashboardContent(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	bad := in
	bad.VideoTask = "vec-20261230102430-0002"
	if out := f.service.ReadContent(ctx, "test-session", sid, bad, g); out.Status != 403 {
		t.Fatal("unlinked", out.Status)
	}
	out := f.service.ReadContent(ctx, "test-session", sid, in, g)
	var receipt dashboardMediaReceipt
	if out.Status != 200 || json.Unmarshal(out.Data, &receipt) != nil || receipt.ArtifactID != "vfa1_"+g.version.VersionID || g.transfers != 0 {
		t.Fatal("descriptor", out.Status)
	}
	key := strings.TrimPrefix(receipt.ContentPath, "/studio/dashboards/"+sid+"/content/")
	r, got := f.service.DownloadContent(ctx, "test-session", sid, key, g)
	if got.Status != 200 || g.transfers != 1 {
		t.Fatal("playback", got.Status)
	}
	r.Body.Close()
	g.linked = false
	if _, got = f.service.DownloadContent(ctx, "test-session", sid, key, g); got.Status == 200 || g.transfers != 1 {
		t.Fatal("revoked")
	}
}
