package application

import (
	"context"
	"encoding/json"
	"io"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type photoGateway interface {
	TryOnPhoto(context.Context, project.Principal, project.PhotoTransfer, io.Reader, func() bool) (string, int)
}

func (d *Dashboards) photoTransfer(ctx context.Context, token, session string, in DashboardUploadRequest, body io.Reader, g DashboardContentGateway) Result {
	if !in.validPhoto() || body != nil && in.Mode != "prepare_photo" {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	ctx, actor, launch, out := d.contentBeginCapability(ctx, token, session, "artifact.write")
	if out.Status != 200 {
		return out
	}
	if launch.AppID != "tryon" {
		return contentFailure(403, out.RequestID)
	}
	peer, ok := g.(photoGateway)
	if !ok {
		return contentFailure(503, out.RequestID)
	}
	p := project.Principal{SubjectID: actor.UserID, OrganizationID: actor.OrganizationID, RequestID: out.RequestID}
	check := func() bool {
		_, user, app, r := d.contentBeginCapability(ctx, token, session, "artifact.write")
		return r.Status == 200 && user.UserID == p.SubjectID && user.OrganizationID == p.OrganizationID && app.AppID == "tryon"
	}
	req := project.PhotoTransfer{ProjectID: in.Source.ProjectID, IntentID: in.IntentID, WriteID: in.WriteID, Consent: in.Consent, SHA256: in.SHA256, Size: in.Size, MIME: in.MIME}
	fixed, status := peer.TryOnPhoto(ctx, p, req, body, check)
	if status != 200 {
		return contentFailure(status, out.RequestID)
	}
	if !check() {
		return contentFailure(403, out.RequestID)
	}
	var receipt dashboardMediaReceipt
	switch {
	case in.Mode == "revoke_photo" && fixed == "":
		receipt.Status = "revoked"
	case body == nil && fixed == "" && in.Mode == "prepare_photo":
		receipt.Status = "prepared"
		receipt.ContentPath = "/studio/dashboards/" + session + "/uploads/" + in.WriteID
	case in.Mode == "prepare_photo" && len(fixed) == 41 && fixed[:5] == "vfa1_" && project.ValidID(fixed[5:]):
		receipt = dashboardMediaReceipt{Status: "hit", ArtifactID: fixed, SHA256: in.SHA256, Size: in.Size, MIME: in.MIME}
	default:
		return contentFailure(503, out.RequestID)
	}
	out.Data, _ = json.Marshal(receipt)
	return out
}
func (in DashboardUploadRequest) validPhoto() bool {
	if uploadApp(in.Source) != "project" || !project.ValidID(in.IntentID) {
		return false
	}
	if in.Mode == "revoke_photo" {
		return in == (DashboardUploadRequest{Mode: in.Mode, Source: in.Source, IntentID: in.IntentID})
	}
	return in.Mode == "prepare_photo" && in.Consent && project.ValidID(in.WriteID) && in.Size > 0 && in.Size <= 20<<20 && contentHash.MatchString(in.SHA256) && (in.MIME == "image/png" || in.MIME == "image/jpeg" || in.MIME == "image/webp")
}
