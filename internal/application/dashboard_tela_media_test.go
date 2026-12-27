package application

import (
	"context"
	"encoding/json"

	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type telaStub struct {
	*contentGatewayStub
	deny          bool
	afterTransfer func()
}

func (g *telaStub) TelaMedia(_ context.Context, p project.Principal, a project.Access, task, role, fixed string) (project.ContentVersion, string, int, error) {
	g.calls++
	if g.transfers > 0 && g.afterTransfer != nil {
		g.afterTransfer()
	}
	if g.deny || !p.Valid() || p.OrganizationID != g.version.OrganizationID || a.ProjectID != g.version.Source.ProjectID || task != "tela-20261225000000-0001" || role != "first" || fixed != "vfa1_"+g.version.VersionID {
		return project.ContentVersion{}, "", 403, project.ErrForbidden
	}
	return g.version, g.input.Access.RevisionID, 200, nil
}
func TestTelaSessionContent(t *testing.T) {
	f, other, source, stub := contentFixture(t)
	stub.version.Source = project.Source{Kind: "user_import", ProjectID: stub.input.Access.ProjectID}
	stub.version.MIME = "image/png"
	g := &telaStub{contentGatewayStub: stub}
	raw := map[string]string{"mode": "download", "tela_task_id": "tela-20261225000000-0001", "role": "first", "project_id": stub.input.Access.ProjectID, "artifact_id": "vfa1_" + stub.version.VersionID}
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
	source.binding.AppID = "tela"
	source.binding.Declaration.AppID = "tela"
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
	for _, change := range []string{"deny", "digest", "revision"} {
		original := *stub
		g.afterTransfer = func() {
			switch change {
			case "deny":
				g.deny = true
			case "digest":
				g.version.SHA256 = strings.Repeat("0", 64)
			case "revision":
				g.input.Access.RevisionID = g.version.VersionID
			}
		}
		g.transfers = 0
		if body, got := f.service.DownloadContent(ctx, "test-session", sid, key, g); got.Status != 403 || body != nil || g.transfers != 1 {
			t.Fatal("stale transfer", change, got.Status)
		}
		*stub = original
		g.afterTransfer = nil
		g.deny = false
	}
	g.deny = true
	if _, got = f.service.DownloadContent(ctx, "test-session", sid, key, g); got.Status != 403 || g.transfers != 1 {
		t.Fatal("revoked read", got.Status)
	}
}
