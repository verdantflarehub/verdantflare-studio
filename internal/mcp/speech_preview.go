package mcp

import (
	"context"
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"strings"
)

type speechClip struct {
	Name string `json:"name"`
	ID   string `json:"artifact_id"`
	SHA  string `json:"sha256"`
	MIME string `json:"mime"`
	Size int64  `json:"size"`
}

func (g *Gateway) SpeechPreview(ctx context.Context, p project.Principal, pid, task, revision, voice, name, fixed, sha string) ([]byte, string, error) {
	if !p.Valid() || !project.ValidID(pid) || !validMediaID(fixed) || !projectTransferSHA(sha) {
		return nil, "", project.ErrInvalid
	}
	tool := "speech.result"
	args := map[string]any{"project_id": pid}
	if task == "" {
		if !project.ValidID(revision) || !strings.HasPrefix(voice, "v-") || !project.ValidID(strings.TrimPrefix(voice, "v-")) || name != "" {
			return nil, "", project.ErrInvalid
		}
		tool = "speech.voices"
		args["revision_id"] = revision
	} else {
		if !project.ValidID(task) || revision != "" || voice != "" || (name != "original.wav" && name != "editing.wav") {
			return nil, "", project.ErrInvalid
		}
		args["task_id"] = task
	}
	return g.previewReference(ctx, p, sha, func() (project.ContentVersion, error) {
		var zero project.ContentVersion
		v, err := g.resolveMediaID(ctx, p, pid, fixed)
		if err != nil {
			return zero, err
		}
		if v.CreatedBy != p.SubjectID {
			if task == "" || v.SHA256 != sha || !g.visibleWork(ctx, p, "speech", task, v, 0, name) {
				return zero, project.ErrForbidden
			}
			return v, nil
		}
		result, status, err := g.CallVerified(ctx, tool, args, p, pid)
		if err != nil || status != 200 {
			return zero, project.ErrForbidden
		}
		var reply struct {
			Failed bool `json:"isError"`
			Data   struct {
				Project  string       `json:"project_id"`
				Task     string       `json:"task_id"`
				Run      string       `json:"runtime_task_id"`
				Status   string       `json:"status"`
				Revision string       `json:"revision_id"`
				Outputs  []speechClip `json:"outputs"`
				Voices   []struct {
					ID         string     `json:"voice_id"`
					Path       string     `json:"path"`
					Source     string     `json:"voice_source"`
					Compatible bool       `json:"compatible"`
					Reference  speechClip `json:"reference"`
				} `json:"voices"`
			} `json:"structuredContent"`
		}
		raw, err := json.Marshal(result)
		if err != nil || json.Unmarshal(raw, &reply) != nil || reply.Failed || reply.Data.Project != pid {
			return zero, project.ErrForbidden
		}
		d := reply.Data
		matches := 0
		var clip speechClip
		source := project.Source{Kind: "user_import", ProjectID: pid}
		limit := int64(2 << 20)
		if task == "" {
			if d.Revision != revision {
				return zero, project.ErrForbidden
			}
			for _, v := range d.Voices {
				if v.ID == voice && v.Source == "project_candidate" && v.Path == "speech/voices/"+voice+"/profile.json" && v.Compatible {
					matches++
					clip = v.Reference
				}
			}
		} else {
			if d.Task != task || d.Status != "succeeded" || d.Run == "" {
				return zero, project.ErrForbidden
			}
			for _, o := range d.Outputs {
				if o.Name == name {
					matches++
					clip = o
				}
			}
			if clip.MIME != "audio/wav" || clip.Size < 44 {
				return zero, project.ErrForbidden
			}
			source = project.Source{Kind: "task_output", ProjectID: pid, ServiceID: "speech", TaskID: task, RunID: d.Run}
			limit = 32 << 20
		}
		if matches != 1 || clip.ID != fixed || clip.SHA != sha {
			return zero, project.ErrForbidden
		}
		if v.Source != source || v.MIME != "audio/wav" || v.Size < 44 || v.Size > limit || v.SHA256 != sha || (clip.Size != 0 && clip.Size != v.Size) {
			return zero, project.ErrForbidden
		}
		return v, nil
	})
}
