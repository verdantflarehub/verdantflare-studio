package application

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type videoMediaReader interface {
	VideoMedia(context.Context, project.Principal, string, string, string, string) (project.ContentVersion, int, error)
	DownloadVideoMedia(context.Context, project.Principal, string, string, string, project.ContentVersion) (*http.Response, int, error)
}

type projectFilmReader interface {
	ProjectVideoMedia(context.Context, project.Principal, string, string) (project.ContentVersion, int, error)
	VideoWindow(context.Context, project.Principal, string, project.ContentVersion) []int64
}

func videoRoleAllowed(app, role string) bool {
	if mcp.RefVSRRole(role) {
		return app == "video-refvsr"
	}
	return app == "video-mcp" && (role == "" || role == "original" || role == "corrected")
}

func (in DashboardContentInput) validVideoMedia() bool {
	id, ok := strings.CutPrefix(in.MediaID, "vfa1_")
	if in.VideoRole != "" && (!strings.HasPrefix(in.VideoTask, "video_task_") || (in.VideoRole != "original" && in.VideoRole != "corrected" && !mcp.RefVSRRole(in.VideoRole))) {
		return false
	}
	return ok && project.ValidID(id) && mcp.DashboardVideoTask(in.VideoTask) &&
		project.ValidID(in.Access.ProjectID) && in.Access == (project.Access{ProjectID: in.Access.ProjectID}) &&
		in.Ref == (project.ContentRef{}) && in.Representation == "" && in.MusicTask == "" && in.TelaTask == "" && in.TelaRole == "" &&
		(in.Mode == "download" || in.Mode == "metadata")
}

func (d *Dashboards) readVideoMedia(ctx context.Context, token, session string, in DashboardContentInput, g DashboardContentGateway) Result {
	fromProject := in.Access.RevisionID != "" && in.VideoTask != "" && in.MediaID == "" && in.VideoRole == "" && (in.Mode == "download" || in.Mode == "metadata")
	if !fromProject && !in.validVideoMedia() {
		return Error(400, "INVALID_CONTENT_REQUEST")
	}
	ctx, actor, launch, out := d.contentBegin(ctx, token, session)
	if out.Status != 200 {
		return out
	}
	if (fromProject && launch.AppID != "project") || (!fromProject && !videoRoleAllowed(launch.AppID, in.VideoRole)) {
		return contentFailure(403, out.RequestID)
	}
	reader, ok := g.(videoMediaReader)
	if !ok {
		return contentFailure(503, out.RequestID)
	}
	p := project.Principal{OrganizationID: actor.OrganizationID, SubjectID: actor.UserID, RequestID: out.RequestID}
	run := in.VideoTask
	var v project.ContentVersion
	var status int
	var err error
	var window []int64
	films, ok := g.(projectFilmReader)
	if fromProject {
		if !ok {
			return contentFailure(503, out.RequestID)
		}
		in.VideoTask = projectVideoTask(ctx, g, p, in.Access, run)
		if in.VideoTask == "" {
			return contentFailure(403, out.RequestID)
		}
		v, status, err = films.ProjectVideoMedia(ctx, p, in.Access.ProjectID, in.VideoTask)
		in.MediaID = "vfa1_" + v.VersionID
		if err == nil && status == 200 && videoOrderID.MatchString(run) && v.Source.RunID != run {
			return contentFailure(403, out.RequestID)
		}
	} else {
		v, status, err = reader.VideoMedia(ctx, p, in.Access.ProjectID, in.VideoTask, in.VideoRole, in.MediaID)
	}
	if err != nil || status != 200 {
		return contentFailure(status, out.RequestID)
	}
	video := v.Source == (project.Source{Kind: "task_output", ServiceID: "video", RunID: v.Source.RunID, TaskID: v.Source.TaskID, ProjectID: in.Access.ProjectID}) && v.Source.RunID != "" && v.MIME == "video/mp4"
	if !v.ContentRef.Valid() || v.SchemaVersion != 2 || v.OrganizationID != p.OrganizationID ||
		(!mcp.RefVSRMIME(in.VideoRole, v.MIME) && !video && !mcp.ValidComfyFilm(in.Access.ProjectID, in.VideoTask, in.VideoRole, v)) ||
		"vfa1_"+v.VersionID != in.MediaID ||
		!contentHash.MatchString(v.SHA256) || v.Size <= 0 || v.Size > DashboardContentLimit {
		return contentFailure(503, out.RequestID)
	}
	if fromProject && in.Mode == "metadata" {
		window = films.VideoWindow(ctx, p, in.VideoTask, v)
	}
	if _, err = d.resolver.Inspect(ctx, actor, session); err != nil {
		return dashboardError(err, out.RequestID)
	}
	receipt := dashboardMediaReceipt{Status: "hit", ArtifactID: in.MediaID, MIME: v.MIME, SHA256: v.SHA256, Size: v.Size}
	if in.Mode == "download" {
		handle, err := d.content.Add(dashboard.ContentHandle{Actor: actor, SessionID: session, Version: v, Access: in.Access, VideoTask: run, VideoRole: in.VideoRole, ExpiresAt: launch.ExpiresAt})
		if err != nil {
			return dashboardError(err, out.RequestID)
		}
		receipt.ContentPath = "/studio/dashboards/" + session + "/content/" + handle
	}
	out.Data, _ = json.Marshal(struct {
		dashboardMediaReceipt
		Window []int64 `json:"video_window,omitempty"`
	}{receipt, window})
	return out
}

// A project may contain the producer run before its output has been attached.
// Check the fixed revision on both handle creation and download. No browser
// supplied artifact or URL is used to resolve the output.
func projectVideoTask(ctx context.Context, g DashboardContentGateway, p project.Principal, a project.Access, task string) string {
	if g == nil || !project.ValidID(a.ProjectID) || !project.ValidID(a.RevisionID) || (!mcp.DashboardVideoTask(task) && !videoOrderID.MatchString(task)) {
		return ""
	}
	raw, err := mediaCall(ctx, g, p, "project.open", map[string]any{"project_id": a.ProjectID, "revision_id": a.RevisionID}, a.ProjectID)
	var opened struct {
		Project  string `json:"project_id"`
		Revision string `json:"revision_id"`
		Manifest struct {
			Runs []struct {
				Service string `json:"service_id"`
				Run     string `json:"run_id"`
			} `json:"run_refs"`
		} `json:"manifest"`
	}
	if err != nil || json.Unmarshal(raw, &opened) != nil || opened.Project != a.ProjectID || opened.Revision != a.RevisionID {
		return ""
	}
	matches := 0
	for _, r := range opened.Manifest.Runs {
		if r.Service == "video" && r.Run == task {
			matches++
		}
	}
	if matches != 1 {
		return ""
	}
	if videoOrderID.MatchString(task) {
		output, ok := resolveVideoOrders(ctx, g, p, a.ProjectID)[task]
		if !ok || !output.confirmed(ctx, g, p, a.ProjectID) {
			return ""
		}
		return output.Task
	}
	return task
}

// Prefer the producer run, never the provider-internal task UUID.
func attachedVideoWindow(ctx context.Context, g DashboardContentGateway, p project.Principal, pid string, v project.ContentVersion) []int64 {
	films, ok := g.(projectFilmReader)
	if !ok || v.Source.ProjectID != pid || v.Source.ServiceID != "video" || v.Source.Kind != "task_output" || v.MIME != "video/mp4" {
		return nil
	}
	task := v.Source.RunID
	if videoOrderID.MatchString(task) {
		output, ok := resolveVideoOrders(ctx, g, p, pid)[task]
		if !ok || !output.confirmed(ctx, g, p, pid) {
			return nil
		}
		task = output.Task
	}
	if !mcp.DashboardVideoTask(task) {
		return nil
	}
	return films.VideoWindow(ctx, p, task, v)
}
