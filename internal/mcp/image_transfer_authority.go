package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type ImageTransferTarget struct {
	Kind      string `json:"kind"`
	ProjectID string `json:"project_id"`
	TaskID    string `json:"task_id"`
	VersionID string `json:"version_id"`
}
type ImageTransferRequest struct {
	Action     string              `json:"action"`
	Target     ImageTransferTarget `json:"target"`
	ContentRef project.ContentRef  `json:"content_ref"`
}

var imageTransferTask = regexp.MustCompile(`^imgtask-[0-9a-f]{16}$`)
var imageTransferVersion = regexp.MustCompile(`^art-[0-9a-f]{16}$`)

func validImageTransfer(r ImageTransferRequest) bool {
	return r.Action == "read" && r.Target.Kind == "image" && project.ValidID(r.Target.ProjectID) && imageTransferTask.MatchString(r.Target.TaskID) && imageTransferVersion.MatchString(r.Target.VersionID) && r.ContentRef.Valid()
}

// AuthorizeImageTransfer consumes Image-owned fixed output and current project
// facts. Callers must derive p from the trusted credential boundary. This query
// never calls Artifact, generates media, caches permission or retries a request.
func (g *Gateway) AuthorizeImageTransfer(ctx context.Context, p project.Principal, input ImageTransferRequest) (string, error) {
	if !p.Valid() {
		return "", project.ErrForbidden
	}
	if !validImageTransfer(input) {
		return "", project.ErrInvalid
	}
	if g == nil || g.httpClient == nil {
		return "", project.ErrDependency
	}
	origin, ok := g.imageTransferOrigin()
	if !ok {
		return "", project.ErrDependency
	}
	token := g.resolveToken("image")
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return "", project.ErrDependency
	}
	raw, e := json.Marshal(input)
	if e != nil || len(raw) > 16<<10 {
		return "", project.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "POST", origin+"/internal/v1/image/authorize_transfer", bytes.NewReader(raw))
	if e != nil {
		return "", project.ErrDependency
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-User-Id", p.SubjectID)
	req.Header.Set("X-Organization-Id", p.OrganizationID)
	req.Header.Set("X-Request-Id", p.RequestID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	client := &http.Client{Transport: g.httpClient.Transport, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return "", project.ErrDependency
	}
	defer resp.Body.Close()
	if resp.ContentLength > 16<<10 || resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) != 0 || len(resp.Header.Values("Content-Type")) != 1 || resp.Header.Get("Content-Type") != "application/json" || len(resp.Header.Values("Content-Length")) > 1 {
		return "", project.ErrDependency
	}
	if resp.StatusCode != 200 {
		var failure struct {
			Code string `json:"code"`
		}
		if strictjson.Decode(resp.Body, 16<<10, &failure) != nil {
			return "", project.ErrDependency
		}
		switch {
		case resp.StatusCode == 403 && failure.Code == "forbidden":
			return "", project.ErrForbidden
		case resp.StatusCode == 400 && failure.Code == "invalid_argument":
			return "", project.ErrInvalid
		default:
			return "", project.ErrDependency
		}
	}
	var out struct {
		Allowed    bool                `json:"allowed"`
		Action     string              `json:"action"`
		Target     ImageTransferTarget `json:"target"`
		ContentRef project.ContentRef  `json:"content_ref"`
		Revision   string              `json:"authorization_revision"`
	}
	if strictjson.Decode(resp.Body, 16<<10, &out) != nil || !out.Allowed || out.Action != input.Action || out.Target != input.Target || out.ContentRef != input.ContentRef || !projectTransferSHA(out.Revision) {
		return "", project.ErrDependency
	}
	return out.Revision, nil
}

// Image's private transfer route shares the registered MCP listener. It does
// not inherit Project/World's separate-listener configuration or accept URLs
// from a caller. The MCP path must be exact before removing it from the origin.
func (g *Gateway) imageTransferOrigin() (string, bool) {
	endpoint, ok := g.ServiceEndpoint("image")
	if !ok || strings.Contains(endpoint, "#") {
		return "", false
	}
	u, e := url.Parse(endpoint)
	if e != nil || u.Path != "/mcp" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery {
		return "", false
	}
	u.Path = ""
	return businessOrigin(u.String(), false)
}

// AuthorizeTransfer returns a one-query permission fact, never a download token.
// A claimed ContentRef or source cannot grant access: Image independently checks
// its immutable task/version binding and current object ACL on every query.
func (d *DesktopImage) AuthorizeTransfer(ctx context.Context, resolve DesktopArtifactIdentity, input ImageTransferRequest) (string, error) {
	if !validImageTransfer(input) {
		return "", project.ErrInvalid
	}
	a, e := d.identity(ctx, resolve, nil)
	if e != nil {
		return "", e
	}
	if e = d.current(); e != nil {
		return "", e
	}
	revision, callErr := d.gateway.AuthorizeImageTransfer(ctx, a.Principal(), input)
	if _, e = d.identity(ctx, resolve, a); e != nil {
		return "", e
	}
	if e = d.current(); e != nil {
		return "", e
	}
	if callErr != nil {
		return "", callErr
	}
	return revision, nil
}
