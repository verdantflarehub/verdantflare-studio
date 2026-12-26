package application

import (
	"context"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
	"io"
)

type mossPreviewReader interface {
	MossPreview(context.Context, project.Principal, string, string, string, string) ([]byte, string, error)
}

func (d *Dashboards) PreviewMoss(ctx context.Context, token, session string, body io.Reader, g DashboardContentGateway) ([]byte, string, Result) {
	var in struct {
		Project string `json:"project_id"`
		Task    string `json:"task_id"`
		ID      string `json:"artifact_id"`
		SHA     string `json:"sha256"`
	}
	if strictjson.Decode(body, 4096, &in) != nil || !project.ValidID(in.Project) || !contentHash.MatchString(in.SHA) {
		return nil, "", Error(400, "INVALID_CONTENT_REQUEST")
	}
	ctx, actor, launch, out := d.contentBeginCapability(ctx, token, session, "video.creation")
	if out.Status != 200 {
		return nil, "", out
	}
	reader, ok := g.(mossPreviewReader)
	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	if !ok || launch.AppID != "video-mcp" || !ownCreationSpace(ctx, g, p, in.Project) {
		return nil, "", contentFailure(403, out.RequestID)
	}
	data, mime, err := reader.MossPreview(ctx, p, in.Project, in.Task, in.ID, in.SHA)
	if err != nil || !ownCreationSpace(ctx, g, p, in.Project) {
		return nil, "", contentFailure(403, out.RequestID)
	}
	_, current, app, check := d.contentBeginCapability(ctx, token, session, "video.creation")
	if check.Status != 200 || current.OrganizationID != actor.OrganizationID || current.UserID != actor.UserID || app.AppID != launch.AppID {
		return nil, "", contentFailure(403, out.RequestID)
	}
	return data, mime, out
}
