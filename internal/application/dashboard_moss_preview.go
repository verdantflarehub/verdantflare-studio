package application

import (
	"context"
	"io"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type speechPreviewReader interface {
	SpeechPreview(ctx context.Context, p project.Principal, pid, task, revision, voice, name, fixed, sha string) ([]byte, string, error)
}

type videoReferenceReader interface {
	VideoReferencePreview(context.Context, project.Principal, string, string, string, string, int) ([]byte, string, error)
}

type mossPreviewReader interface {
	MossPreview(context.Context, project.Principal, string, string, string, string) ([]byte, string, error)
}

func (d *Dashboards) PreviewReference(ctx context.Context, token, session string, body io.Reader, g DashboardContentGateway) ([]byte, string, Result) {
	var in struct {
		Speech *struct {
			Revision string `json:"revision_id,omitempty"`
			Voice    string `json:"voice_id,omitempty"`
			Name     string `json:"name,omitempty"`
		} `json:"speech,omitempty"`
		Index   *int   `json:"video_index,omitempty"`
		Project string `json:"project_id"`
		Task    string `json:"task_id"`
		ID      string `json:"artifact_id"`
		SHA     string `json:"sha256"`
	}
	if strictjson.Decode(body, 4096, &in) != nil || !project.ValidID(in.Project) || !contentHash.MatchString(in.SHA) {
		return nil, "", Error(400, "INVALID_CONTENT_REQUEST")
	}
	expected := "video-mcp"
	if in.Speech != nil {
		if in.Index != nil {
			return nil, "", Error(400, "INVALID_CONTENT_REQUEST")
		}
		expected = "speech-mcp"
	} else if in.Index != nil {
		expected = "image-mcp"
	}
	ctx, actor, launch, out := d.contentBeginCapability(ctx, token, session, mediaCapability(expected))
	if out.Status != 200 {
		return nil, "", out
	}

	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	if g == nil || launch.AppID != expected || !ownCreationSpace(ctx, g, p, in.Project) {
		return nil, "", contentFailure(403, out.RequestID)
	}
	var data []byte
	var mime string
	var err error
	if in.Speech != nil {
		reader, ok := g.(speechPreviewReader)
		if !ok {
			return nil, "", contentFailure(503, out.RequestID)
		}
		data, mime, err = reader.SpeechPreview(ctx, p, in.Project, in.Task, in.Speech.Revision, in.Speech.Voice, in.Speech.Name, in.ID, in.SHA)
	} else if in.Index != nil {
		reader, ok := g.(videoReferenceReader)
		if !ok {
			return nil, "", contentFailure(503, out.RequestID)
		}
		data, mime, err = reader.VideoReferencePreview(ctx, p, in.Project, in.Task, in.ID, in.SHA, *in.Index)
	} else {
		reader, ok := g.(mossPreviewReader)
		if !ok {
			return nil, "", contentFailure(503, out.RequestID)
		}
		data, mime, err = reader.MossPreview(ctx, p, in.Project, in.Task, in.ID, in.SHA)
	}
	if err != nil || !ownCreationSpace(ctx, g, p, in.Project) {
		return nil, "", contentFailure(403, out.RequestID)
	}
	_, current, app, check := d.contentBeginCapability(ctx, token, session, mediaCapability(expected))
	if check.Status != 200 || current.OrganizationID != actor.OrganizationID || current.UserID != actor.UserID || app.AppID != launch.AppID {
		return nil, "", contentFailure(403, out.RequestID)
	}
	return data, mime, out
}
