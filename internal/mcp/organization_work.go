package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// A peer can read an existing, visible output without polling or recovering
// the author's order. The task service checks Project access and ratings as
// the viewer. The immutable Station version must independently match the slot.
func (g *Gateway) visibleWork(ctx context.Context, p project.Principal, domain, task string, v project.ContentVersion, index int, name string) bool {
	source := v.Source
	if v.OrganizationID != p.OrganizationID || source != (project.Source{Kind: "task_output", ProjectID: source.ProjectID,
		ServiceID: domain, RunID: source.RunID, TaskID: source.TaskID}) ||
		!project.ValidID(source.ProjectID) || source.RunID == "" || v.Size < 1 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	headers := map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}
	resp, status, err := g.legacyMediaContent(ctx, domain, domain+".result", "/api/tasks/"+task, "", headers)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if status != 200 || resp.Header.Get("Content-Encoding") != "" {
		return false
	}
	raw, err := strictjson.ReadValue(resp.Body, 2<<20)
	if err != nil {
		return false
	}
	fixed := "vfa1_" + v.VersionID
	matches := 0
	switch domain {
	case "image":
		var d struct {
			Task    string `json:"task_id"`
			Project string `json:"project_id"`
			Order   string `json:"order_id"`
			Engine  string `json:"engine"`
			Status  string `json:"status"`
			Outputs []struct {
				mossOutput
				Receipt *struct {
					ID   string `json:"artifact_id"`
					SHA  string `json:"sha256"`
					Size int64  `json:"size"`
				} `json:"station_receipt"`
			} `json:"outputs"`
		}
		if json.Unmarshal(raw, &d) != nil || d.Task != task || d.Project != source.ProjectID || d.Status != "completed" ||
			d.Engine == "" || !matchesImageSource(source, d.Project, task, d.Order, d.Engine) || v.Size > 20<<20 ||
			(v.MIME != "image/png" && v.MIME != "image/jpeg" && v.MIME != "image/webp") {
			return false
		}
		for _, o := range d.Outputs {
			r := o.Receipt
			if o.Index == nil || *o.Index < 0 || (strings.HasPrefix(o.ID, "vfa1_") && (r == nil || r.ID != o.ID)) {
				return false
			}
			if *o.Index != index && (r == nil || r.ID != fixed) {
				continue
			}
			if *o.Index != index || r == nil || r.ID != fixed || r.SHA != v.SHA256 || r.Size != v.Size ||
				o.Size != v.Size || o.SHA != v.SHA256 || o.MIME != v.MIME {
				return false
			}
			matches++
		}
	case "speech":
		var d struct {
			ID   string `json:"task_id"`
			Task struct {
				ID      string       `json:"task_id"`
				Run     string       `json:"runtime_task_id"`
				Project string       `json:"project_id"`
				Status  string       `json:"status"`
				Outputs []speechClip `json:"outputs"`
			} `json:"task"`
		}
		if json.Unmarshal(raw, &d) != nil || d.ID != task || d.Task.ID != task || d.Task.Project != source.ProjectID ||
			d.Task.Status != "succeeded" || source.TaskID != task || source.RunID != d.Task.Run ||
			v.MIME != "audio/wav" || v.Size < 44 || v.Size > 32<<20 || (name != "original.wav" && name != "editing.wav") {
			return false
		}
		for _, o := range d.Task.Outputs {
			if o.Name != name && o.ID != fixed {
				continue
			}
			if o.Name != name || o.ID != fixed || o.MIME != v.MIME || o.SHA != v.SHA256 || o.Size != v.Size {
				return false
			}
			matches++
		}
	}
	return matches == 1
}
