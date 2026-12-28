package application

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type musicMediaReader interface {
	MusicMedia(context.Context, project.Principal, string, string, string) (project.ContentVersion, int, error)
	DownloadMusicMedia(context.Context, project.Principal, string, string, project.ContentVersion) (*http.Response, int, error)
}

var musicTaskID = regexp.MustCompile(`^task_[0-9a-f]{12}$`)

func (in DashboardContentInput) validMusicMedia() bool {
	id, ok := strings.CutPrefix(in.MediaID, "vfa1_")
	return ok && project.ValidID(id) && musicTaskID.MatchString(in.MusicTask) &&
		project.ValidID(in.Access.ProjectID) && in.Access == (project.Access{ProjectID: in.Access.ProjectID}) &&
		in.Ref == (project.ContentRef{}) && in.Representation == "" && in.TelaTask == "" && in.TelaRole == "" &&
		(in.Mode == "download" || in.Mode == "metadata")
}

func (d *Dashboards) readMusicMedia(ctx context.Context, token, session string, in DashboardContentInput, g DashboardContentGateway) Result {
	if !in.validMusicMedia() {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	ctx, actor, launch, out := d.contentBegin(ctx, token, session)
	if out.Status != 200 {
		return out
	}
	if launch.AppID != "music-mcp" {
		return contentFailure(403, out.RequestID)
	}
	reader, ok := g.(musicMediaReader)
	if !ok {
		return contentFailure(503, out.RequestID)
	}
	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	v, status, err := reader.MusicMedia(ctx, p, in.Access.ProjectID, in.MusicTask, in.MediaID)
	if err != nil || status != 200 {
		return contentFailure(status, out.RequestID)
	}
	if !v.ContentRef.Valid() || v.SchemaVersion != 2 || v.OrganizationID != p.OrganizationID || !project.ValidID(v.CreatedBy) ||
		v.Source != (project.Source{Kind: "task_output", ServiceID: "music", RunID: in.MusicTask, ProjectID: in.Access.ProjectID}) ||
		"vfa1_"+v.VersionID != in.MediaID || (v.MIME != "audio/wav" && v.MIME != "audio/mpeg") ||
		!contentHash.MatchString(v.SHA256) || v.Size <= 0 || v.Size > DashboardContentLimit {
		return contentFailure(503, out.RequestID)
	}
	if _, err = d.resolver.Inspect(ctx, actor, session); err != nil {
		return dashboardError(err, out.RequestID)
	}
	receipt := dashboardMediaReceipt{Status: "hit", ArtifactID: in.MediaID, MIME: v.MIME, SHA256: v.SHA256, Size: v.Size}
	if in.Mode == "download" {
		handle, err := d.content.Add(dashboard.ContentHandle{Actor: actor, SessionID: session, Version: v, Access: in.Access, MusicTask: in.MusicTask, ExpiresAt: launch.ExpiresAt})
		if err != nil {
			return dashboardError(err, out.RequestID)
		}
		receipt.ContentPath = "/studio/dashboards/" + session + "/content/" + handle
	}
	out.Data, _ = json.Marshal(receipt)
	return out
}
