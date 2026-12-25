package application

import (
	"context"
	"encoding/json"

	"regexp"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type telaMediaReader interface {
	TelaMedia(context.Context, project.Principal, project.Access, string, string, string) (project.ContentVersion, string, int, error)
}

var telaTaskID = regexp.MustCompile(`^tela-[0-9]{14}-[0-9]{4,19}$`)
var telaMediaRole = regexp.MustCompile(`^(output|first|last|mask|reference(_[2-8])?|(source|audio)(_([2-9]|1[0-6]))?)$`)

func telaMIME(mt string) bool {
	switch mt {
	case "image/jpeg", "image/png", "image/webp", "video/mp4", "audio/wav":
		return true
	}
	return false
}

func (in DashboardContentInput) validTelaMedia() bool {
	id, ok := strings.CutPrefix(in.MediaID, "vfa1_")
	return ok && project.ValidID(id) && in.Ref == (project.ContentRef{}) && in.Representation == "" && project.ValidID(in.Access.ProjectID) && in.Access == (project.Access{ProjectID: in.Access.ProjectID}) && telaTaskID.MatchString(in.TelaTask) && telaMediaRole.MatchString(in.TelaRole) && (in.Mode == "download" || in.Mode == "metadata")
}

func (d *Dashboards) readTelaMedia(ctx context.Context, token, session string, in DashboardContentInput, g DashboardContentGateway) Result {
	if !in.validTelaMedia() {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	ctx, actor, launch, out := d.contentBegin(ctx, token, session)
	if out.Status != 200 {
		return out
	}
	if launch.AppID != "tela" {
		return contentFailure(403, out.RequestID)
	}
	reader, ok := g.(telaMediaReader)
	if !ok {
		return contentFailure(503, out.RequestID)
	}
	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	v, revision, status, err := reader.TelaMedia(ctx, p, in.Access, in.TelaTask, in.TelaRole, in.MediaID)
	if err != nil || status != 200 {
		return contentFailure(status, out.RequestID)
	}
	in.Access.RevisionID = revision
	if !project.ValidID(revision) || !telaMIME(v.MIME) || !v.ContentRef.Valid() || v.SchemaVersion != 2 || v.OrganizationID != p.OrganizationID || v.Source.ProjectID != in.Access.ProjectID || v.Source.WorldDraftID != "" || "vfa1_"+v.VersionID != in.MediaID || !contentHash.MatchString(v.SHA256) || v.Size <= 0 || v.Size > DashboardContentLimit {
		return contentFailure(503, out.RequestID)
	}
	if _, err = d.resolver.Inspect(ctx, actor, session); err != nil {
		return dashboardError(err, out.RequestID)
	}
	receipt := dashboardMediaReceipt{Status: "hit", ArtifactID: in.MediaID, MIME: v.MIME, SHA256: v.SHA256, Size: v.Size}
	if in.Mode == "download" {
		handle, err := d.content.Add(dashboard.ContentHandle{Actor: actor, SessionID: session, Version: v, Access: in.Access, TelaTask: in.TelaTask, TelaRole: in.TelaRole, ExpiresAt: launch.ExpiresAt})
		if err != nil {
			return dashboardError(err, out.RequestID)
		}
		receipt.ContentPath = "/studio/dashboards/" + session + "/content/" + handle
	}
	out.Data, _ = json.Marshal(receipt)
	return out
}
