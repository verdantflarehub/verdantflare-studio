package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

var comfyRun = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[47][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// ComfyUI owns the original. Only an ordinary Video dashboard task may
// reference it, and only under the same project and producer run.
func ValidComfyFilm(pid, task, role string, v project.ContentVersion) bool {
	return (v.MIME == "video/mp4" || v.MIME == "video/webm") && validComfySource(pid, task, role, v.Source)
}

func validComfySource(pid, task, role string, src project.Source) bool {
	return role == "" && strings.HasPrefix(task, "video_task_") && videoReferenceTask.MatchString(task) &&
		comfyRun.MatchString(src.RunID) &&
		(src.TaskID == "" || src.TaskID == src.RunID) &&
		src == (project.Source{Kind: "task_output", ServiceID: "comfyui", ProjectID: pid, RunID: src.RunID, TaskID: src.TaskID})
}

var dashboardProcessingTask = regexp.MustCompile(`^(vls|hcs|hmt)-[0-9]{14}-[0-9]{4,}$`)

// DashboardVideoTask does not grant access to member films or generation inputs.
func DashboardVideoTask(task string) bool {
	return videoReferenceTask.MatchString(task) || telaTask.MatchString(task) || dashboardProcessingTask.MatchString(task)
}

// Use the read-only receipt route. Polling a provider for a dashboard read
// could start collection and must not be part of authorization.
func (g *Gateway) VideoMedia(ctx context.Context, p project.Principal, pid, task, role, fixed string) (project.ContentVersion, int, error) {
	if !validMediaID(fixed) {
		return project.ContentVersion{}, 400, project.ErrInvalid
	}
	return g.videoReceipt(ctx, p, pid, task, role, fixed)
}

// Project already verified the task against its fixed revision. Only the
// producer's read-only receipt may resolve the fixed output. video.result
// without execution_proof_only can initiate collection on some routes.
func (g *Gateway) ProjectVideoMedia(ctx context.Context, p project.Principal, pid, task string) (project.ContentVersion, int, error) {
	return g.videoReceipt(ctx, p, pid, task, "", "")
}

func (g *Gateway) videoReceipt(ctx context.Context, p project.Principal, pid, task, role, fixed string) (project.ContentVersion, int, error) {
	var zero project.ContentVersion
	operator := !strings.HasPrefix(task, "video_task_")
	if !p.Valid() || !project.ValidID(pid) || !DashboardVideoTask(task) || (role != "" && operator) {
		return zero, 400, project.ErrInvalid
	}
	if RefVSRRole(role) {
		return g.refVSRMedia(ctx, p, pid, task, role, fixed)
	}
	suffix := "/receipt"
	switch role {
	case "original", "corrected":
		suffix = "/order/" + role
	case "":
	default:
		return zero, 400, project.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	headers := map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}
	resp, status, err := g.legacyMediaContent(ctx, "video", "video.result", "/api/tasks/"+task+suffix, "", headers)
	if err != nil {
		return zero, status, err
	}
	defer resp.Body.Close()
	if status >= 500 {
		return zero, http.StatusServiceUnavailable, project.ErrDependency
	}
	var film MemberFilm
	if status != 200 || strictjson.Decode(resp.Body, 4096, &film) != nil || film.Project != pid || film.Task != task || !validMediaID(film.Fixed) || (fixed != "" && film.Fixed != fixed) || (operator && (film.Source.RunID != task || film.Source.TaskID != "")) {
		return zero, 403, project.ErrForbidden
	}
	if film.Source.ServiceID == "comfyui" {
		if film.Task != task || !validComfySource(pid, task, role, film.Source) ||
			!projectTransferSHA(film.SHA) || film.Size < 1 || film.Size > 1<<30 {
			return zero, 403, project.ErrForbidden
		}
		v, err := g.resolveMediaID(ctx, p, pid, film.Fixed)
		if err != nil {
			code, _ := desktopArtifactHTTPError(err)
			return zero, code, err
		}
		if v.Source != film.Source || v.Size != film.Size || v.SHA256 != film.SHA || !ValidComfyFilm(pid, task, role, v) {
			return zero, 403, project.ErrForbidden
		}
		return v, 200, nil
	}
	v, err := g.verifyFilmVersion(ctx, p, task, film)
	if err != nil {
		status, _ = desktopArtifactHTTPError(err)
		return zero, status, err
	}
	if dashboardProcessingTask.MatchString(task) && v.CreatedBy != p.SubjectID {
		return zero, 403, project.ErrForbidden
	}
	if role != "" && (v.CreatedBy != p.SubjectID || !memberOrder.MatchString(v.Source.RunID)) {
		return zero, 403, project.ErrForbidden
	}
	return v, 200, nil
}

func (g *Gateway) DownloadVideoMedia(ctx context.Context, p project.Principal, pid, task, role string, v project.ContentVersion) (*http.Response, int, error) {
	return g.downloadTaskMedia(ctx, p, v, func() (project.ContentVersion, int, error) {
		return g.VideoMedia(ctx, p, pid, task, role, "vfa1_"+v.VersionID)
	})
}

// VideoWindow bounds the production time of an already authorized version.
// Never expose the task detail, which contains user inputs and references.
func (g *Gateway) VideoWindow(ctx context.Context, p project.Principal, task string, v project.ContentVersion) []int64 {
	if !p.Valid() || !DashboardVideoTask(task) || v.OrganizationID != p.OrganizationID ||
		!v.ContentRef.Valid() || v.MIME != "video/mp4" || v.Source.Kind != "task_output" ||
		v.Source.ServiceID != "video" || !project.ValidID(v.Source.ProjectID) ||
		(v.Source.RunID != task && !memberOrder.MatchString(v.Source.RunID)) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	headers := map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}
	resp, status, err := g.legacyMediaContent(ctx, "video", "video.result", "/api/tasks/"+task, "", headers)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if status != 200 || resp.Header.Get("Content-Encoding") != "" {
		return nil
	}
	raw, err := strictjson.ReadValue(resp.Body, 2<<20)
	if err != nil {
		return nil
	}
	return videoWindow(raw, task, v)
}

func videoWindow(raw []byte, task string, v project.ContentVersion) []int64 {
	var detail struct {
		Task      string    `json:"video_task_id"`
		ID        string    `json:"task_id"`
		Project   string    `json:"project_id"`
		Status    string    `json:"status"`
		Fixed     string    `json:"artifact_id"`
		Created   time.Time `json:"created_at"`
		Updated   time.Time `json:"updated_at"`
		Completed time.Time `json:"completed_at"`
		Timing    struct {
			Generated *time.Time `json:"generation_completed_at"`
		} `json:"timing"`
		Media struct {
			SHA  string `json:"sha256"`
			Size int64  `json:"size"`
		} `json:"media"`
	}
	if json.Unmarshal(raw, &detail) != nil || detail.Task != task || detail.ID != task || detail.Project != v.Source.ProjectID ||
		detail.Status != "succeeded" || detail.Fixed != "vfa1_"+v.VersionID || detail.Media.SHA != v.SHA256 || detail.Media.Size != v.Size ||
		detail.Created.UnixMilli() <= 0 || detail.Completed.Before(detail.Created) || detail.Updated.Before(detail.Completed) ||
		detail.Updated.After(time.Now().Add(time.Minute)) {
		return nil
	}
	lo, hi := detail.Created, detail.Completed
	if generated := detail.Timing.Generated; generated != nil {
		if generated.Before(lo) || generated.After(hi) {
			return nil
		}
		lo, hi = *generated, *generated
	} else if !detail.Completed.Equal(detail.Updated) {
		// Older tasks may report the last update as completion. In that case
		// keep the entire interval, never rank by the last update itself.
		lo = hi
	}
	return []int64{lo.UnixMilli(), hi.UnixMilli()}
}
