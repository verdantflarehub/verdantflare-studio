package mcp

import (
	"context"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func (g *Gateway) callArtifactBudget(ctx context.Context, p project.Principal, envelope map[string]any, header string) (any, int, error) {
	target, _ := envelope["tool"].(string)
	a, _ := envelope["arguments"].(map[string]any)
	if len(envelope) != 2 || a == nil {
		return nil, 400, project.ErrInvalid
	}
	if isMediaArtifactCall(target, a) {
		return g.callMediaArtifact(ctx, p, target, a, header, envelope)
	}
	pid, draft := "", ""
	switch target {
	case "artifact.import":
		pid, _ = a["project_id"].(string)
		if !project.ValidID(pid) || header != "" && header != pid {
			return nil, 400, project.ErrInvalid
		}
		if status, err := g.checkImport(ctx, p, pid, a, true); err != nil {
			return nil, status, err
		}
	case "artifact.read":
		var access project.Access
		var ref project.ContentRef
		if a["access"] == nil {
			return nil, 403, project.ErrForbidden
		}
		if decodeReadScope(a["access"], &access) != nil || decodeReadScope(a["content_ref"], &ref) != nil || header != "" && header != access.ProjectID {
			return nil, 400, project.ErrInvalid
		}
		if status, err := g.checkReadAccess(ctx, p, access, ref); err != nil {
			return nil, status, err
		}
		pid, draft = access.ProjectID, access.WorldDraftID
	case "artifact.write":
		switch a["mode"] {
		case "text", "prepare":
			source, _ := a["source"].(map[string]any)
			pid, _ = source["project_id"].(string)
			draft, _ = source["world_draft_id"].(string)
			if draft != "" {
				if header != "" || pid != "" || a["mode"] != "prepare" {
					return nil, 400, project.ErrInvalid
				}
				if status, err := g.checkDraftMedia(ctx, p, project.Access{WorldDraftID: draft}, nil); err != nil {
					return nil, status, err
				}
			} else {
				if !project.ValidID(pid) || header != "" && pid != header {
					return nil, 400, project.ErrInvalid
				}
				if status, err := g.budgetWriteAccess(ctx, p, pid); err != nil {
					return nil, status, err
				}
			}
		case "commit", "status":
		default:
			return nil, 400, project.ErrInvalid
		}
	case "artifact.delete":
	default:
		return nil, 404, project.ErrNotFound
	}
	if header != "" && pid != header {
		return nil, 400, project.ErrInvalid
	}
	return g.call(ctx, "artifact.budget", envelope, map[string]string{"X-Project-Id": pid, "X-World-Draft-Id": draft, "X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID})
}
