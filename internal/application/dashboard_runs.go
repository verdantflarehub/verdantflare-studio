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
		Task    string `json:"task_id,omitempty"`
	} `json:"items"`
}

// Do not accept an arbitrary run ID or tool from the browser. The list comes
// from Project after its fixed-revision membership check. Only status and a
// verified task locator cross the dashboard boundary, never output or errors.
func readRunStatus(ctx context.Context, g DashboardContentGateway, p project.Principal, request, source []byte) ([]byte, error) {
	var in, page runPage
	if json.Unmarshal(request, &in) != nil || json.Unmarshal(source, &page) != nil || !project.ValidID(in.Project) || !project.ValidID(in.Revision) || page.Project != in.Project || page.Revision != in.Revision || in.Offset != page.Offset || page.Offset < 0 || page.Total < page.Offset || len(page.Items) != min(6, page.Total-page.Offset) {
		return nil, errors.New("run page mismatch")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// Share scoped lookups only within this page and principal.
	videoOrders := sync.OnceValue(func() map[string]videoOrderOutput {
		return resolveVideoOrders(ctx, g, p, page.Project)
	})
	musicTasks := sync.OnceValue(func() map[string]string {
		return resolveMusicArtifacts(ctx, g, p, page.Project)
	})
	var group sync.WaitGroup
	for i := range page.Items {
		item := &page.Items[i]
		item.State, item.Task = "unknown", ""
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
			if item.Service == "video" && strings.HasPrefix(item.Run, "video_order_") {
				if !videoOrderID.MatchString(item.Run) {
					return
				}
				output, ok := videoOrders()[item.Run]
				if ok && ctx.Err() == nil && output.confirmed(ctx, g, p, page.Project) {
					item.State, item.Task = "completed", output.Task
				}
				return
			}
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

var (
	videoOrderID   = regexp.MustCompile(`^video_order_[0-9a-f]{32}$`)
	videoOrderTask = regexp.MustCompile(`^video_task_[0-9a-f]{32}$`)
	videoOutputSHA = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Only a stored single-output order can identify the task behind a take.
// Do not expose the producer's order details or use its private runtime ID.
type videoOrderOutput struct {
	Order      string `json:"order_id"`
	Task       string `json:"task_id"`
	Slot       string `json:"output_id"`
	Generation string `json:"generation"`
	Collection string `json:"collection"`
	Integrity  string `json:"integrity"`
	Delivery   string `json:"delivery"`
}

func resolveVideoOrders(ctx context.Context, g DashboardContentGateway, p project.Principal, pid string) map[string]videoOrderOutput {
	const limit = 50
	index := map[string]videoOrderOutput{}
	seen := map[string]bool{}
	total := -1
	for offset := 0; ctx.Err() == nil; offset += limit {
		raw, err := mediaCall(ctx, g, p, "video.list", map[string]any{"project_id": pid, "view": "orders", "limit": limit, "offset": offset}, pid)
		var page struct {
			Orders []struct {
				ID      string             `json:"order_id"`
				Count   int                `json:"output_count"`
				Outputs []videoOrderOutput `json:"outputs"`
			} `json:"orders"`
			Offset *int `json:"offset"`
			Limit  int  `json:"limit"`
			Total  *int `json:"total"`
		}
		if err != nil || json.Unmarshal(raw, &page) != nil || page.Offset == nil || *page.Offset != offset || page.Limit != limit || page.Total == nil || *page.Total < offset ||
			(total >= 0 && total != *page.Total) || len(page.Orders) != min(limit, *page.Total-offset) {
			return nil
		}
		total = *page.Total
		for _, order := range page.Orders {
			if order.ID == "" || seen[order.ID] {
				return nil
			}
			seen[order.ID] = true
			if order.Count != 1 || len(order.Outputs) != 1 {
				continue
			}
			o := order.Outputs[0]
			if o.Order == order.ID && videoOrderTask.MatchString(o.Task) && o.Slot != "" &&
				o.Generation == "completed" && o.Collection == "stored" && o.Integrity == "passed" &&
				(o.Delivery == "validated" || o.Delivery == "original_only") {
				index[o.Order] = o
			}
		}
		if len(seen) == total {
			return index
		}
	}
	return nil
}

func (o videoOrderOutput) confirmed(ctx context.Context, g DashboardContentGateway, p project.Principal, pid string) bool {
	raw, err := mediaCall(ctx, g, p, "video.status", map[string]any{"task_id": o.Task}, "")
	var status struct {
		producerReceipt
		ID     string           `json:"order_id"`
		Output videoOrderOutput `json:"order"`
	}
	if err != nil || ctx.Err() != nil || json.Unmarshal(raw, &status) != nil ||
		status.Task != o.Task || status.Status != "succeeded" || status.ID != o.Order || status.Output != o ||
		status.Project != "" && status.Project != pid {
		return false
	}
	// Native and versioned execution receipts are validated and projected by
	// the gateway. Neither receipt is a media URL or a creative approval.
	raw, err = mediaCall(ctx, g, p, "video.result", map[string]any{"task_id": o.Task, "execution_proof_only": true}, pid)
	var reply struct {
		Proof struct {
			Schema  int    `json:"schema_version"`
			Task    string `json:"task_id"`
			Order   string `json:"order_id"`
			Status  string `json:"status"`
			Digest  string `json:"sha256"`
			Service string `json:"service_id"`
			Run     string `json:"run_id"`
			Project string `json:"project_id"`
			State   string `json:"state"`
			Outputs []struct {
				SHA  string `json:"sha256"`
				MIME string `json:"mime"`
				Size int64  `json:"size"`
			} `json:"outputs"`
		} `json:"execution_proof"`
	}
	if err != nil || ctx.Err() != nil || json.Unmarshal(raw, &reply) != nil {
		return false
	}
	proof := reply.Proof
	if proof.Project != "" && proof.Project != pid || proof.Order != "" && proof.Order != o.Order || proof.Task != "" && proof.Task != o.Task {
		return false
	}
	if proof.Schema == 0 {
		return proof.Task == o.Task && proof.Order == o.Order && proof.Status == "succeeded" && videoOutputSHA.MatchString(proof.Digest)
	}
	return proof.Schema == 1 && proof.Service == "video" && proof.Run == o.Task && proof.Project == pid &&
		proof.State == "succeeded" && len(proof.Outputs) == 1 && proof.Outputs[0].MIME == "video/mp4" &&
		proof.Outputs[0].Size > 0 && videoOutputSHA.MatchString(proof.Outputs[0].SHA)
}
