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
	ctx, actor, launch, out := d.contentBeginCapability(ctx, token, session, "artifact.write")
	if out.Status != 200 {
		return out
	}
	if launch.AppID == "tela" {
		if uploadApp(in.Source) != "project" || !telaMIME(in.MIME) || in.Size > 128<<20 {
			return contentFailure(403, out.RequestID)
		}
	} else if launch.AppID != uploadApp(in.Source) {
		return contentFailure(403, out.RequestID)
	}
	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	check := func() Result {
		_, current, app, r := d.contentBeginCapability(ctx, token, session, "artifact.write")
		if r.Status != 200 {
			return r
		}
		if current.OrganizationID != p.OrganizationID || current.UserID != p.SubjectID || app.AppID != launch.AppID {
			return contentFailure(403, out.RequestID)
		}
		return out
	}
	scope, id := "project_id", in.Source.ProjectID
	if launch.AppID == "world" {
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
		v.ContentPath = "/studio/dashboards/" + session + "/uploads/" + in.WriteID
	} else if v.Status == "prepared" || v.Status == "ready" {
		if v.Status == "prepared" {
			var put func(context.Context, project.Principal, string, string, io.Reader, int64) (*http.Response, int, error)
			if launch.AppID == "world" {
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
	if launch.AppID == "world" && v.Status == "hit" {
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
