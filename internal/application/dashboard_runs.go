package application

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type runStatusKey struct{}

func WithRunStatusGateway(ctx context.Context, g DashboardContentGateway) context.Context {
	return context.WithValue(ctx, runStatusKey{}, g)
}

type runPage struct {
	Project  string `json:"project_id"`
	Revision string `json:"revision_id"`
	Offset   int    `json:"offset"`
	Total    int    `json:"total"`
	Items    []struct {
		Service string `json:"service_id"`
		Run     string `json:"run_id"`
		State   string `json:"state"`
	} `json:"items"`
}

// Do not accept an arbitrary run ID or tool from the browser. The list comes
// from Project after its fixed-revision membership check. Only status crosses
// the dashboard boundary, never producer output, origin links or error details.
func readRunStatus(ctx context.Context, g DashboardContentGateway, p project.Principal, request, source []byte) ([]byte, error) {
	var in, page runPage
	if json.Unmarshal(request, &in) != nil || json.Unmarshal(source, &page) != nil || !project.ValidID(in.Project) || !project.ValidID(in.Revision) || page.Project != in.Project || page.Revision != in.Revision || in.Offset != page.Offset || page.Offset < 0 || page.Total < page.Offset || len(page.Items) != min(6, page.Total-page.Offset) {
		return nil, errors.New("run page mismatch")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// Only legacy music references need this project-wide lookup. Share it
	// across the current page, never between users or separate requests.
	musicTasks := sync.OnceValue(func() map[string]string {
		return resolveMusicArtifacts(ctx, g, p, page.Project)
	})
	var group sync.WaitGroup
	for i := range page.Items {
		item := &page.Items[i]
		item.State = "unknown"
		if g == nil || item.Run == "" {
			continue
		}
		switch item.Service {
		case "music", "video", "speech", "image":
		default:
			continue
		}
		group.Add(1)
		go func() {
			defer group.Done()
			task := item.Run
			legacyMusic := item.Service == "music" && musicArtifactID.MatchString(task)
			if legacyMusic {
				task = musicTasks()[item.Run]
				if task == "" || ctx.Err() != nil {
					return
				}
			}
			args := map[string]any{"task_id": task}
			// Some producers only accept the opaque task ID; their own ACL still
			// applies. Speech explicitly requires the project ID.
			scope := ""
			if item.Service == "speech" {
				scope = page.Project
				args["project_id"] = scope
			}
			data, err := mediaCall(ctx, g, p, item.Service+".status", args, scope)
			if err != nil {
				return
			}
			var status producerReceipt
			if json.Unmarshal(data, &status) != nil || status.Task != task || ctx.Err() != nil ||
				status.Project != "" && status.Project != page.Project {
				return
			}
			if (item.Service == "music" || item.Service == "speech") && status.Project != page.Project {
				return
			}
			if legacyMusic && !status.includes(item.Run) {
				return
			}
			switch status.Status {
			case "succeeded", "success", "completed", "done":
				if status.Project == "" && !verifyMediaResult(ctx, g, p, item.Service, page.Project, status) {
					return
				}
				item.State = "completed"
			case "processing", "running", "in_progress", "generating":
				item.State = "running"
			case "pending", "queued", "waiting":
				item.State = "queued"
			case "failed", "error":
				item.State = "failed"
			case "cancelled", "canceled":
				item.State = "cancelled"
			}
		}()
	}
	group.Wait()
	return json.Marshal(page)
}

type producerReceipt struct {
	Task      string `json:"task_id"`
	Project   string `json:"project_id"`
	Status    string `json:"status"`
	Artifact  string `json:"artifact_id"`
	Output    string `json:"output_artifact_id"`
	Artifacts []struct {
		ID string `json:"artifact_id"`
	} `json:"artifacts"`
}

func (r producerReceipt) includes(id string) bool {
	if id == "" {
		return false
	}
	if r.Artifact == id {
		return true
	}
	for _, a := range r.Artifacts {
		if a.ID == id {
			return true
		}
	}
	return false
}

// The legacy image result has no status on success; bind the artifact
// reported by image.status. Never follow or return any download path.
func verifyMediaResult(ctx context.Context, g DashboardContentGateway, p project.Principal, service, projectID string, status producerReceipt) bool {
	if (service != "video" && service != "image") || (service == "image" && status.Artifact == "") {
		return false
	}
	result, err := mediaCall(ctx, g, p, service+".result", map[string]any{"task_id": status.Task}, "")
	var receipt producerReceipt
	if err != nil || ctx.Err() != nil || json.Unmarshal(result, &receipt) != nil ||
		receipt.Task != status.Task || receipt.Project != projectID {
		return false
	}
	if service == "video" {
		// Video services may use either primary output field. Never take a
		// secondary artifact or an inconsistent pair as proof of completion.
		id := receipt.Artifact
		if id == "" {
			id = receipt.Output
		}
		return receipt.Status == "succeeded" && id != "" && strings.TrimSpace(id) == id &&
			(receipt.Output == "" || receipt.Output == id) &&
			(status.Artifact == "" || status.Artifact == id) && (status.Output == "" || status.Output == id)
	}
	return receipt.Artifact == status.Artifact && (receipt.Status == "" || receipt.Status == "completed")
}

var musicArtifactID = regexp.MustCompile(`^art_[0-9a-f]{32}$`)

// Some historical manifests use a music artifact ID as the run locator.
// Keep only the reverse index, and reject incomplete or moving lists.
func resolveMusicArtifacts(ctx context.Context, g DashboardContentGateway, p project.Principal, projectID string) map[string]string {
	const limit = 50
	index := make(map[string]string)
	seen := make(map[string]bool)
	add := func(artifact, task string) {
		if !musicArtifactID.MatchString(artifact) {
			return
		}
		if previous, ok := index[artifact]; ok && previous != task {
			index[artifact] = "" // ambiguous even if one of the tasks later reappears
		} else {
			index[artifact] = task
		}
	}
	total := -1
	for offset := 0; ctx.Err() == nil; offset += limit {
		raw, err := mediaCall(ctx, g, p, "music.list", map[string]any{"project_id": projectID, "limit": limit, "offset": offset}, projectID)
		var page struct {
			Tasks  []producerReceipt `json:"tasks"`
			Offset *int              `json:"offset"`
			Limit  int               `json:"limit"`
			Total  *int              `json:"total"`
		}
		if err != nil || json.Unmarshal(raw, &page) != nil || page.Offset == nil || *page.Offset != offset ||
			page.Limit != limit || page.Total == nil || *page.Total < offset || (total >= 0 && total != *page.Total) ||
			len(page.Tasks) != min(limit, *page.Total-offset) {
			return nil
		}
		total = *page.Total
		for _, task := range page.Tasks {
			if task.Project != projectID || task.Task == "" || seen[task.Task] {
				return nil
			}
			seen[task.Task] = true
			add(task.Artifact, task.Task)
			for _, a := range task.Artifacts {
				add(a.ID, task.Task)
			}
		}
		if len(seen) == total {
			return index
		}
	}
	return nil
}
