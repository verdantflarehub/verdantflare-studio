package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const DashboardContentLimit = int64(1 << 30)

type DashboardContentGateway interface {
	CallVerified(context.Context, string, map[string]any, project.Principal, string) (any, int, error)
	Transfer(context.Context, project.Principal, string, string, string, io.Reader, int64) (*http.Response, int, error)
}

type DashboardContentInput struct {
	VideoRole      string             `json:"-"`
	VideoTask      string             `json:"-"`
	MusicTask      string             `json:"-"`
	TelaTask       string             `json:"-"`
	TelaRole       string             `json:"-"`
	MediaID        string             `json:"-"`
	Representation string             `json:"representation,omitempty"`
	Mode           string             `json:"mode"`
	Ref            project.ContentRef `json:"content_ref"`
	Access         project.Access     `json:"access"`
}

func DecodeDashboardContent(body io.Reader) (DashboardContentInput, error) {
	var in DashboardContentInput
	raw, err := io.ReadAll(io.LimitReader(body, 4097))
	if err != nil || len(raw) > 4096 {
		return in, dashboard.ErrDenied
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return in, dashboard.ErrDenied
	}
	if _, ok := fields["project_video_run_id"]; ok {
		var req struct {
			Mode     string `json:"mode"`
			Run      string `json:"project_video_run_id"`
			Project  string `json:"project_id"`
			Revision string `json:"project_revision_id"`
		}
		if strictjson.Decode(bytes.NewReader(raw), 4096, &req) != nil || (req.Mode != "download" && req.Mode != "metadata") || !project.ValidID(req.Project) || !project.ValidID(req.Revision) || (!mcp.DashboardVideoTask(req.Run) && !videoOrderID.MatchString(req.Run)) {
			return in, dashboard.ErrDenied
		}
		return DashboardContentInput{Mode: req.Mode, VideoTask: req.Run, Access: project.Access{ProjectID: req.Project, RevisionID: req.Revision}}, nil
	}
	if _, ok := fields["video_task_id"]; ok {
		var req struct {
			Mode    string `json:"mode"`
			ID      string `json:"artifact_id"`
			Project string `json:"project_id"`
			Task    string `json:"video_task_id"`
			Role    string `json:"video_role,omitempty"`
		}
		if strictjson.Decode(bytes.NewReader(raw), 4096, &req) != nil {
			return in, dashboard.ErrDenied
		}
		in = DashboardContentInput{Mode: req.Mode, MediaID: req.ID, VideoTask: req.Task, VideoRole: req.Role, Access: project.Access{ProjectID: req.Project}}
		if !in.validVideoMedia() {
			return in, dashboard.ErrDenied
		}
		return in, nil
	}
	if _, ok := fields["music_task_id"]; ok {
		var req struct {
			Mode    string `json:"mode"`
			ID      string `json:"artifact_id"`
			Project string `json:"project_id"`
			Task    string `json:"music_task_id"`
		}
		if len(fields) != 4 || strictjson.Decode(bytes.NewReader(raw), 4096, &req) != nil {
			return in, dashboard.ErrDenied
		}
		in = DashboardContentInput{Mode: req.Mode, MediaID: req.ID, MusicTask: req.Task, Access: project.Access{ProjectID: req.Project}}
		if !in.validMusicMedia() {
			return in, dashboard.ErrDenied
		}
		return in, nil
	}
	if _, ok := fields["tela_task_id"]; ok {
		var req struct {
			Mode    string `json:"mode"`
			ID      string `json:"artifact_id"`
			Project string `json:"project_id"`
			Task    string `json:"tela_task_id"`
			Role    string `json:"role"`
		}
		if len(fields) != 5 || strictjson.Decode(bytes.NewReader(raw), 4096, &req) != nil {
			return in, dashboard.ErrDenied
		}
		in = DashboardContentInput{Mode: req.Mode, MediaID: req.ID, Access: project.Access{ProjectID: req.Project}, TelaTask: req.Task, TelaRole: req.Role}
		if !in.validTelaMedia() {
			return in, dashboard.ErrDenied
		}
		return in, nil
	}
	if _, ok := fields["artifact_id"]; ok {
		var fixed struct {
			Mode            string `json:"mode"`
			ArtifactID      string `json:"artifact_id"`
			ProjectID       string `json:"project_id,omitempty"`
			RevisionID      string `json:"revision_id,omitempty"`
			DraftID         string `json:"world_draft_id,omitempty"`
			DraftRevisionID string `json:"world_draft_revision_id,omitempty"`
		}
		if len(fields) != 4 || strictjson.Decode(bytes.NewReader(raw), 4096, &fixed) != nil {
			return in, dashboard.ErrDenied
		}
		in = DashboardContentInput{Mode: fixed.Mode, MediaID: fixed.ArtifactID, Access: project.Access{ProjectID: fixed.ProjectID, RevisionID: fixed.RevisionID, WorldDraftID: fixed.DraftID, WorldDraftRevisionID: fixed.DraftRevisionID}}
		if !in.validFixedMedia() {
			return in, dashboard.ErrDenied
		}
		return in, nil
	}
	if strictjson.Decode(bytes.NewReader(raw), 4096, &in) != nil || !in.Ref.Valid() || !slices.Contains([]string{"metadata", "text", "download"}, in.Mode) {
		return in, dashboard.ErrDenied
	}
	if in.Representation != "" && (in.Mode != "download" || !validRepresentation(in.Representation)) {
		return in, dashboard.ErrDenied
	}
	a := in.Access
	noDraft := a.WorldDraftID == "" && a.WorldDraftRevisionID == ""
	projectScope := noDraft && project.ValidID(a.ProjectID) && project.ValidID(a.RevisionID) && a.AssetID == "" && a.AssetVersionID == ""
	assetScope := noDraft && project.ValidID(a.AssetID) && project.ValidID(a.AssetVersionID) && a.ProjectID == "" && a.RevisionID == ""
	draftScope := project.ValidID(a.WorldDraftID) && project.ValidID(a.WorldDraftRevisionID) && a.ProjectID == "" && a.RevisionID == "" && a.AssetID == "" && a.AssetVersionID == ""
	if !projectScope && !assetScope && !draftScope {
		return in, dashboard.ErrDenied
	}
	return in, nil
}

func (d *Dashboards) contentBegin(ctx context.Context, token, sessionID string) (context.Context, dashboard.Actor, dashboard.Launch, Result) {
	return d.contentBeginCapability(ctx, token, sessionID, "artifact.read")
}

func (d *Dashboards) contentBeginCapability(ctx context.Context, token, sessionID, capability string) (context.Context, dashboard.Actor, dashboard.Launch, Result) {
	return d.contentBeginForApp(ctx, token, sessionID, func(string) string { return capability })
}

func (d *Dashboards) contentBeginForApp(ctx context.Context, token, sessionID string, required func(string) string) (context.Context, dashboard.Actor, dashboard.Launch, Result) {
	ctx, actor, result := d.begin(ctx, token)
	if result.Status != 200 {
		return ctx, actor, dashboard.Launch{}, result
	}
	ctx = context.WithValue(ctx, dashboardAPIRequestKey{}, true)
	launch, err := d.resolver.Inspect(ctx, actor, sessionID)
	if err != nil {
		return ctx, actor, launch, dashboardError(err, result.RequestID)
	}
	if !slices.Contains(launch.GrantedCapabilities, required(launch.AppID)) {
		return ctx, actor, launch, dashboardError(dashboard.ErrDenied, result.RequestID)
	}
	return ctx, actor, launch, result
}

func contentFailure(status int, requestID string) Result {
	code := "CONTENT_UNAVAILABLE"
	switch status {
	case 400:
		code = "INVALID_CONTENT_REQUEST"
	case 401, 403:
		status, code = 403, "CONTENT_DENIED"
	case 404:
		code = "CONTENT_NOT_FOUND"
	case 409:
		code = "CONTENT_NOT_READY"
	case 415:
		code = "UNSUPPORTED_MEDIA"
	case 429:
		code = "RATE_LIMITED"
	case 422:
		code = "CONTENT_TOO_LARGE"
	case 413:
		code = "CONTENT_TOO_LARGE"
	default:
		status = 503
	}
	out := Error(status, code)
	out.RequestID = requestID
	return out
}

var contentHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (d *Dashboards) ReadContent(ctx context.Context, token, sessionID string, in DashboardContentInput, gateway DashboardContentGateway) Result {
	if in.VideoTask != "" || in.VideoRole != "" {
		return d.readVideoMedia(ctx, token, sessionID, in, gateway)
	}
	if in.MusicTask != "" {
		return d.readMusicMedia(ctx, token, sessionID, in, gateway)
	}
	if in.TelaTask != "" || in.TelaRole != "" {
		return d.readTelaMedia(ctx, token, sessionID, in, gateway)
	}
	if in.MediaID != "" {
		return d.readFixedMedia(ctx, token, sessionID, in, gateway)
	}
	encoded, err := json.Marshal(in)
	if err != nil {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	if _, err := DecodeDashboardContent(bytes.NewReader(encoded)); err != nil {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	if in.Representation != "" {
		return d.DescribeMedia(ctx, token, sessionID, in, gateway)
	}
	ctx, actor, launch, result := d.contentBegin(ctx, token, sessionID)
	if result.Status != 200 {
		return result
	}
	if launch.AppID == "video-refvsr" || launch.AppID == "tela" || launch.AppID == "photocraft" || launch.AppID == "music-mcp" || launch.AppID == "video-mcp" {
		return contentFailure(403, result.RequestID)
	}
	if gateway == nil {
		return contentFailure(503, result.RequestID)
	}
	var args map[string]any
	_ = json.Unmarshal(encoded, &args)
	principal := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: result.RequestID}
	value, status, err := gateway.CallVerified(ctx, "artifact.read", args, principal, in.Access.ProjectID)
	if err != nil || status != 200 {
		return contentFailure(status, result.RequestID)
	}
	data, err := json.Marshal(value)
	if err != nil || len(data) > 4<<20 {
		return contentFailure(503, result.RequestID)
	}
	var wrapper struct {
		IsError bool            `json:"isError"`
		Content json.RawMessage `json:"structuredContent"`
	}
	if json.Unmarshal(data, &wrapper) != nil || len(wrapper.Content) == 0 {
		return contentFailure(503, result.RequestID)
	}
	if wrapper.IsError {
		var failure struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(wrapper.Content, &failure)
		statuses := map[string]int{"INVALID_ARGUMENT": 400, "PERMISSION_DENIED": 403, "NOT_FOUND": 404, "CONTENT_NOT_READY": 409}
		return contentFailure(statuses[failure.Code], result.RequestID)
	}
	var content struct {
		Mode    string                 `json:"mode"`
		Version project.ContentVersion `json:"version"`
		Text    *string                `json:"text,omitempty"`
		Path    string                 `json:"content_path,omitempty"`
	}
	if strictjson.Decode(bytes.NewReader(wrapper.Content), 4<<20, &content) != nil {
		return contentFailure(503, result.RequestID)
	}
	v := content.Version
	mt, _, mimeErr := mime.ParseMediaType(v.MIME)
	if content.Mode != in.Mode || v.ContentRef != in.Ref || v.SchemaVersion != 2 || v.OrganizationID != actor.OrganizationID || v.Size < 0 || !contentHash.MatchString(v.SHA256) || mimeErr != nil {
		return contentFailure(503, result.RequestID)
	}
	if in.Mode == "text" {
		if content.Text == nil || int64(len(*content.Text)) != v.Size || v.Size > 1<<20 || !utf8.ValidString(*content.Text) || !(strings.HasPrefix(mt, "text/") || mt == "application/json" || strings.HasSuffix(mt, "+json")) {
			return contentFailure(503, result.RequestID)
		}
		hash := sha256.Sum256([]byte(*content.Text))
		if hex.EncodeToString(hash[:]) != v.SHA256 {
			return contentFailure(503, result.RequestID)
		}
	} else if content.Text != nil {
		return contentFailure(503, result.RequestID)
	}
	if in.Mode == "download" && v.Size > DashboardContentLimit {
		return contentFailure(413, result.RequestID)
	}
	var window []int64
	if launch.AppID == "project" && in.Mode == "metadata" && in.Access.RevisionID != "" {
		window = attachedVideoWindow(ctx, gateway, principal, in.Access.ProjectID, v)
	}
	if _, err := d.resolver.Inspect(ctx, actor, sessionID); err != nil {
		return dashboardError(err, result.RequestID)
	}
	if in.Mode == "download" {
		id, err := d.content.Add(dashboard.ContentHandle{Actor: actor, SessionID: sessionID, Version: v, Access: in.Access, ExpiresAt: launch.ExpiresAt})
		if err != nil {
			return dashboardError(err, result.RequestID)
		}
		content.Path = "/studio/dashboards/" + sessionID + "/content/" + id
	} else {
		content.Path = ""
	}
	if len(window) > 0 {
		result.Data, _ = json.Marshal(map[string]any{"mode": in.Mode, "version": v, "video_window": window})
	} else {
		result.Data, _ = json.Marshal(content)
	}
	return result
}

func (d *Dashboards) DownloadContent(ctx context.Context, token, sessionID, handle string, gateway DashboardContentGateway) (*http.Response, Result) {
	ctx, actor, launch, result := d.contentBegin(ctx, token, sessionID)
	if result.Status != 200 {
		return nil, result
	}
	item, err := d.content.Get(actor, sessionID, handle)
	if err != nil {
		return nil, dashboardError(err, result.RequestID)
	}
	if gateway == nil {
		return nil, contentFailure(503, result.RequestID)
	}
	v, a := item.Version, item.Access
	q := url.Values{"store_id": {v.StoreID}, "artifact_id": {v.ArtifactID}}
	if a.ProjectID != "" {
		q.Set("project_id", a.ProjectID)
		q.Set("project_revision_id", a.RevisionID)
	}
	if a.AssetID != "" {
		q.Set("asset_id", a.AssetID)
		q.Set("asset_version_id", a.AssetVersionID)
	}
	if a.WorldDraftID != "" {
		q.Set("world_draft_id", a.WorldDraftID)
		q.Set("world_draft_revision_id", a.WorldDraftRevisionID)
	}
	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: result.RequestID}
	var checkTela func() Result
	if launch.AppID == "tela" || item.TelaTask != "" {
		reader, ok := gateway.(telaMediaReader)
		if !ok || launch.AppID != "tela" || item.TelaTask == "" {
			return nil, contentFailure(403, result.RequestID)
		}
		checkTela = func() Result {
			current, rev, status, err := reader.TelaMedia(ctx, p, a, item.TelaTask, item.TelaRole, "vfa1_"+v.VersionID)
			if err != nil || status != 200 {
				return contentFailure(status, result.RequestID)
			}
			if rev != a.RevisionID || current.ContentRef != v.ContentRef || current.SHA256 != v.SHA256 || current.MIME != v.MIME || current.Size != v.Size {
				return contentFailure(403, result.RequestID)
			}
			return result
		}
		if out := checkTela(); out.Status != 200 {
			return nil, out
		}
	}
	var resp *http.Response
	var status int
	if launch.AppID == "video-mcp" || item.VideoTask != "" || item.VideoRole != "" {
		reader, ok := gateway.(videoMediaReader)
		projectVideo := launch.AppID == "project" && item.VideoRole == ""
		if projectVideo {
			item.VideoTask = projectVideoTask(ctx, gateway, p, a, item.VideoTask)
		}
		if !ok || (!projectVideo && !videoRoleAllowed(launch.AppID, item.VideoRole)) || item.VideoTask == "" {
			return nil, contentFailure(403, result.RequestID)
		}
		resp, status, err = reader.DownloadVideoMedia(ctx, p, a.ProjectID, item.VideoTask, item.VideoRole, v)
	} else if launch.AppID == "music-mcp" || item.MusicTask != "" {
		reader, ok := gateway.(musicMediaReader)
		if !ok || launch.AppID != "music-mcp" || item.MusicTask == "" {
			return nil, contentFailure(403, result.RequestID)
		}
		resp, status, err = reader.DownloadMusicMedia(ctx, p, a.ProjectID, item.MusicTask, v)
	} else {
		resp, status, err = gateway.Transfer(ctx, p, "GET", "/v2/artifacts/"+v.VersionID+"/content", q.Encode(), nil, 0)
	}
	if err != nil {
		return nil, contentFailure(status, result.RequestID)
	}
	if status != 200 {
		resp.Body.Close()
		return nil, contentFailure(status, result.RequestID)
	}
	mt, _, parseErr := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	wantMT, _, _ := mime.ParseMediaType(v.MIME)
	if resp.ContentLength != v.Size || resp.ContentLength > DashboardContentLimit || parseErr != nil || mt != wantMT || resp.Header.Get("Content-Encoding") != "" {
		resp.Body.Close()
		return nil, contentFailure(503, result.RequestID)
	}
	// Task ownership or the selected output may change while Artifact opens the stream.
	if checkTela != nil {
		if out := checkTela(); out.Status != 200 {
			resp.Body.Close()
			return nil, out
		}
	}
	if _, err := d.resolver.Inspect(ctx, actor, sessionID); err != nil {
		resp.Body.Close()
		return nil, dashboardError(err, result.RequestID)
	}
	return resp, result
}

func (in DashboardContentInput) validFixedMedia() bool {
	id, ok := strings.CutPrefix(in.MediaID, "vfa1_")
	a := in.Access
	return ok && project.ValidID(id) && in.Representation == "" && in.Ref == (project.ContentRef{}) && (in.Mode == "metadata" || in.Mode == "download") && (project.ValidID(a.ProjectID) && project.ValidID(a.RevisionID) && a == (project.Access{ProjectID: a.ProjectID, RevisionID: a.RevisionID}) || project.ValidID(a.WorldDraftID) && project.ValidID(a.WorldDraftRevisionID) && a == (project.Access{WorldDraftID: a.WorldDraftID, WorldDraftRevisionID: a.WorldDraftRevisionID}))
}

type publishedMediaReader interface {
	PublishedMedia(context.Context, project.Principal, project.Access, string) (project.ContentVersion, int, error)
}

func (d *Dashboards) readFixedMedia(ctx context.Context, token, session string, in DashboardContentInput, g DashboardContentGateway) Result {
	if !in.validFixedMedia() {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	ctx, actor, launch, out := d.contentBegin(ctx, token, session)
	if out.Status != 200 {
		return out
	}
	expectedApp := "project"
	if in.Access.WorldDraftID != "" {
		expectedApp = "world"
	}
	if launch.AppID != expectedApp && !(launch.AppID == "photocraft" && in.Access.ProjectID != "") {
		return contentFailure(403, out.RequestID)
	}
	reader, ok := g.(publishedMediaReader)
	if !ok {
		return contentFailure(503, out.RequestID)
	}
	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	v, status, err := reader.PublishedMedia(ctx, p, in.Access, in.MediaID)
	if err != nil || status != 200 {
		return contentFailure(status, out.RequestID)
	}
	mt, _, err := mime.ParseMediaType(v.MIME)
	kind, _, _ := strings.Cut(mt, "/")
	if launch.AppID == "photocraft" && !slices.Contains([]string{"image/png", "image/jpeg", "image/webp"}, mt) {
		return contentFailure(403, out.RequestID)
	}
	if err != nil || !slices.Contains([]string{"image", "audio", "video", "model"}, kind) || !v.ContentRef.Valid() || v.SchemaVersion != 2 || v.OrganizationID != p.OrganizationID || v.Source.ProjectID != in.Access.ProjectID || v.Source.WorldDraftID != in.Access.WorldDraftID || in.Access.WorldDraftID != "" && v.CreatedBy != p.SubjectID || "vfa1_"+v.VersionID != in.MediaID || !contentHash.MatchString(v.SHA256) || v.Size <= 0 || v.Size > DashboardContentLimit {
		return contentFailure(503, out.RequestID)
	}
	if _, err = d.resolver.Inspect(ctx, actor, session); err != nil {
		return dashboardError(err, out.RequestID)
	}
	receipt := dashboardMediaReceipt{Status: "hit", ArtifactID: in.MediaID, MIME: v.MIME, SHA256: v.SHA256, Size: v.Size}
	if in.Mode == "download" {
		handle, err := d.content.Add(dashboard.ContentHandle{Actor: actor, SessionID: session, Version: v, Access: in.Access, ExpiresAt: launch.ExpiresAt})
		if err != nil {
			return dashboardError(err, out.RequestID)
		}
		receipt.ContentPath = "/studio/dashboards/" + session + "/content/" + handle
	}
	out.Data, _ = json.Marshal(receipt)
	return out
}
