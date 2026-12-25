package application

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"io"
	"strings"
	"testing"
)

type photoStub struct {
	*uploadGatewayStub
	calls int
}

func (g *photoStub) TryOnPhoto(_ context.Context, p project.Principal, in project.PhotoTransfer, body io.Reader, check func() bool) (string, int) {
	g.calls++
	if !p.Valid() || !check() || in.ProjectID != g.in.Source.ProjectID || in.IntentID != g.in.IntentID {
		g.t.Fatal("binding")
	}
	if body == nil {
		return "", 200
	}
	if g.afterTransfer != nil {
		g.afterTransfer()
	}
	return "vfa1_" + g.u.VersionID, 200
}
func TestTryOnPhotoSession(t *testing.T) {
	f, other, source, stub, data := uploadFixture(t)
	g := &photoStub{uploadGatewayStub: stub}
	in := g.in
	in.Mode = "prepare_photo"
	in.Consent = true
	in.IntentID = uuid.Must(uuid.NewV7()).String()
	in.Source = project.Source{Kind: "user_import", ProjectID: uuid.Must(uuid.NewV7()).String()}
	in.MIME = "image/png"
	g.in = in
	raw, _ := json.Marshal(in)
	if got, e := DecodeDashboardUpload(bytes.NewReader(raw)); e != nil || got != in {
		t.Fatal(e)
	}
	for _, bad := range []string{strings.Replace(string(raw), "prepare_photo", "prepare_media", 1), strings.Replace(string(raw), "true", "false", 1), strings.Replace(string(raw), "image/png", "video/mp4", 1), strings.Replace(string(raw), "{", `{"deletion_id":"x",`, 1)} {
		if _, e := DecodeDashboardUpload(strings.NewReader(bad)); e == nil {
			t.Fatal("unsafe request")
		}
	}
	ctx, actor, _ := f.service.begin(t.Context(), "test-session")
	if out := f.service.PrepareContentUpload(ctx, "test-session", other, in, g); out.Status != 403 || g.calls != 0 {
		t.Fatal(out.Status)
	}
	source.binding.AppID = "tryon"
	source.binding.Declaration.AppID = "tryon"
	launch, e := f.service.resolver.Open(ctx, actor, f.installation.InstallationID)
	if e != nil {
		t.Fatal(e)
	}
	session := launch.DashboardSessionID
	out := f.service.PrepareContentUpload(ctx, "test-session", session, in, g)
	var v dashboardMediaReceipt
	if out.Status != 200 || json.Unmarshal(out.Data, &v) != nil || v.ContentPath != "/studio/dashboards/"+session+"/uploads/"+in.WriteID || strings.Contains(string(out.Data), in.IntentID) {
		t.Fatal(out.Status)
	}
	upload := func() Result {
		return f.service.UploadContent(ctx, "test-session", session, in, bytes.NewReader(data), int64(len(data)), g)
	}
	out = upload()
	if out.Status != 200 || json.Unmarshal(out.Data, &v) != nil || v.ArtifactID != "vfa1_"+stub.u.VersionID || v.Status != "hit" {
		t.Fatal(out.Status)
	}
	cancel := `{"mode":"revoke_photo","source":{"kind":"user_import","project_id":"` + in.Source.ProjectID + `"},"intent_id":"` + in.IntentID + `"}`
	c, e := DecodeDashboardUpload(strings.NewReader(cancel))
	if e != nil {
		t.Fatal(e)
	}
	if r := f.service.PrepareContentUpload(ctx, "test-session", session, c, g); r.Status != 200 || string(r.Data) != `{"status":"revoked"}` {
		t.Fatal(r.Status)
	}
	g.afterTransfer = func() { source.binding.Grants = nil }
	if r := upload(); r.Status == 200 {
		t.Fatal("session revoked")
	}
}
