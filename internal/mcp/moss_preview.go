package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"regexp"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type mossOutput struct {
	ID    string `json:"artifact_id"`
	Size  int64  `json:"size_bytes"`
	MIME  string `json:"media_type"`
	SHA   string `json:"sha256"`
	Index *int   `json:"index"`
}

// A creation-space output need not be published in a project revision.
// Match the visible Image task with the original Station record on every read.
func (g *Gateway) mossVersion(ctx context.Context, p project.Principal, pid, task, fixed, sha string) (project.ContentVersion, error) {
	return g.imageOutputVersion(ctx, p, pid, task, fixed, sha, 0, true)
}

func (g *Gateway) imageOutputVersion(ctx context.Context, p project.Principal, pid, task, fixed, sha string, index int, mossOnly bool) (project.ContentVersion, error) {
	var zero project.ContentVersion
	v, err := g.resolveMediaID(ctx, p, pid, fixed)
	if err != nil {
		return zero, err
	}
	if v.CreatedBy != p.SubjectID {
		if mossOnly || v.SHA256 != sha || !g.visibleWork(ctx, p, "image", task, v, index, "") {
			return zero, project.ErrForbidden
		}
		return v, nil
	}
	result, status, err := g.CallVerified(ctx, "image.result", map[string]any{"task_id": task}, p, pid)
	if err != nil || status != 200 {
		return zero, project.ErrForbidden
	}
	var reply struct {
		Failed bool `json:"isError"`
		Data   struct {
			mossOutput
			Task     string          `json:"task_id"`
			Project  string          `json:"project_id"`
			Engine   string          `json:"engine"`
			Order    string          `json:"order_id"`
			Status   string          `json:"status"`
			Received int             `json:"received_count"`
			Outputs  []mossOutput    `json:"outputs"`
			Error    json.RawMessage `json:"error"`
		} `json:"structuredContent"`
	}
	raw, err := json.Marshal(result)
	if err != nil || json.Unmarshal(raw, &reply) != nil || reply.Failed {
		return zero, project.ErrForbidden
	}
	d := reply.Data
	if d.Error != nil || d.Task != task || d.Project != pid || d.Status != "completed" || d.Received < 1 || d.Received != len(d.Outputs) ||
		(mossOnly && (d.Engine != "moss-image" || d.Received != 1)) {
		return zero, project.ErrForbidden
	}
	first := d.Outputs[0]
	if d.Index == nil || first.Index == nil || *d.Index != *first.Index || d.ID != first.ID || d.SHA != first.SHA || d.MIME != first.MIME || d.Size != first.Size {
		return zero, project.ErrForbidden
	}
	seen, ids := map[int]bool{}, map[string]bool{}
	var selected mossOutput
	for _, o := range d.Outputs {
		if o.Index == nil || *o.Index < 0 || seen[*o.Index] || ids[o.ID] || !validMediaID(o.ID) {
			return zero, project.ErrForbidden
		}
		seen[*o.Index], ids[o.ID] = true, true
		if *o.Index == index {
			selected = o
		}
	}
	if selected.ID != fixed || selected.SHA != sha || selected.Size < 1 || selected.Size > 20<<20 ||
		(selected.MIME != "image/png" && selected.MIME != "image/jpeg" && selected.MIME != "image/webp") {
		return zero, project.ErrForbidden
	}
	if !matchesImageSource(v.Source, pid, task, d.Order, d.Engine) || v.SHA256 != sha || v.Size != selected.Size || v.MIME != selected.MIME {
		return zero, project.ErrForbidden
	}
	return v, nil
}

func matchesImageSource(actual project.Source, pid, task, order, engine string) bool {
	source := project.Source{Kind: "task_output", ProjectID: pid, ServiceID: "image", RunID: task}
	if engine != "moss-image" {
		if order != "" {
			source.RunID = order
		}
		source.TaskID = actual.TaskID
		// Image verifies the worker binding against the committed slot before exposing its fixed ID.
		if actual.ServiceID == "comfyui" && actual.RunID != "" && (source.TaskID == "" || source.TaskID == actual.RunID) {
			source.ServiceID, source.RunID = "comfyui", actual.RunID
		} else if id, parseErr := uuid.Parse(source.TaskID); parseErr != nil || id == uuid.Nil || id.String() != source.TaskID {
			return false
		}
	}
	return actual == source
}

func (g *Gateway) ImageOriginalPreview(ctx context.Context, p project.Principal, pid, task, fixed, sha string, index int) ([]byte, string, error) {
	if !p.Valid() || !project.ValidID(pid) || !imageTransferTask.MatchString(task) || !validMediaID(fixed) || !projectTransferSHA(sha) || index < 0 {
		return nil, "", project.ErrInvalid
	}
	return g.previewReference(ctx, p, sha, func() (project.ContentVersion, error) {
		return g.imageOutputVersion(ctx, p, pid, task, fixed, sha, index, false)
	})
}

func (g *Gateway) MossPreview(ctx context.Context, p project.Principal, pid, task, fixed, sha string) ([]byte, string, error) {
	if !p.Valid() || !project.ValidID(pid) || !imageTransferTask.MatchString(task) || !validMediaID(fixed) || !projectTransferSHA(sha) {
		return nil, "", project.ErrInvalid
	}
	return g.previewReference(ctx, p, sha, func() (project.ContentVersion, error) { return g.mossVersion(ctx, p, pid, task, fixed, sha) })
}

var videoReferenceTask = regexp.MustCompile(`^(video_task_[0-9a-f]{32}|vec-[0-9]{14}-[0-9]{4,})$`)

func (g *Gateway) VideoReferencePreview(ctx context.Context, p project.Principal, pid, task, fixed, sha string, index int) ([]byte, string, error) {
	if !p.Valid() || !project.ValidID(pid) || !videoReferenceTask.MatchString(task) || !validMediaID(fixed) || !projectTransferSHA(sha) || index < 0 || index >= 9 {
		return nil, "", project.ErrInvalid
	}
	return g.previewReference(ctx, p, sha, func() (project.ContentVersion, error) {
		var zero project.ContentVersion
		result, status, err := g.CallVerified(ctx, "video.status", map[string]any{"task_id": task}, p, pid)
		if err != nil || status != 200 {
			return zero, project.ErrForbidden
		}
		var reply struct {
			Failed bool `json:"isError"`
			Data   struct {
				Task    string          `json:"task_id"`
				Alias   string          `json:"video_task_id"`
				Project string          `json:"project_id"`
				Error   json.RawMessage `json:"error"`
				Mapping []struct {
					Role string `json:"role"`
					ID   string `json:"artifact_id"`
					SHA  string `json:"sha256"`
				} `json:"reference_mapping"`
			} `json:"structuredContent"`
		}
		raw, err := json.Marshal(result)
		if err != nil || json.Unmarshal(raw, &reply) != nil || reply.Failed {
			return zero, project.ErrForbidden
		}
		d := reply.Data
		if d.Error != nil || d.Task != task || d.Alias != task || d.Project != pid || index >= len(d.Mapping) || len(d.Mapping) > 9 {
			return zero, project.ErrForbidden
		}
		for _, item := range d.Mapping {
			if item.Role != "images" || !validMediaID(item.ID) || !projectTransferSHA(item.SHA) {
				return zero, project.ErrForbidden
			}
		}
		if item := d.Mapping[index]; item.ID != fixed || item.SHA != sha {
			return zero, project.ErrForbidden
		}
		v, err := g.resolveMediaID(ctx, p, pid, fixed)
		if err != nil {
			return zero, err
		}
		if v.CreatedBy != p.SubjectID || v.SHA256 != sha || v.Size <= 0 || v.Size > 20<<20 || (v.MIME != "image/png" && v.MIME != "image/jpeg" && v.MIME != "image/webp") {
			return zero, project.ErrForbidden
		}
		if v.Source == (project.Source{Kind: "user_import", ProjectID: pid}) {
			return v, nil
		}
		if v.Source.ServiceID == "image" && imageTransferTask.MatchString(v.Source.RunID) {
			return g.mossVersion(ctx, p, pid, v.Source.RunID, fixed, sha)
		}
		return zero, project.ErrForbidden
	})
}

func (g *Gateway) previewReference(ctx context.Context, p project.Principal, sha string, resolve func() (project.ContentVersion, error)) ([]byte, string, error) {
	v, err := resolve()
	if err != nil {
		return nil, "", err
	}
	q := url.Values{"store_id": {v.StoreID}, "artifact_id": {v.ArtifactID}}
	resp, status, err := g.transfer(ctx, p, "GET", "/v2/artifacts/"+v.VersionID+"/content", q.Encode(), nil, 0, "", "")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if status != 200 || resp.ContentLength != v.Size || resp.Header.Get("Content-Type") != v.MIME || resp.Header.Get("Content-Encoding") != "" {
		return nil, "", project.ErrDependency
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, v.Size+1))
	digest := sha256.Sum256(data)
	if err != nil || int64(len(data)) != v.Size || hex.EncodeToString(digest[:]) != sha {
		return nil, "", project.ErrDependency
	}
	current, err := resolve()
	if err != nil || current.ContentRef != v.ContentRef || current.Size != v.Size || current.MIME != v.MIME ||
		current.CreatedBy != v.CreatedBy || current.Source != v.Source || current.SHA256 != v.SHA256 {
		return nil, "", project.ErrForbidden
	}
	return data, v.MIME, nil
}
