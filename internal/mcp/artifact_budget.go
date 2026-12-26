package mcp

import (
	"context"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func (g *Gateway) callArtifactBudget(ctx context.Context, p project.Principal, envelope map[string]any, header string) (any, int, error) {
	return g.callArtifactBudgetPinned(ctx, p, envelope, header, "", "")
}

func (g *Gateway) callArtifactBudgetPinned(ctx context.Context, p project.Principal, envelope map[string]any, header string, version, digest string) (any, int, error) {
	target, _ := envelope["tool"].(string)
	a, _ := envelope["arguments"].(map[string]any)
	if len(envelope) != 2 || a == nil {
		return nil, 400, project.ErrInvalid
	}
	if isMediaArtifactCall(target, a) {
		return g.callMediaArtifactPinned(ctx, p, target, a, header, envelope, version, digest)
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
		if access.WorldDraftID != "" && access.ProjectID == "" {
			return g.callDraftArtifact(ctx, p, access, &ref, "artifact.budget", envelope, version, digest)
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
				return g.callDraftArtifact(ctx, p, project.Access{WorldDraftID: draft}, nil, "artifact.budget", envelope, version, digest)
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
	return g.callPinned(ctx, "artifact.budget", envelope, map[string]string{"X-Project-Id": pid, "X-World-Draft-Id": draft, "X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}, version, digest)
}

const mediaBudgetRefPath = "/v2/artifacts/media/budget-ref"

// A quote must check exact revision membership without recording a version read.
func (g *Gateway) mediaBudgetRef(ctx context.Context, p project.Principal, a project.Access, id string) (project.ContentRef, int, error) {
	if !validMediaID(id) {
		return project.ContentRef{}, 400, project.ErrInvalid
	}
	args := map[string]string{"artifact_id": id}
	if a.WorldDraftID != "" {
		if !project.ValidID(a.WorldDraftID) || !project.ValidID(a.WorldDraftRevisionID) || a.ProjectID != "" || a.RevisionID != "" {
			return project.ContentRef{}, 400, project.ErrInvalid
		}
		args["world_draft_id"] = a.WorldDraftID
	} else {
		if !project.ValidID(a.ProjectID) || !project.ValidID(a.RevisionID) || a.WorldDraftRevisionID != "" {
			return project.ContentRef{}, 400, project.ErrInvalid
		}
		args["project_id"] = a.ProjectID
	}
	var out struct {
		Ref project.ContentRef `json:"content_ref"`
	}
	if err := g.scopedJSON(ctx, p, "artifact", "POST", mediaBudgetRefPath, a.ProjectID, a.WorldDraftID, args, &out); err != nil {
		status, _ := desktopArtifactHTTPError(err)
		return project.ContentRef{}, status, err
	}
	if !out.Ref.Valid() || "vfa1_"+out.Ref.VersionID != id {
		return project.ContentRef{}, 503, project.ErrDependency
	}
	return out.Ref, 200, nil
}
