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
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type mediaUploadGateway struct {
	*uploadGatewayStub
	state string
}

func (g *mediaUploadGateway) CallVerified(_ context.Context, name string, args map[string]any, p project.Principal, scope string) (any, int, error) {
	if name == "project.creation_space" {
		if scope != "" || !p.Valid() || len(args) != 1 || args["action"] != "lookup" {
			g.t.Fatal("wrong lookup")
		}
		pid := g.in.Source.ProjectID
		if g.state == "wrongSpace" {
			pid = uuid.Must(uuid.NewV7()).String()
		}
		return map[string]any{"structuredContent": map[string]any{"state": "ready", "project_id": pid}}, 200, nil
	}
	key, id := "project_id", g.in.Source.ProjectID
	if g.in.Source.WorldDraftID != "" {
		key, id = "world_draft_id", g.in.Source.WorldDraftID
	}
	if name != "artifact.write" || scope != "" || !p.Valid() || args[key] != id {
		g.t.Fatal("wrong authority")
	}
	hit := dashboardMediaReceipt{Status: "hit", ArtifactID: "vfa1_" + g.u.VersionID, SHA256: g.in.SHA256, Size: g.in.Size, MIME: g.in.MIME}
	result := dashboardMediaReceipt{Status: g.state}
	switch args["mode"] {
	case "prepare_media":
		if len(args) != 6 || args["write_id"] != g.in.WriteID || args["sha256"] != g.in.SHA256 || args["size"] != g.in.Size || args["mime"] != g.in.MIME {
			g.t.Fatal("wrong intent")
		}
		g.prepares++
		switch g.state {
		case "prepared":
			result.UploadID = g.u.UploadID
			result.ContentPath = g.u.ContentPath
		case "ready":
			result.UploadID = g.u.UploadID
		case "hit":
			result = hit
		}
	case "commit_media":
		if args["upload_id"] != g.u.UploadID || len(args) != 3 || !g.stored {
			g.t.Fatal("wrong commit")
		}
		g.commits++
		result = hit
	default:
		g.t.Fatal("unexpected legacy fallback")
	}
	if g.badPath {
		result.ContentPath = "https://invalid.example/"
	}
	return map[string]any{"structuredContent": result}, 200, nil
}

func TestDashboardMediaUploadRecovery(t *testing.T) {
	for _, app := range []string{"project", "tela", "image-mcp", "video-mcp", "speech-mcp"} {
		t.Run(app, func(t *testing.T) { checkDashboardMediaUploadRecovery(t, app) })
	}
}
func checkDashboardMediaUploadRecovery(t *testing.T, app string) {
	states := []string{"hit", "pending", "ambiguous", "ready", "prepared", "badPath", "revoked", "wrongApp"}
	creation := app == "image-mcp" || app == "video-mcp" || app == "speech-mcp"
	if creation {
		states = append(states, "wrongSpace", "wrongType", "tooLarge", "wrongGrant")
	}
	for _, state := range states {
		t.Run(state, func(t *testing.T) {
			f, _, source, stub, data := uploadFixture(t)
			if creation && state != "wrongGrant" {
				capability := strings.TrimSuffix(app, "-mcp") + ".creation"
				source.binding.Grants = append(source.binding.Grants, capability)
				source.binding.Declaration.Dashboard.OptionalCapabilities = []string{capability}
			}
			source.binding.AppID = app
			if state == "wrongApp" {
				source.binding.AppID = "world"
			}
			source.binding.Declaration.AppID = source.binding.AppID
			ctx, actor, _ := f.service.begin(t.Context(), "test-session")
			launch, err := f.service.resolver.Open(ctx, actor, f.installation.InstallationID)
			if err != nil {
				t.Fatal(err)
			}
			session := launch.DashboardSessionID
			g := &mediaUploadGateway{stub, state}
			g.in.Mode = "prepare_media"
			g.in.MIME = "image/png"
			if app == "speech-mcp" {
				g.in.MIME = "audio/wav"
			}
			g.in.Source = project.Source{Kind: "user_import", ProjectID: uuid.Must(uuid.NewV7()).String()}
			if state == "wrongType" {
				g.in.MIME = "audio/wav"
				if app == "speech-mcp" {
					g.in.MIME = "image/png"
				}
			}
			if state == "tooLarge" {
				g.in.Size = 21 << 20
				if app == "speech-mcp" {
					g.in.Size = 2<<20 + 1
				}
			}
			if state == "wrongSpace" || state == "wrongType" || state == "tooLarge" || state == "wrongGrant" {
				out := f.service.PrepareContentUpload(ctx, "test-session", session, g.in, g)
				if out.Status == 200 || g.prepares != 0 {
					t.Fatal(out.Status, g.prepares)
				}
				return
			}
			if state == "ready" {
				g.stored = true
			}
			if state == "badPath" {
				g.state = "prepared"
				g.badPath = true
			}
			if state == "revoked" {
				g.state = "prepared"
				g.afterTransfer = func() { source.binding.Grants = nil }
			}
			out := f.service.PrepareContentUpload(ctx, "test-session", session, g.in, g)
			if state == "badPath" || state == "wrongApp" {
				if out.Status == 200 || g.transfers != 0 || state == "wrongApp" && g.prepares != 0 {
					t.Fatal(out.Status, g.prepares)
				}
				return
			}
			var receipt dashboardMediaReceipt
			if out.Status != 200 || json.Unmarshal(out.Data, &receipt) != nil || strings.Contains(string(out.Data), g.u.UploadID) || strings.Contains(string(out.Data), "/v2/artifacts/") {
				t.Fatal(out.Status, string(out.Data))
			}
			if g.state == "prepared" {
				if receipt.ContentPath != "/studio/dashboards/"+session+"/uploads/"+g.in.WriteID || receipt.Status != "prepared" {
					t.Fatal(receipt)
				}
				out = f.service.UploadContent(ctx, "test-session", session, g.in, bytes.NewReader(data), int64(len(data)), g)
				if state == "revoked" {
					if out.Status == 200 || g.commits != 0 {
						t.Fatal("revoked session committed")
					}
					return
				}
				if g.transfers != 1 || g.commits != 1 || out.Status != 200 {
					t.Fatal(g.transfers, g.commits, out.Status)
				}
				receipt = dashboardMediaReceipt{}
				if err = json.Unmarshal(out.Data, &receipt); err != nil {
					t.Fatal(err)
				}
			} else if g.transfers != 0 {
				t.Fatal("unexpected PUT")
			}
			if state == "pending" || state == "ambiguous" {
				if receipt != (dashboardMediaReceipt{Status: state}) || g.commits != 0 {
					t.Fatal(receipt)
				}
				return
			}
			if receipt.Status != "hit" || receipt.ArtifactID != "vfa1_"+g.u.VersionID || receipt.ContentPath != "" || receipt.UploadID != "" || receipt.SHA256 != g.in.SHA256 {
				t.Fatal(receipt)
			}
			if state == "ready" && g.commits != 1 {
				t.Fatal("did not recover")
			}
			if state == "hit" {
				unread := bytes.NewReader(data)
				out = f.service.UploadContent(ctx, "test-session", session, g.in, unread, int64(len(data)), g)
				if out.Status != 200 || unread.Len() != len(data) || g.transfers != 0 || g.commits != 0 {
					t.Fatal("duplicate transfer")
				}
			}
		})
	}
}

type publishedMediaStub struct{ *contentGatewayStub }

func (g publishedMediaStub) PublishedMedia(_ context.Context, p project.Principal, a project.Access, id string) (project.ContentVersion, int, error) {
	if a != g.input.Access || p.OrganizationID != g.version.OrganizationID || id != "vfa1_"+g.input.Ref.VersionID {
		g.t.Fatal("changed read request")
	}
	g.calls++
	return g.version, 200, nil
}
func TestDashboardMediaRead(t *testing.T) {
	t.Run("photocraft", func(t *testing.T) { testDashboardMediaRead(t, "photocraft") })
	t.Run("project", func(t *testing.T) { testDashboardMediaRead(t, "project") })
	t.Run("world", func(t *testing.T) { testDashboardMediaRead(t, "world") })
}
func testDashboardMediaRead(t *testing.T, app string) {
	f, _, source, stub := contentFixture(t)
	source.binding.AppID = app
	source.binding.Declaration.AppID = app
	ctx, actor, _ := f.service.begin(t.Context(), "test-session")
	launch, err := f.service.resolver.Open(ctx, actor, f.installation.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	session := launch.DashboardSessionID
	g := publishedMediaStub{stub}
	g.version.MIME = "image/png"
	g.version.Source = project.Source{Kind: "task_output", ProjectID: g.input.Access.ProjectID}
	id := "vfa1_" + g.input.Ref.VersionID
	fields := map[string]any{"artifact_id": id, "project_id": g.input.Access.ProjectID, "revision_id": g.input.Access.RevisionID, "mode": "download"}
	if app == "world" {
		g.input.Access = project.Access{WorldDraftID: g.input.Access.ProjectID, WorldDraftRevisionID: g.input.Access.RevisionID}
		g.version.Source = project.Source{Kind: "user_import", WorldDraftID: g.input.Access.WorldDraftID}
		g.version.CreatedBy = actor.UserID
		fields = map[string]any{"artifact_id": id, "world_draft_id": g.input.Access.WorldDraftID, "world_draft_revision_id": g.input.Access.WorldDraftRevisionID, "mode": "download"}
	}
	raw, _ := json.Marshal(fields)
	in, err := DecodeDashboardContent(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{"content_ref", "access", "user_id", "world_draft_id", "content_path"} {
		if app == "world" && extra == "world_draft_id" {
			extra = "project_id"
		}
		fields[extra] = id
		invalid, _ := json.Marshal(fields)
		if _, err := DecodeDashboardContent(bytes.NewReader(invalid)); err == nil {
			t.Fatal("mixed read", extra)
		}
		delete(fields, extra)
	}
	out := f.service.ReadContent(ctx, "test-session", session, in, g)
	var v dashboardMediaReceipt
	prefix := "/studio/dashboards/" + session + "/content/"
	if out.Status != 200 || json.Unmarshal(out.Data, &v) != nil || v.ArtifactID != id || !strings.HasPrefix(v.ContentPath, prefix) || strings.Contains(string(out.Data), g.input.Ref.StoreID) {
		t.Fatal(out.Status, string(out.Data))
	}
	handle := strings.TrimPrefix(v.ContentPath, prefix)
	resp, result := f.service.DownloadContent(ctx, "test-session", session, handle, g)
	if result.Status != 200 {
		t.Fatal(result.Status)
	}
	resp.Body.Close()
	in.Mode = "metadata"
	out = f.service.ReadContent(ctx, "test-session", session, in, g)
	if out.Status != 200 || strings.Contains(string(out.Data), "content_path") {
		t.Fatal(out.Status)
	}
	if app == "photocraft" {
		legacy := g.input
		legacy.Mode, legacy.Representation = "download", "thumbnail-320-v1"
		if resp := f.service.ReadContent(ctx, "test-session", session, legacy, g); resp.Status != 403 {
			t.Fatal("legacy representation", resp.Status)
		}
		for _, mt := range []string{"video/mp4", "audio/wav", "image/svg+xml"} {
			g.version.MIME = mt
			if resp := f.service.ReadContent(ctx, "test-session", session, in, g); resp.Status != 403 {
				t.Fatal("non-raster allowed", mt, resp.Status)
			}
		}
		g.version.MIME = "image/png"
		draft := in
		draft.Access = project.Access{WorldDraftID: in.Access.ProjectID, WorldDraftRevisionID: in.Access.RevisionID}
		if resp := f.service.ReadContent(ctx, "test-session", session, draft, g); resp.Status != 403 {
			t.Fatal("draft exposed", resp.Status)
		}
	}
	g.version.VersionID = uuid.Must(uuid.NewV7()).String()
	if out = f.service.ReadContent(ctx, "test-session", session, in, g); out.Status == 200 {
		t.Fatal("wrong media version")
	}
	source.binding.Grants = nil
	if _, out = f.service.DownloadContent(ctx, "test-session", session, handle, g); out.Status == 200 || g.transfers != 1 {
		t.Fatal("revoked handle")
	}
}

func (g *mediaUploadGateway) PutProjectMedia(ctx context.Context, p project.Principal, pid, uploadID string, body io.Reader, n int64) (*http.Response, int, error) {
	if pid != g.in.Source.ProjectID || uploadID != g.u.UploadID {
		g.t.Fatal("incorrect transfer target")
	}
	return g.Transfer(ctx, p, "PUT", g.u.ContentPath, "", body, n)
}

func (g *mediaUploadGateway) PutDraftMedia(ctx context.Context, p project.Principal, draft, id string, body io.Reader, n int64) (*http.Response, int, error) {
	if draft != g.in.Source.WorldDraftID || id != g.u.UploadID {
		g.t.Fatal("wrong draft")
	}
	return g.Transfer(ctx, p, "PUT", g.u.ContentPath, "", body, n)
}
func (g *mediaUploadGateway) DraftImportVersion(ctx context.Context, p project.Principal, draft, id string) (project.ContentVersion, int, error) {
	if draft != g.in.Source.WorldDraftID || id != "vfa1_"+g.u.VersionID {
		g.t.Fatal("wrong version")
	}
	v := g.version
	v.CreatedBy = p.SubjectID
	v.OrganizationID = p.OrganizationID
	return v, 200, nil
}

func TestDashboardMediaDraftRecovery(t *testing.T) {
	for _, state := range []string{"prepared", "ready", "hit", "wrongDraft"} {
		t.Run(state, func(t *testing.T) {
			f, session, _, stub, data := uploadFixture(t)
			g := &mediaUploadGateway{stub, state}
			g.in.Mode = "prepare_media"
			g.in.MIME = "image/png"
			g.version.MIME = g.in.MIME
			if state == "ready" {
				g.stored = true
			}
			if state == "wrongDraft" {
				g.state = "hit"
				g.version.Source.WorldDraftID = uuid.Must(uuid.NewV7()).String()
			}
			out := f.service.PrepareContentUpload(t.Context(), "test-session", session, g.in, g)
			if state == "wrongDraft" {
				if out.Status == 200 {
					t.Fatal("cross draft")
				}
				return
			}
			if state == "prepared" {
				if out.Status != 200 || strings.Contains(string(out.Data), "/v2/") {
					t.Fatal(out.Status)
				}
				out = f.service.UploadContent(t.Context(), "test-session", session, g.in, bytes.NewReader(data), int64(len(data)), g)
			}
			var reply struct {
				Version project.ContentVersion
				ID      string `json:"artifact_id"`
			}
			if out.Status != 200 || json.Unmarshal(out.Data, &reply) != nil || reply.ID != "vfa1_"+g.u.VersionID || reply.Version.ContentRef != g.version.ContentRef || reply.Version.Source != g.in.Source || strings.Contains(string(out.Data), g.u.UploadID) {
				t.Fatal(out.Status, string(out.Data))
			}
			if state == "prepared" && g.transfers != 1 || state != "prepared" && g.transfers != 0 {
				t.Fatal(g.transfers)
			}
		})
	}
}

func TestVideoReferenceArtifact(t *testing.T) {
	for _, state := range []string{"hit", "prepared", "ready", "pending", "ambiguous", "identity", "wrongType", "tooLarge", "length"} {
		t.Run(state, func(t *testing.T) {
			f, _, _, stub, data := uploadFixture(t)
			ctx, actor, _ := f.service.begin(t.Context(), "test-session")
			g := &mediaUploadGateway{stub, state}
			g.in.Mode = "prepare_media"
			g.in.MIME = "video/mp4"
			g.in.Source = project.Source{Kind: "user_import", ProjectID: uuid.Must(uuid.NewV7()).String()}
			scope := strings.Join([]string{actor.StationID, actor.OrganizationID, actor.UserID}, ":")
			switch state {
			case "identity":
				scope += "other"
			case "wrongType":
				g.in.MIME = "audio/wav"
			case "tooLarge":
				g.in.MIME = "image/png"
				g.in.Size = 10<<20 + 1
			case "length":
				g.in.Size++
			case "ready":
				g.stored = true
			}
			raw, _ := json.Marshal(g.in)
			run := func(body io.Reader) Result {
				return f.service.VideoReference(ctx, "test-session", scope, bytes.NewReader(raw), body, int64(len(data)), g)
			}
			if state == "prepared" {
				out := run(nil)
				if out.Status != 200 || !strings.Contains(string(out.Data), VideoReferencePath) || g.transfers != 0 {
					t.Fatal("prepare", out.Status)
				}
			}
			body := bytes.NewReader(data)
			out := run(body)
			switch state {
			case "identity", "wrongType", "tooLarge", "length":
				if out.Status == 200 || g.prepares != 0 || body.Len() != len(data) {
					t.Fatal("invalid request reached storage")
				}
			default:
				if out.Status != 200 || strings.Contains(string(out.Data), g.u.UploadID) || (g.transfers == 1) != (state == "prepared") || (g.commits == 1) != (state == "prepared" || state == "ready") || state != "prepared" && body.Len() != len(data) {
					t.Fatal(out.Status, g.transfers, g.commits)
				}
			}
		})
	}
}
