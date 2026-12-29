package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type projectMediaWriter interface {
	PutProjectMedia(context.Context, project.Principal, string, string, io.Reader, int64) (*http.Response, int, error)
}

type draftMediaWriter interface {
	PutDraftMedia(context.Context, project.Principal, string, string, io.Reader, int64) (*http.Response, int, error)
	DraftImportVersion(context.Context, project.Principal, string, string) (project.ContentVersion, int, error)
}

type dashboardMediaReceipt struct {
	Status      string `json:"status"`
	ArtifactID  string `json:"artifact_id,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Size        int64  `json:"size,omitempty"`
	MIME        string `json:"mime,omitempty"`
	UploadID    string `json:"upload_id,omitempty"`
	ContentPath string `json:"content_path,omitempty"`
}

func mediaUploadReceipt(raw []byte, in DashboardUploadRequest, commit bool) (dashboardMediaReceipt, bool) {
	var v dashboardMediaReceipt
	if strictjson.Decode(bytes.NewReader(raw), 64<<10, &v) != nil {
		return v, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || commit && v.Status != "hit" {
		return v, false
	}
	switch v.Status {
	case "hit":
		id, ok := strings.CutPrefix(v.ArtifactID, "vfa1_")
		return v, len(fields) == 5 && ok && project.ValidID(id) && v.SHA256 == in.SHA256 && v.Size == in.Size && v.MIME == in.MIME
	case "pending", "ambiguous":
		return v, len(fields) == 1
	case "prepared":
		return v, len(fields) == 3 && project.ValidID(v.UploadID) && v.ContentPath == "/v2/artifacts/uploads/"+v.UploadID+"/content"
	case "ready":
		return v, len(fields) == 2 && project.ValidID(v.UploadID)
	}
	return v, false
}

func mediaCapability(app string) string {
	switch app {
	case "image-mcp":
		return "image.creation"
	case "speech-mcp":
		return "speech.creation"
	case "video-mcp":
		return "video.creation"
	}
	return "artifact.write"
}

func ownCreationSpace(ctx context.Context, g DashboardContentGateway, p project.Principal, id string) bool {
	raw, status := verifiedUploadCall(ctx, g, p, "project.creation_space", map[string]any{"action": "lookup"})
	var space struct {
		State     string `json:"state"`
		ProjectID string `json:"project_id"`
	}
	return status == 200 && json.Unmarshal(raw, &space) == nil && space.State == "ready" && space.ProjectID == id
}

// Re-prepare on PUT with the original write key. Neither upload IDs nor
// Station paths are accepted from the browser or returned to it.
func (d *Dashboards) mediaUpload(ctx context.Context, token, session string, in DashboardUploadRequest, body io.Reader, g DashboardContentGateway) Result {
	raw, err := json.Marshal(in)
	if err != nil {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	if _, err = DecodeDashboardUpload(bytes.NewReader(raw)); err != nil {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	ctx, actor, launch, out := d.contentBeginForApp(ctx, token, session, mediaCapability)
	if out.Status != 200 {
		return out
	}
	creation := mediaCapability(launch.AppID) != "artifact.write"
	if creation {
		allowed := in.Size <= 20<<20 && (in.MIME == "image/png" || in.MIME == "image/jpeg" || in.MIME == "image/webp")
		if launch.AppID == "speech-mcp" {
			allowed = in.Size <= 2<<20 && in.MIME == "audio/wav"
		}
		if in.Source.Kind != "user_import" || !project.ValidID(in.Source.ProjectID) || in.Size <= 0 || !allowed {
			return contentFailure(403, out.RequestID)
		}
	} else if launch.AppID == "video-refvsr" {
		if in.Source.Kind != "user_import" || uploadApp(in.Source) != "project" || !telaMIME(in.MIME) || in.MIME == "audio/wav" || in.Size > 128<<20 {
			return contentFailure(403, out.RequestID)
		}
	} else if launch.AppID == "tela" {
		if uploadApp(in.Source) != "project" || !telaMIME(in.MIME) || in.Size > 128<<20 {
			return contentFailure(403, out.RequestID)
		}
	} else if launch.AppID != uploadApp(in.Source) {
		return contentFailure(403, out.RequestID)
	}
	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	if creation && !ownCreationSpace(ctx, g, p, in.Source.ProjectID) {
		return contentFailure(403, out.RequestID)
	}
	check := func() Result {
		_, current, app, r := d.contentBeginForApp(ctx, token, session, mediaCapability)
		if r.Status != 200 {
			return r
		}
		if current.OrganizationID != p.OrganizationID || current.UserID != p.SubjectID || app.AppID != launch.AppID || creation && !ownCreationSpace(ctx, g, p, in.Source.ProjectID) {
			return contentFailure(403, out.RequestID)
		}
		return out
	}
	return writeScopedMedia(ctx, g, p, in, body, launch.AppID == "world", "/studio/dashboards/"+session+"/uploads/"+in.WriteID, check, out)
}

const VideoReferencePath = "/studio/artifacts/video-reference"

// Legacy embedded pages have no Dashboard launch. Bind the browser identity
// to Core and let the Artifact gateway check project write access at every step.
func (d *Dashboards) VideoReference(ctx context.Context, token, scope string, metadata io.Reader, body io.Reader, length int64, g DashboardContentGateway) Result {
	var in DashboardUploadRequest
	if strictjson.Decode(metadata, 4096, &in) != nil || in.IntentID != "" || in.Consent || in.Mode != "prepare_media" || uploadApp(in.Source) != "project" || !project.ValidID(in.WriteID) || !contentHash.MatchString(in.SHA256) || in.Size < 1 || (body != nil && length != in.Size) {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	switch in.MIME {
	case "image/jpeg", "image/png", "image/webp":
		if in.Size > 10<<20 {
			return Error(413, "INVALID_CONTENT_REQUEST")
		}
	case "video/mp4":
		if in.Size > 128<<20 {
			return Error(413, "INVALID_CONTENT_REQUEST")
		}
	default:
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	ctx, actor, out := d.begin(ctx, token)
	if out.Status != 200 {
		return out
	}
	if scope != strings.Join([]string{actor.StationID, actor.OrganizationID, actor.UserID}, ":") {
		return contentFailure(403, out.RequestID)
	}
	p := project.Principal{SubjectID: actor.UserID, OrganizationID: actor.OrganizationID, RequestID: out.RequestID}
	check := func() Result {
		_, current, r := d.begin(ctx, token)
		if r.Status != 200 || current != actor {
			return contentFailure(403, out.RequestID)
		}
		return out
	}
	return writeScopedMedia(ctx, g, p, in, body, false, VideoReferencePath, check, out)
}

func writeScopedMedia(ctx context.Context, g DashboardContentGateway, p project.Principal, in DashboardUploadRequest, body io.Reader, draft bool, path string, check func() Result, out Result) Result {
	scope, id := "project_id", in.Source.ProjectID
	if draft {
		scope, id = "world_draft_id", in.Source.WorldDraftID
	}
	args := map[string]any{"mode": "prepare_media", "write_id": in.WriteID, scope: id, "sha256": in.SHA256, "size": in.Size, "mime": in.MIME}
	data, status := uploadCall(ctx, g, p, args)
	if status != 200 {
		return contentFailure(status, out.RequestID)
	}
	v, ok := mediaUploadReceipt(data, in, false)
	if !ok {
		return contentFailure(503, out.RequestID)
	}
	if r := check(); r.Status != 200 {
		return r
	}
	if v.Status == "prepared" && body == nil {
		v.UploadID = ""
		v.ContentPath = path
	} else if v.Status == "prepared" || v.Status == "ready" {
		if v.Status == "prepared" {
			var put func(context.Context, project.Principal, string, string, io.Reader, int64) (*http.Response, int, error)
			if draft {
				writer, ok := g.(draftMediaWriter)
				if !ok {
					return contentFailure(503, out.RequestID)
				}
				put = writer.PutDraftMedia
			} else {
				writer, ok := g.(projectMediaWriter)
				if !ok {
					return contentFailure(503, out.RequestID)
				}
				put = writer.PutProjectMedia
			}
			resp, status, err := put(ctx, p, id, v.UploadID, io.LimitReader(body, in.Size), in.Size)
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			if err != nil || status != 200 || resp == nil || resp.StatusCode != 200 {
				return contentFailure(status, out.RequestID)
			}
			if r := check(); r.Status != 200 {
				return r
			}
		}
		data, status = uploadCall(ctx, g, p, map[string]any{"mode": "commit_media", scope: id, "upload_id": v.UploadID})
		if status != 200 {
			return contentFailure(status, out.RequestID)
		}
		v, ok = mediaUploadReceipt(data, in, true)
		if !ok {
			return contentFailure(503, out.RequestID)
		}
		if r := check(); r.Status != 200 {
			return r
		}
	}
	if draft && v.Status == "hit" {
		writer, ok := g.(draftMediaWriter)
		if !ok {
			return contentFailure(503, out.RequestID)
		}
		ver, status, err := writer.DraftImportVersion(ctx, p, id, v.ArtifactID)
		if err != nil || status != 200 {
			return contentFailure(status, out.RequestID)
		}
		if !ver.ContentRef.Valid() || ver.SchemaVersion != 2 || ver.CreatedBy != p.SubjectID || ver.OrganizationID != p.OrganizationID || ver.Source != in.Source || "vfa1_"+ver.VersionID != v.ArtifactID || ver.Size != v.Size || ver.SHA256 != v.SHA256 || ver.MIME != v.MIME {
			return contentFailure(503, out.RequestID)
		}
		if r := check(); r.Status != 200 {
			return r
		}
		out.Data, _ = json.Marshal(map[string]any{"status": "hit", "artifact_id": v.ArtifactID, "version": ver})
		return out
	}
	out.Data, _ = json.Marshal(v)
	return out
}
