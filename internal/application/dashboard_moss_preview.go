package application

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type speechPreviewReader interface {
	SpeechPreview(ctx context.Context, p project.Principal, pid, task, revision, voice, name, fixed, sha string) ([]byte, string, error)
}

type imageOriginalReader interface {
	ImageOriginalPreview(context.Context, project.Principal, string, string, string, string, int) ([]byte, string, error)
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
			History  bool   `json:"history,omitempty"`
			Size     int64  `json:"size,omitempty"`
		} `json:"speech,omitempty"`
		Index      *int   `json:"video_index,omitempty"`
		ImageIndex *int   `json:"image_index,omitempty"`
		Project    string `json:"project_id,omitempty"`
		Task       string `json:"task_id"`
		ID         string `json:"artifact_id"`
		SHA        string `json:"sha256"`
	}
	if strictjson.Decode(body, 4096, &in) != nil || !contentHash.MatchString(in.SHA) {
		return nil, "", Error(400, "INVALID_CONTENT_REQUEST")
	}
	history := in.Speech != nil && in.Speech.History
	if history {
		version, fixed := strings.CutPrefix(in.ID, "vfa1_")
		if !fixed || !project.ValidID(version) || in.Project != "" || !project.ValidID(in.Task) ||
			in.Speech.Voice != "" || in.Speech.Revision != "" ||
			in.Speech.Size < 44 || in.Speech.Size > 16<<20 ||
			(in.Speech.Name != "original.wav" && in.Speech.Name != "editing.wav") {
			return nil, "", Error(400, "INVALID_CONTENT_REQUEST")
		}
	} else if !project.ValidID(in.Project) || (in.Speech != nil && in.Speech.Size != 0) {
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
	if in.ImageIndex != nil {
		if in.Speech != nil || in.Index != nil || *in.ImageIndex < 0 {
			return nil, "", Error(400, "INVALID_CONTENT_REQUEST")
		}
		expected = "image-mcp"
	}
	ctx, actor, launch, out := d.contentBeginCapability(ctx, token, session, mediaCapability(expected))
	if out.Status != 200 {
		return nil, "", out
	}

	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	if g == nil || launch.AppID != expected {
		return nil, "", contentFailure(403, out.RequestID)
	}
	// History may predate the personal creation space. Derive the project
	// from the authorized task, never from a caller-selected project.
	authorized := func() bool {
		if !history {
			return ownCreationSpace(ctx, g, p, in.Project)
		}
		rec := d.Request(ctx, token, session, dashboard.AppRequest{Method: "GET", Path: "/api/tasks/" + in.Task})
		pid := speechHistoryProject(rec, in.Task, in.Speech.Name, in.ID, in.SHA, in.Speech.Size)
		if pid == "" || (in.Project != "" && in.Project != pid) {
			return false
		}
		in.Project = pid
		return true
	}
	if !authorized() {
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
	} else if in.ImageIndex != nil {
		reader, ok := g.(imageOriginalReader)
		if !ok {
			return nil, "", contentFailure(503, out.RequestID)
		}
		data, mime, err = reader.ImageOriginalPreview(ctx, p, in.Project, in.Task, in.ID, in.SHA, *in.ImageIndex)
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
	if err != nil || (history && (int64(len(data)) != in.Speech.Size || mime != "audio/wav")) || !authorized() {
		return nil, "", contentFailure(403, out.RequestID)
	}
	_, current, app, check := d.contentBeginCapability(ctx, token, session, mediaCapability(expected))
	if check.Status != 200 || current.OrganizationID != actor.OrganizationID || current.UserID != actor.UserID || app.AppID != launch.AppID {
		return nil, "", contentFailure(403, out.RequestID)
	}
	return data, mime, out
}

func speechHistoryProject(rec Result, task, name, fixed, sha string, size int64) string {
	var detail struct {
		ID   string `json:"task_id"`
		Task struct {
			ID      string `json:"task_id"`
			Project string `json:"project_id"`
			Status  string `json:"status"`
			Outputs []struct {
				Name string `json:"name"`
				ID   string `json:"artifact_id"`
				SHA  string `json:"sha256"`
				MIME string `json:"mime"`
				Size int64  `json:"size"`
			} `json:"outputs"`
		} `json:"task"`
	}
	if rec.Status != 200 || json.Unmarshal(rec.Data, &detail) != nil || detail.ID != task ||
		detail.Task.ID != task || detail.Task.Status != "succeeded" || !project.ValidID(detail.Task.Project) {
		return ""
	}
	found := false
	for _, slot := range detail.Task.Outputs {
		if slot.Name != name {
			continue
		}
		if found || slot.ID != fixed || slot.SHA != sha || slot.MIME != "audio/wav" || slot.Size != size {
			return ""
		}
		found = true
	}
	if !found {
		return ""
	}
	return detail.Task.Project
}
