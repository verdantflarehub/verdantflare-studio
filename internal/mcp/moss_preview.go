package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"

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
	var zero project.ContentVersion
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
	if d.Error != nil || d.Task != task || d.Project != pid || d.Engine != "moss-image" || d.Status != "completed" || d.Received != 1 || len(d.Outputs) != 1 || d.ID != fixed || d.SHA != sha || d.Index == nil || *d.Index != 0 || d.Size < 1 || d.Size > 20<<20 || (d.MIME != "image/png" && d.MIME != "image/jpeg" && d.MIME != "image/webp") {
		return zero, project.ErrForbidden
	}
	o := d.Outputs[0]
	if o.ID != fixed || o.SHA != sha || o.Index == nil || *o.Index != 0 || o.MIME != d.MIME || o.Size != d.Size {
		return zero, project.ErrForbidden
	}
	v, err := g.resolveMediaID(ctx, p, pid, fixed)
	if err != nil {
		return zero, err
	}
	if v.CreatedBy != p.SubjectID || v.Source != (project.Source{Kind: "task_output", ProjectID: pid, ServiceID: "image", RunID: task}) || v.SHA256 != sha || v.Size != d.Size || v.MIME != d.MIME {
		return zero, project.ErrForbidden
	}
	return v, nil
}

func (g *Gateway) MossPreview(ctx context.Context, p project.Principal, pid, task, fixed, sha string) ([]byte, string, error) {
	if !p.Valid() || !project.ValidID(pid) || !imageTransferTask.MatchString(task) || !validMediaID(fixed) || !projectTransferSHA(sha) {
		return nil, "", project.ErrInvalid
	}
	v, err := g.mossVersion(ctx, p, pid, task, fixed, sha)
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
	current, err := g.mossVersion(ctx, p, pid, task, fixed, sha)
	if err != nil || current.ContentRef != v.ContentRef || current.Size != v.Size || current.MIME != v.MIME {
		return nil, "", project.ErrForbidden
	}
	return data, v.MIME, nil
}
