package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

var musicTaskKey = regexp.MustCompile(`^task_[0-9a-f]{12}$`)

type musicTrack struct {
	ID   string `json:"artifact_id"`
	MIME string `json:"media_type"`
	Size int64  `json:"size"`
	SHA  string `json:"sha256"`
}

func musicTrackReceipt(result any, pid, task, fixed string) (musicTrack, bool) {
	var envelope struct {
		Failed bool `json:"isError"`
		Data   struct {
			Project  string       `json:"project_id"`
			Task     string       `json:"task_id"`
			State    string       `json:"status"`
			Delivery string       `json:"delivery_status"`
			Tracks   []musicTrack `json:"artifacts"`
		} `json:"structuredContent"`
	}
	raw, err := json.Marshal(result)
	if err != nil || json.Unmarshal(raw, &envelope) != nil || envelope.Failed {
		return musicTrack{}, false
	}
	d := envelope.Data
	if d.Project != pid || d.Task != task || d.State != "completed" || d.Delivery != "completed" {
		return musicTrack{}, false
	}
	var found musicTrack
	for _, file := range d.Tracks {
		if file.ID != fixed {
			continue
		}
		if found.ID != "" || (file.MIME != "audio/wav" && file.MIME != "audio/mpeg") || file.Size <= 0 || file.Size > 1<<30 || !projectTransferSHA(file.SHA) {
			return musicTrack{}, false
		}
		found = file
	}
	return found, found.ID != ""
}

// A task output may not yet be part of a published project revision.
// Recheck the current user's visible task and match Station's provenance.
func (g *Gateway) MusicMedia(ctx context.Context, p project.Principal, pid, task, fixed string) (project.ContentVersion, int, error) {
	var zero project.ContentVersion
	if !p.Valid() || !project.ValidID(pid) || !musicTaskKey.MatchString(task) || !validMediaID(fixed) {
		return zero, 400, project.ErrInvalid
	}
	result, status, err := g.CallVerified(ctx, "music.result", map[string]any{"task_id": task}, p, pid)
	if err != nil || status != 200 {
		return zero, status, err
	}
	track, ok := musicTrackReceipt(result, pid, task, fixed)
	if !ok {
		return zero, 403, project.ErrForbidden
	}
	v, err := g.resolveMediaID(ctx, p, pid, fixed)
	if err != nil {
		status, _ = desktopArtifactHTTPError(err)
		return zero, status, err
	}
	if v.CreatedBy != p.SubjectID || v.Source != (project.Source{Kind: "task_output", ProjectID: pid, ServiceID: "music", RunID: task}) ||
		v.Size != track.Size || v.MIME != track.MIME || v.SHA256 != track.SHA {
		return zero, 403, project.ErrForbidden
	}
	return v, 200, nil
}

func (g *Gateway) DownloadMusicMedia(ctx context.Context, p project.Principal, pid, task string, v project.ContentVersion) (*http.Response, int, error) {
	current, status, err := g.MusicMedia(ctx, p, pid, task, "vfa1_"+v.VersionID)
	if err != nil || status != 200 {
		return nil, status, err
	}
	if current.ContentRef != v.ContentRef || current.SHA256 != v.SHA256 || current.Size != v.Size || current.MIME != v.MIME {
		return nil, 403, project.ErrForbidden
	}
	q := url.Values{"store_id": {current.StoreID}, "artifact_id": {current.ArtifactID}}
	return g.transfer(ctx, p, "GET", "/v2/artifacts/"+current.VersionID+"/content", q.Encode(), nil, 0, "", "")
}
