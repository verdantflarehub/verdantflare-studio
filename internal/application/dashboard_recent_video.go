package application

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// The video list is scoped to the viewer, not necessarily to the open revision.
// Every original run in the revision must be accounted for. A later edit is
// only an upper bound on completion, never evidence of a newer take.
func recentRun(ctx context.Context, g DashboardContentGateway, p project.Principal, pid string, refs []project.RunRef) string {
	missing := make(map[string]bool)
	for _, ref := range refs {
		if ref.ServiceID != "video" {
			continue
		}
		if missing[ref.RunID] || !mcp.DashboardVideoTask(ref.RunID) || !(strings.HasPrefix(ref.RunID, "vec-") || strings.HasPrefix(ref.RunID, "video_task_")) {
			return ""
		}
		missing[ref.RunID] = true
	}
	if len(missing) == 0 {
		return ""
	}
	const limit = 50
	total := -1
	var newest string
	var start, otherEnd, end time.Time
	for offset := 0; ctx.Err() == nil; offset += limit {
		data, err := mediaCall(ctx, g, p, "video.list", map[string]any{"project_id": pid, "view": "tasks", "limit": limit, "offset": offset}, pid)
		var page struct {
			Offset *int `json:"offset"`
			Limit  int  `json:"limit"`
			Total  *int `json:"total"`
			Tasks  []struct {
				ID      string    `json:"task_id"`
				Task    string    `json:"video_task_id"`
				Project string    `json:"project_id"`
				Status  string    `json:"status"`
				Created time.Time `json:"created_at"`
				Updated time.Time `json:"updated_at"`
			} `json:"tasks"`
		}
		if err != nil || json.Unmarshal(data, &page) != nil || page.Offset == nil || *page.Offset != offset || page.Limit != limit || page.Total == nil || *page.Total < offset ||
			(total >= 0 && total != *page.Total) || len(page.Tasks) != min(limit, *page.Total-offset) {
			return ""
		}
		total = *page.Total
		for _, t := range page.Tasks {
			if _, wanted := missing[t.ID]; !wanted {
				if _, alias := missing[t.Task]; alias {
					return ""
				}
				continue
			}
			if !missing[t.ID] || t.Task != t.ID || t.Project != pid {
				return ""
			}
			missing[t.ID] = false
			switch t.Status {
			case "failed", "cancelled", "pending", "queued", "running", "processing":
				continue
			case "succeeded":
			default:
				return ""
			}
			if t.Created.UnixMilli() <= 0 || t.Updated.Before(t.Created) || t.Updated.After(time.Now().Add(time.Minute)) {
				return ""
			}
			if t.Created.After(start) {
				if end.After(otherEnd) {
					otherEnd = end
				}
				newest, start, end = t.ID, t.Created, t.Updated
			} else if t.Updated.After(otherEnd) {
				otherEnd = t.Updated
			}
		}
		if offset+len(page.Tasks) == total {
			break
		}
	}
	for _, absent := range missing {
		if absent {
			return ""
		}
	}
	if ctx.Err() != nil || !start.After(otherEnd) {
		return ""
	}
	return newest
}

// Only the authenticated dashboard receives this optional navigation hint.
// An unavailable producer must not make opening the project fail.
func withRecentVideo(ctx context.Context, g DashboardContentGateway, p project.Principal, request, source []byte) []byte {
	films, ok := g.(projectFilmReader)
	if !ok || !p.Valid() {
		return source
	}
	var in struct {
		Project  string `json:"project_id"`
		Revision string `json:"revision_id"`
		Shot     string `json:"shot_object"`
	}
	var opened struct {
		Project  string `json:"project_id"`
		Revision string `json:"revision_id"`
		Head     string `json:"head_revision_id"`
		Manifest struct {
			Category string           `json:"category"`
			Runs     []project.RunRef `json:"run_refs"`
		} `json:"manifest"`
	}
	if json.Unmarshal(request, &in) != nil || in.Shot != "" || in.Revision != "" || !project.ValidID(in.Project) ||
		json.Unmarshal(source, &opened) != nil || opened.Project != in.Project || !project.ValidID(opened.Revision) || opened.Head != opened.Revision || opened.Manifest.Category != "ai_short_drama" {
		return source
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	run := recentRun(ctx, g, p, in.Project, opened.Manifest.Runs)
	if run == "" {
		return source
	}
	v, status, err := films.ProjectVideoMedia(ctx, p, in.Project, run)
	if err != nil || status != 200 || ctx.Err() != nil || v.OrganizationID != p.OrganizationID || !v.ContentRef.Valid() || v.SchemaVersion != 2 || v.MIME != "video/mp4" ||
		v.Source.ProjectID != in.Project || v.Source.Kind != "task_output" || v.Source.ServiceID != "video" || v.Source.RunID != run ||
		!contentHash.MatchString(v.SHA256) || v.Size <= 0 || v.Size > 128<<20 {
		return source
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(source, &result) != nil {
		return source
	}
	result["latest_video_run_id"], _ = json.Marshal(run)
	enriched, err := json.Marshal(result)
	if err != nil {
		return source
	}
	return enriched
}
