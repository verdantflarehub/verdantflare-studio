package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const DashboardUploadLimit int64 = 64 << 20

// Closed import-only branch. It does not accept an endpoint, actor, or an
// existing artifact to overwrite. Artifact owns write idempotency and ACLs.
type DashboardUploadRequest struct {
	IntentID string         `json:"intent_id,omitempty"`
	Consent  bool           `json:"consent,omitempty"`
	Mode     string         `json:"mode"`
	WriteID  string         `json:"write_id"`
	Source   project.Source `json:"source"`
	MIME     string         `json:"mime"`
	Size     int64          `json:"size"`
	SHA256   string         `json:"sha256"`
}

type dashboardUpload struct {
	UploadID    string `json:"upload_id"`
	VersionID   string `json:"version_id"`
	ArtifactID  string `json:"artifact_id"`
	State       string `json:"state"`
	ContentPath string `json:"content_path"`
}

func uploadApp(source project.Source) string {
	if source.Kind != "user_import" {
		return ""
	}
	if project.ValidID(source.ProjectID) && source == (project.Source{Kind: "user_import", ProjectID: source.ProjectID}) {
		return "project"
	}
	if project.ValidID(source.WorldDraftID) && source == (project.Source{Kind: "user_import", WorldDraftID: source.WorldDraftID}) {
		return "world"
	}
	return ""
}

func DecodeDashboardUpload(body io.Reader) (DashboardUploadRequest, error) {
	var in DashboardUploadRequest
	raw, err := strictjson.ReadValue(body, 4096)
	if err != nil {
		return in, dashboard.ErrDenied
	}
	var mode struct {
		Mode string `json:"mode"`
	}
	if json.Unmarshal(raw, &mode) != nil {
		return in, dashboard.ErrDenied
	}
	if mode.Mode == "revoke_photo" {
		var cancel struct {
			Mode     string         `json:"mode"`
			Source   project.Source `json:"source"`
			IntentID string         `json:"intent_id"`
		}
		if strictjson.Decode(bytes.NewReader(raw), 4096, &cancel) != nil {
			return in, dashboard.ErrDenied
		}
		in = DashboardUploadRequest{Mode: cancel.Mode, Source: cancel.Source, IntentID: cancel.IntentID}
		if !in.validPhoto() {
			return in, dashboard.ErrDenied
		}
		return in, nil
	}
	if strictjson.Decode(bytes.NewReader(raw), 4096, &in) != nil {
		return in, dashboard.ErrDenied
	}
	if in.validPhoto() {
		return in, nil
	}
	if in.Consent || in.IntentID != "" || (in.Mode != "prepare" && in.Mode != "prepare_media") || !project.ValidID(in.WriteID) ||
		uploadApp(in.Source) == "" ||
		in.Size < 0 || in.Size > DashboardUploadLimit || !contentHash.MatchString(in.SHA256) {
		return in, dashboard.ErrDenied
	}
	mt, _, err := mime.ParseMediaType(in.MIME)
	if err != nil || len(in.MIME) > 256 || ((mt == "application/json" || strings.HasSuffix(mt, "+json")) && in.Size > 4<<20) {
		return in, dashboard.ErrDenied
	}
	if in.Mode == "prepare_media" {
		// Both scopes use the same media receipt with separate authorization.
		kind, _, _ := strings.Cut(mt, "/")
		if in.Size == 0 || (kind != "image" && kind != "audio" && kind != "video" && kind != "model") {
			return in, dashboard.ErrDenied
		}
	}
	return in, nil
}

func uploadCall(ctx context.Context, gateway DashboardContentGateway, p project.Principal, args map[string]any) (json.RawMessage, int) {
	return verifiedUploadCall(ctx, gateway, p, "artifact.write", args)
}

func verifiedUploadCall(ctx context.Context, gateway DashboardContentGateway, p project.Principal, tool string, args map[string]any) (json.RawMessage, int) {
	if gateway == nil {
		return nil, 503
	}
	value, status, err := gateway.CallVerified(ctx, tool, args, p, "")
	if err != nil || status != 200 {
		if status == 200 {
			status = 503
		}
		return nil, status
	}
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 64<<10 {
		return nil, 503
	}
	var wrapper struct {
		IsError bool            `json:"isError"`
		Content json.RawMessage `json:"structuredContent"`
	}
	if json.Unmarshal(raw, &wrapper) != nil || len(wrapper.Content) == 0 {
		return nil, 503
	}
	if wrapper.IsError {
		var failure struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(wrapper.Content, &failure)
		return nil, map[string]int{"INVALID_ARGUMENT": 400, "PERMISSION_DENIED": 403, "NOT_FOUND": 404, "CONTENT_NOT_READY": 409, "IDEMPOTENCY_CONFLICT": 409}[failure.Code]
	}
	return wrapper.Content, 200
}

func (d *Dashboards) prepareUpload(ctx context.Context, token, sessionID string, in DashboardUploadRequest, g DashboardContentGateway) (dashboardUpload, project.Principal, Result) {
	var upload dashboardUpload
	var principal project.Principal
	raw, err := json.Marshal(in)
	if err != nil {
		return upload, principal, Error(400, "INVALID_CONTENT_REQUEST")
	}
	if _, err = DecodeDashboardUpload(bytes.NewReader(raw)); err != nil {
		return upload, principal, Error(400, "INVALID_CONTENT_REQUEST")
	}
	ctx, actor, launch, out := d.contentBeginCapability(ctx, token, sessionID, "artifact.write")
	if out.Status != 200 {
		return upload, principal, out
	}
	if launch.AppID != uploadApp(in.Source) {
		return upload, principal, contentFailure(403, out.RequestID)
	}
	principal = project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	var args map[string]any
	_ = json.Unmarshal(raw, &args)
	data, status := uploadCall(ctx, g, principal, args)
	if status != 200 {
		return upload, principal, contentFailure(status, out.RequestID)
	}
	var reply struct {
		Upload dashboardUpload `json:"upload"`
	}
	if strictjson.Decode(bytes.NewReader(data), 64<<10, &reply) != nil {
		return upload, principal, contentFailure(503, out.RequestID)
	}
	u := reply.Upload
	if !project.ValidID(u.UploadID) || !project.ValidID(u.VersionID) || !project.ValidID(u.ArtifactID) ||
		(u.State != "prepared" && u.State != "committed") || u.ContentPath != "/v2/artifacts/uploads/"+u.UploadID+"/content" {
		return upload, principal, contentFailure(503, out.RequestID)
	}
	if _, err = d.resolver.Inspect(ctx, actor, sessionID); err != nil {
		return upload, principal, dashboardError(err, out.RequestID)
	}
	return u, principal, out
}

func (d *Dashboards) PrepareContentUpload(ctx context.Context, token, sessionID string, in DashboardUploadRequest, g DashboardContentGateway) Result {
	if in.Mode == "prepare_photo" || in.Mode == "revoke_photo" {
		return d.photoTransfer(ctx, token, sessionID, in, nil, g)
	}
	if in.Mode == "prepare_media" {
		return d.mediaUpload(ctx, token, sessionID, in, nil, g)
	}
	u, _, out := d.prepareUpload(ctx, token, sessionID, in, g)
	if out.Status != 200 {
		return out
	}
	u.ContentPath = "/studio/dashboards/" + sessionID + "/uploads/" + in.WriteID
	out.Data, _ = json.Marshal(struct {
		Upload dashboardUpload `json:"upload"`
	}{u})
	return out
}

func (d *Dashboards) UploadContent(ctx context.Context, token, sessionID string, in DashboardUploadRequest, body io.Reader, length int64, g DashboardContentGateway) Result {
	if body == nil || in.Mode == "revoke_photo" || length != in.Size || length < 0 || length > DashboardUploadLimit {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	if in.Mode == "prepare_photo" {
		return d.photoTransfer(ctx, token, sessionID, in, body, g)
	}
	if in.Mode == "prepare_media" {
		return d.mediaUpload(ctx, token, sessionID, in, body, g)
	}
	u, p, out := d.prepareUpload(ctx, token, sessionID, in, g)
	if out.Status != 200 {
		return out
	}
	legacy, scoped := g.(interface {
		PutDraftMedia(context.Context, project.Principal, string, string, io.Reader, int64) (*http.Response, int, error)
		CommitDraftUpload(context.Context, project.Principal, string, string) (project.ContentVersion, int, error)
	})
	scoped = scoped && in.Source.WorldDraftID != ""
	if u.State != "committed" {
		// The original upload id and expected digest are immutable in Artifact.
		var response *http.Response
		var status int
		var err error
		if scoped && length > 0 {
			response, status, err = legacy.PutDraftMedia(ctx, p, in.Source.WorldDraftID, u.UploadID, io.LimitReader(body, length), length)
		} else {
			response, status, err = g.Transfer(ctx, p, "PUT", u.ContentPath, "", io.LimitReader(body, length), length)
		}
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		if err != nil || status != 200 || response == nil || response.StatusCode != 200 {
			if status == 200 {
				status = 503
			}
			return contentFailure(status, out.RequestID)
		}
	}
	ctx, actor, launch, check := d.contentBeginCapability(ctx, token, sessionID, "artifact.write")
	if check.Status != 200 {
		return check
	}
	if actor.OrganizationID != p.OrganizationID || actor.UserID != p.SubjectID || launch.AppID != uploadApp(in.Source) {
		return contentFailure(403, out.RequestID)
	}
	var data json.RawMessage
	var status int
	if scoped {
		v, code, err := legacy.CommitDraftUpload(ctx, p, in.Source.WorldDraftID, u.UploadID)
		if err != nil || code != 200 {
			return contentFailure(code, out.RequestID)
		}
		data, _ = json.Marshal(map[string]any{"version": v})
		status = 200
	} else {
		data, status = uploadCall(ctx, g, p, map[string]any{"mode": "commit", "upload_id": u.UploadID})
	}
	if status != 200 {
		return contentFailure(status, out.RequestID)
	}
	var reply struct {
		Version project.ContentVersion `json:"version"`
	}
	if strictjson.Decode(bytes.NewReader(data), 64<<10, &reply) != nil {
		return contentFailure(503, out.RequestID)
	}
	v := reply.Version
	if !v.ContentRef.Valid() || v.SchemaVersion != 2 || v.OrganizationID != p.OrganizationID || v.CreatedBy != p.SubjectID || v.Source != in.Source ||
		v.Size != in.Size || v.SHA256 != in.SHA256 || v.MIME != in.MIME || v.ArtifactID != u.ArtifactID || v.VersionID != u.VersionID {
		return contentFailure(503, out.RequestID)
	}
	if _, err := d.resolver.Inspect(ctx, actor, sessionID); err != nil {
		return dashboardError(err, out.RequestID)
	}
	out.Data = data
	return out
}
