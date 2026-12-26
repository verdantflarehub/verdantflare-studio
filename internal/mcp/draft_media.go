package mcp

import (
	"context"
	"io"
	"net/http"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func (g *Gateway) checkDraftMedia(ctx context.Context, p project.Principal, a project.Access, ref *project.ContentRef) (int, error) {
	if !project.ValidID(a.WorldDraftID) || a != (project.Access{WorldDraftID: a.WorldDraftID, WorldDraftRevisionID: a.WorldDraftRevisionID}) {
		return 400, project.ErrInvalid
	}
	args := map[string]any{"world_draft_id": a.WorldDraftID, "action": "write"}
	if ref != nil {
		if !ref.Valid() || !project.ValidID(a.WorldDraftRevisionID) {
			return 400, project.ErrInvalid
		}
		args["action"] = "read"
		args["content_ref"] = ref
		args["world_draft_revision_id"] = a.WorldDraftRevisionID
	} else if a.WorldDraftRevisionID != "" {
		return 400, project.ErrInvalid
	}
	var out struct {
		Allowed bool   `json:"allowed"`
		DraftID string `json:"world_draft_id"`
		Action  string `json:"action"`
	}
	if err := g.scopedJSON(ctx, p, "world", "POST", "/internal/v1/world/authorize_draft_media", "", "", args, &out); err != nil {
		if err == project.ErrForbidden || err == project.ErrNotFound {
			return 403, project.ErrForbidden
		}
		return 503, project.ErrDependency
	}
	if !out.Allowed || out.DraftID != a.WorldDraftID || out.Action != args["action"] {
		return 503, project.ErrDependency
	}
	return 200, nil
}

// Check the same draft and immutable read reference on both sides of the RPC.
// A nil reference denotes a write, including preparation and deduplication.
func (g *Gateway) callDraftArtifact(ctx context.Context, p project.Principal, a project.Access, ref *project.ContentRef, name string, args map[string]any, version, digest string) (any, int, error) {
	if status, err := g.checkDraftMedia(ctx, p, a, ref); err != nil {
		return nil, status, err
	}
	headers := map[string]string{
		"X-World-Draft-Id": a.WorldDraftID, "X-User-Id": p.SubjectID,
		"X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID,
	}
	result, status, err := g.callPinned(ctx, name, args, headers, version, digest)
	if err != nil || status != http.StatusOK {
		return result, status, err
	}
	if code, err := g.checkDraftMedia(ctx, p, a, ref); err != nil {
		return nil, code, err
	}
	return result, status, nil
}

func (g *Gateway) resolveDraftVersion(ctx context.Context, p project.Principal, draft, id string) (project.ContentVersion, int, error) {
	var v project.ContentVersion
	if !validMediaID(id) || !project.ValidID(draft) {
		return v, 400, project.ErrInvalid
	}
	if err := g.scopedJSON(ctx, p, "artifact", "POST", "/v2/artifacts/media/resolve", "", draft, map[string]string{"world_draft_id": draft, "artifact_id": id}, &v); err != nil {
		status, _ := desktopArtifactHTTPError(err)
		return project.ContentVersion{}, status, err
	}
	if !v.ContentRef.Valid() || !validDesktopReadVersion(v, v.ContentRef, p.OrganizationID) || v.Source.WorldDraftID != draft || v.Source.ProjectID != "" || v.CreatedBy != p.SubjectID || "vfa1_"+v.VersionID != id {
		return project.ContentVersion{}, 503, project.ErrDependency
	}
	return v, 200, nil
}

// DraftImportVersion supplies the existing manifest format to the World dashboard.
func (g *Gateway) DraftImportVersion(ctx context.Context, p project.Principal, draft, id string) (project.ContentVersion, int, error) {
	if status, err := g.checkDraftMedia(ctx, p, project.Access{WorldDraftID: draft}, nil); err != nil {
		return project.ContentVersion{}, status, err
	}
	v, status, err := g.resolveDraftVersion(ctx, p, draft, id)
	if err != nil {
		return project.ContentVersion{}, status, err
	}
	return g.draftWriteReceipt(ctx, p, draft, v)
}

func (g *Gateway) PutDraftMedia(ctx context.Context, p project.Principal, draft, uploadID string, body io.Reader, length int64) (*http.Response, int, error) {
	if !project.ValidID(uploadID) || body == nil || length <= 0 {
		return nil, 400, project.ErrInvalid
	}
	if !project.ValidID(draft) {
		return nil, 400, project.ErrInvalid
	}
	path := "/v2/artifacts/uploads/" + uploadID
	if status, err := g.checkMediaUpload(ctx, p, "", draft, uploadID); err != nil {
		return nil, status, err
	}
	if status, err := g.checkDraftMedia(ctx, p, project.Access{WorldDraftID: draft}, nil); err != nil {
		return nil, status, err
	}
	return g.transfer(ctx, p, "PUT", path+"/content", "", body, length, "", draft)
}

// CommitDraftUpload keeps the old dashboard response shape while binding
// the opaque upload to the active draft on both services.
func (g *Gateway) CommitDraftUpload(ctx context.Context, p project.Principal, draft, uploadID string) (project.ContentVersion, int, error) {
	var v project.ContentVersion
	if !project.ValidID(uploadID) {
		return v, 400, project.ErrInvalid
	}
	if status, err := g.checkDraftMedia(ctx, p, project.Access{WorldDraftID: draft}, nil); err != nil {
		return v, status, err
	}
	if err := g.scopedJSON(ctx, p, "artifact", "POST", "/v2/artifacts/uploads/"+uploadID+"/commit", "", draft, nil, &v); err != nil {
		status, _ := desktopArtifactHTTPError(err)
		return project.ContentVersion{}, status, err
	}
	return g.draftWriteReceipt(ctx, p, draft, v)
}

// A draft can close while Artifact resolves or commits a version.
func (g *Gateway) draftWriteReceipt(ctx context.Context, p project.Principal, draft string, v project.ContentVersion) (project.ContentVersion, int, error) {
	if status, err := g.checkDraftMedia(ctx, p, project.Access{WorldDraftID: draft}, nil); err != nil {
		return project.ContentVersion{}, status, err
	}
	return v, 200, nil
}

// The desktop upload registry currently binds projects only. Narrow the
// cloned schema after checking the full upstream directory pin. Nested
// legacy source/access objects retain their separate validation.
func limitDesktopDraftMedia(tool *ToolDefinition) {
	schema := tool.InputSchema
	branches, ok := schema["oneOf"].([]any)
	if !ok {
		return
	}
	keep := branches[:0]
	for _, branch := range branches {
		obj, _ := branch.(map[string]any)
		required, _ := obj["required"].([]any)
		draft := false
		for _, key := range required {
			if key == "world_draft_id" {
				draft = true
				break
			}
		}
		if !draft {
			keep = append(keep, branch)
		}
	}
	if len(keep) == len(branches) {
		return
	}
	schema["oneOf"] = keep
	props, _ := schema["properties"].(map[string]any)
	delete(props, "world_draft_id")
	delete(props, "world_draft_revision_id")
	tool.Description += " Desktop fixed-ID media operations require a project."
}
