package mcp

import (
	"context"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// Check the live task and its exact
// role on both descriptor creation and download. Never use an unscoped GET.
func (g *Gateway) TelaMedia(ctx context.Context, p project.Principal, a project.Access, task, role, fixed string) (project.ContentVersion, string, int, error) {
	pid := a.ProjectID
	var zero project.ContentVersion
	if !p.Valid() || !project.ValidID(pid) || !telaTask.MatchString(task) || !validMediaID(fixed) || role != "output" && !telaRole.MatchString(role) {
		return zero, "", 400, project.ErrInvalid
	}
	result, status, err := g.CallVerified(ctx, "tela.status", map[string]any{"task_id": task, "project_id": pid}, p, pid)
	if err != nil || status != 200 {
		return zero, "", status, err
	}
	wrapper, _ := result.(map[string]any)
	data, _ := wrapper["structuredContent"].(map[string]any)
	if wrapper["isError"] != false || data["task_id"] != task || data["project_id"] != pid {
		return zero, "", 403, project.ErrForbidden
	}
	inputs, _ := data["fixed_inputs"].(map[string]string)
	if role == "output" {
		if data["status"] != "succeeded" || data["artifact_id"] != fixed {
			return zero, "", 403, project.ErrForbidden
		}
	} else if inputs[role] != fixed {
		return zero, "", 403, project.ErrForbidden
	}
	if a.RevisionID == "" {
		snap, err := g.projectSnapshot(ctx, p, pid, false)
		if err != nil {
			status, _ := desktopArtifactHTTPError(err)
			return zero, "", status, err
		}
		a.RevisionID = snap.RevisionID
	}
	v, status, err := g.PublishedMedia(ctx, p, a, fixed)
	if err != nil || status != 200 {
		return zero, "", status, err
	}
	if role == "output" && (v.SHA256 != data["output_sha256"] || v.MIME != "video/mp4") {
		return zero, "", 503, project.ErrDependency
	}
	return v, a.RevisionID, 200, nil
}
