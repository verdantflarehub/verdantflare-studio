package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// The published read authority checks current membership and the exact file
// triple in a fixed revision. A download descriptor is not a reusable grant.
func (g *Gateway) checkPublishedContent(ctx context.Context, p project.Principal, a project.Access, ref project.ContentRef) (int, error) {
	if !ref.Valid() || !project.ValidID(a.ProjectID) || !project.ValidID(a.RevisionID) || a != (project.Access{ProjectID: a.ProjectID, RevisionID: a.RevisionID}) {
		return 400, project.ErrInvalid
	}
	// Only the authenticated tenant and reference identify the version here.
	// Never substitute source ownership for the requested revision.
	permission := project.Permission{Action: "read", Access: &a, Version: &project.ContentVersion{ContentRef: ref, OrganizationID: p.OrganizationID}}
	return g.checkContentPermission(ctx, p, permission)
}

func (g *Gateway) checkImport(ctx context.Context, p project.Principal, id string, args map[string]any, quote bool) (int, error) {
	if raw, ok := args["content_ref"]; ok {
		var ref project.ContentRef
		revision, _ := args["revision_id"].(string)
		if _, mixed := args["source_url"]; mixed || decodeReadScope(raw, &ref) != nil {
			return 400, project.ErrInvalid
		}
		return g.checkPublishedContent(ctx, p, project.Access{ProjectID: id, RevisionID: revision}, ref)
	}
	if url, _ := args["source_url"].(string); url == "" {
		return 400, project.ErrInvalid
	}
	// authorize_content only accepts reads pinned to a published revision.
	if quote {
		return g.budgetWriteAccess(ctx, p, id)
	}
	_, status, err := g.writableProject(ctx, p, id)
	return status, err
}

func (g *Gateway) checkContentPermission(ctx context.Context, p project.Principal, permission project.Permission) (int, error) {
	origin, ok := g.BusinessEndpoint("project")
	token := g.resolveToken("project")
	if !ok || len(token) < 32 || g.httpClient == nil {
		return 503, project.ErrDependency
	}
	body, err := json.Marshal(permission)
	if err != nil {
		return 400, project.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/internal/v1/project/authorize_content", bytes.NewReader(body))
	if err != nil {
		return 503, project.ErrDependency
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-User-Id", p.SubjectID)
	req.Header.Set("X-Organization-Id", p.OrganizationID)
	req.Header.Set("X-Request-Id", p.RequestID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	client := http.Client{Transport: g.httpClient.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return 503, project.ErrDependency
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
		return 403, project.ErrForbidden
	}
	var reply struct {
		Allowed bool `json:"allowed"`
	}
	if resp.StatusCode != http.StatusOK || resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) != 0 ||
		len(resp.Header.Values("X-Request-Id")) != 1 || resp.Header.Get("X-Request-Id") != p.RequestID ||
		len(resp.Header.Values("Content-Type")) != 1 || resp.Header.Get("Content-Type") != "application/json" ||
		strictjson.Decode(resp.Body, 16<<10, &reply) != nil {
		return 503, project.ErrDependency
	}
	if !reply.Allowed {
		return 403, project.ErrForbidden
	}
	return 200, nil
}

// Accept both decoded MCP parameters and the typed Dashboard arguments.
func decodeReadScope(value any, dest any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return project.ErrInvalid
	}
	return strictjson.Decode(bytes.NewReader(raw), 16<<10, dest)
}
