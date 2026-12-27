package mcp

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// TransferScope recognizes only the public binary routes. It never accepts a
// destination URL, internal retention operation, or ambiguous access scope.
func TransferScope(method, path, query string) (string, error) {
	parts := strings.Split(path, "/")
	if method == "PUT" && len(parts) == 6 && parts[0] == "" && parts[1] == "v2" && parts[2] == "artifacts" && parts[3] == "uploads" && project.ValidID(parts[4]) && parts[5] == "content" && query == "" {
		return "", nil
	}
	if method != "GET" || len(parts) != 5 || parts[0] != "" || parts[1] != "v2" || parts[2] != "artifacts" || !project.ValidID(parts[3]) || parts[4] != "content" {
		return "", errors.New("invalid content route")
	}
	q, err := url.ParseQuery(query)
	allowed := map[string]bool{"store_id": true, "artifact_id": true, "project_id": true, "project_revision_id": true, "asset_id": true, "asset_version_id": true, "world_draft_id": true, "world_draft_revision_id": true}
	if err != nil {
		return "", errors.New("invalid content query")
	}
	for k, v := range q {
		if !allowed[k] || len(v) != 1 || !project.ValidID(v[0]) {
			return "", errors.New("invalid content query")
		}
	}
	if !project.ValidID(q.Get("store_id")) || !project.ValidID(q.Get("artifact_id")) {
		return "", errors.New("missing content identity")
	}
	hasProject, hasAsset, hasDraft := q.Get("project_id") != "", q.Get("asset_id") != "", q.Get("world_draft_id") != ""
	if hasProject != (q.Get("project_revision_id") != "") || hasAsset != (q.Get("asset_version_id") != "") || hasDraft != (q.Get("world_draft_revision_id") != "") || (hasProject && hasAsset) || (hasProject && hasDraft) || (hasAsset && hasDraft) {
		return "", errors.New("invalid access scope")
	}
	return q.Get("project_id"), nil
}

// ValidTransferScope checks optional client headers against the public route.
// PUT has no scope in its URL. Only the upload reservation supplies it.
func ValidTransferScope(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	pid, err := TransferScope(r.Method, r.URL.Path, r.URL.RawQuery)
	if err != nil {
		return false
	}
	if ids := r.Header.Values("X-Project-Id"); len(ids) != 0 && (len(ids) != 1 || pid == "" || ids[0] != pid) {
		return false
	}
	drafts := r.Header.Values("X-World-Draft-Id")
	return len(drafts) == 0 || len(drafts) == 1 && drafts[0] != "" && drafts[0] == r.URL.Query().Get("world_draft_id")
}

// PutClientUpload handles the public Studio binary route. The path contains
// only a reservation ID. Resolve it as the verified owner before streaming.
func (g *Gateway) PutClientUpload(ctx context.Context, p project.Principal, path string, body io.Reader, length int64, recheck func() error) ([]byte, int, error) {
	if !p.Valid() || recheck == nil {
		return nil, 403, project.ErrForbidden
	}
	if _, err := TransferScope(http.MethodPut, path, ""); err != nil || body == nil || length < 0 {
		return nil, 400, project.ErrInvalid
	}
	id := strings.Split(path, "/")[4]
	var scope struct {
		UploadID  string `json:"upload_id"`
		ProjectID string `json:"project_id,omitempty"`
		DraftID   string `json:"world_draft_id,omitempty"`
		Size      int64  `json:"size"`
	}
	if err := g.scopedJSON(ctx, p, "artifact", http.MethodGet, "/v2/artifacts/uploads/"+id+"/scope", "", "", nil, &scope); err != nil {
		status, _ := desktopArtifactHTTPError(err)
		return nil, status, err
	}
	if scope.UploadID != id || scope.Size < 0 || (scope.ProjectID == "") == (scope.DraftID == "") ||
		scope.ProjectID != "" && !project.ValidID(scope.ProjectID) || scope.DraftID != "" && !project.ValidID(scope.DraftID) {
		return nil, 502, project.ErrDependency
	}
	if scope.Size != length {
		return nil, 400, project.ErrInvalid
	}
	authorize := func() (int, error) {
		if scope.DraftID != "" {
			if status, err := g.checkDraftMedia(ctx, p, project.Access{WorldDraftID: scope.DraftID}, nil); err != nil {
				return status, err
			}
		} else if _, status, err := g.writableProject(ctx, p, scope.ProjectID); err != nil {
			return status, err
		}
		if err := recheck(); err != nil {
			if errors.Is(err, project.ErrForbidden) {
				return http.StatusForbidden, err
			}
			return http.StatusServiceUnavailable, err
		}
		return http.StatusOK, nil
	}
	if status, err := authorize(); err != nil {
		return nil, status, err
	}
	resp, status, err := g.transfer(ctx, p, http.MethodPut, path, "", body, length, scope.ProjectID, scope.DraftID)
	if err != nil {
		return nil, status, err
	}
	defer resp.Body.Close()
	if status != http.StatusOK {
		return nil, status, project.ErrDependency
	}
	// Only buffer the small receipt. The media itself streams to Artifact.
	receipt, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(receipt) > 4096 {
		return nil, http.StatusBadGateway, project.ErrDependency
	}
	if status, err := authorize(); err != nil {
		return nil, status, err
	}
	return receipt, http.StatusOK, nil
}

// A task may be withdrawn or its output replaced while Artifact opens the
// response. Re-read the same task receipt before exposing the stream.
func (g *Gateway) downloadTaskMedia(ctx context.Context, p project.Principal, v project.ContentVersion, resolve func() (project.ContentVersion, int, error)) (*http.Response, int, error) {
	check := func() (int, error) {
		current, status, err := resolve()
		if err != nil || status != http.StatusOK {
			if err == nil || status == http.StatusOK {
				return http.StatusServiceUnavailable, project.ErrDependency
			}
			return status, err
		}
		if current.ContentRef != v.ContentRef || current.Source != v.Source || current.SHA256 != v.SHA256 ||
			current.Size != v.Size || current.MIME != v.MIME || current.CreatedBy != v.CreatedBy {
			return http.StatusForbidden, project.ErrForbidden
		}
		return http.StatusOK, nil
	}
	if status, err := check(); err != nil {
		return nil, status, err
	}
	q := url.Values{"store_id": {v.StoreID}, "artifact_id": {v.ArtifactID}}
	resp, status, err := g.transfer(ctx, p, http.MethodGet, "/v2/artifacts/"+v.VersionID+"/content", q.Encode(), nil, 0, "", "")
	if err != nil || status != http.StatusOK {
		return resp, status, err
	}
	if status, err := check(); err != nil {
		resp.Body.Close()
		return nil, status, err
	}
	return resp, status, nil
}

func (g *Gateway) Transfer(ctx context.Context, p project.Principal, method, path, query string, body io.Reader, length int64) (*http.Response, int, error) {
	if method == "GET" {
		if status, err := g.authorizeDownload(ctx, p, path, query); err != nil {
			return nil, status, err
		}
	}
	return g.transfer(ctx, p, method, path, query, body, length, "", "")
}

func (g *Gateway) authorizeDownload(ctx context.Context, p project.Principal, path, query string) (int, error) {
	if !p.Valid() {
		return 403, project.ErrForbidden
	}
	pid, err := TransferScope(http.MethodGet, path, query)
	if err != nil {
		return 400, err
	}
	q, _ := url.ParseQuery(query)
	a := project.Access{ProjectID: pid, RevisionID: q.Get("project_revision_id"), AssetID: q.Get("asset_id"), AssetVersionID: q.Get("asset_version_id"), WorldDraftID: q.Get("world_draft_id"), WorldDraftRevisionID: q.Get("world_draft_revision_id")}
	ref := project.ContentRef{StoreID: q.Get("store_id"), ArtifactID: q.Get("artifact_id"), VersionID: strings.Split(path, "/")[3]}
	return g.checkReadAccess(ctx, p, a, ref)
}

// OpenClientDownload uses the authenticated Artifact response to bind the
// original version and digest without another metadata read or audit event.
func (g *Gateway) OpenClientDownload(ctx context.Context, p project.Principal, path, query string, limit int64, recheck func() error) (*http.Response, int, error) {
	if recheck == nil {
		return nil, 403, project.ErrForbidden
	}
	resp, status, err := g.Transfer(ctx, p, http.MethodGet, path, query, nil, 0)
	if err != nil || status != http.StatusOK {
		return resp, status, err
	}
	h := resp.Header
	version := strings.Split(path, "/")[3]
	digest := strings.TrimSuffix(strings.TrimPrefix(h.Get("ETag"), `"sha256-`), `"`)
	v := project.ContentVersion{Size: resp.ContentLength, MIME: h.Get("Content-Type"), SHA256: digest}
	if v.Size < 0 || v.Size > limit || !artifactMIME(v.MIME) || !projectTransferSHA(digest) ||
		!validDesktopDownloadHeaders(resp, status, v) || len(h.Values("Content-Range")) != 0 ||
		len(h.Values("X-Request-Id")) != 1 || h.Get("X-Request-Id") != p.RequestID ||
		len(h.Values("Content-Disposition")) != 1 || h.Get("Content-Disposition") != `attachment; filename="`+version+`"` {
		resp.Body.Close()
		return nil, 502, project.ErrDependency
	}
	stream, cancel := context.WithCancel(ctx)
	resp.Body = &desktopDownloadBody{ctx: stream, cancel: cancel, source: resp.Body, remaining: v.Size, expected: v.SHA256, digest: sha256.New(),
		authorize: func() error {
			if err := recheck(); err != nil {
				return err
			}
			_, err := g.authorizeDownload(stream, p, path, query)
			return err
		}}
	return resp, status, nil
}

func (g *Gateway) checkReadAccess(ctx context.Context, p project.Principal, a project.Access, ref project.ContentRef) (int, error) {
	switch {
	case a.ProjectID != "":
		return g.checkPublishedContent(ctx, p, a, ref)
	case a.WorldDraftID != "":
		return g.checkDraftMedia(ctx, p, a, &ref)
	case a.AssetID != "":
		input, err := worldTransferAccess(a, ref)
		if err == nil {
			_, err = g.AuthorizeWorldTransfer(ctx, p, input)
		}
		if err != nil {
			status, _ := desktopArtifactHTTPError(err)
			return status, err
		}
		return 200, nil
	default:
		return 403, project.ErrForbidden
	}
}

// Only the desktop upload owner may read a completed, unpublished file.
// Callers have already verified its local receipt and live credential.
func (g *Gateway) readCompletedUpload(ctx context.Context, p project.Principal, ref project.ContentRef) (*http.Response, int, error) {
	q := url.Values{"store_id": {ref.StoreID}, "artifact_id": {ref.ArtifactID}}
	return g.transfer(ctx, p, "GET", "/v2/artifacts/"+ref.VersionID+"/content", q.Encode(), nil, 0, "", "")
}

// Verify the delegated upload scope before handing the body to the HTTP
// transport. A rejected PUT can otherwise race the outbound body writer.
func (g *Gateway) checkMediaUpload(ctx context.Context, p project.Principal, pid, draft, uploadID string) (int, error) {
	var u DesktopUpload
	if err := g.scopedJSON(ctx, p, "artifact", "GET", "/v2/artifacts/uploads/"+uploadID, pid, draft, nil, &u); err != nil {
		status, _ := desktopArtifactHTTPError(err)
		return status, err
	}
	if !u.valid() || u.UploadID != uploadID || u.State != "prepared" {
		return 409, project.ErrNotReady
	}
	return 200, nil
}

// Station repeats the project binding check on the actual PUT.
func (g *Gateway) PutProjectMedia(ctx context.Context, p project.Principal, pid, uploadID string, body io.Reader, length int64) (*http.Response, int, error) {
	if !p.Valid() || !project.ValidID(pid) || !project.ValidID(uploadID) || body == nil || length <= 0 {
		return nil, 400, project.ErrInvalid
	}
	if _, status, err := g.writableProject(ctx, p, pid); err != nil {
		return nil, status, err
	}
	if status, err := g.checkMediaUpload(ctx, p, pid, "", uploadID); err != nil {
		return nil, status, err
	}
	// Project access may change while Artifact checks the reservation.
	if _, status, err := g.writableProject(ctx, p, pid); err != nil {
		return nil, status, err
	}
	return g.transfer(ctx, p, "PUT", "/v2/artifacts/uploads/"+uploadID+"/content", "", body, length, pid, "")
}

func (g *Gateway) transfer(ctx context.Context, p project.Principal, method, path, query string, body io.Reader, length int64, uploadProject, uploadDraft string) (*http.Response, int, error) {
	if !p.Valid() {
		return nil, 403, errors.New("verified identity required")
	}
	if _, err := TransferScope(method, path, query); err != nil {
		return nil, 400, err
	}
	g.mu.RLock()
	svc, ok := g.services["artifact"]
	g.mu.RUnlock()
	name := "artifact.read"
	if method == "PUT" {
		name = "artifact.write"
	}
	found := false
	for _, t := range svc.Tools {
		if t.Name == name {
			found = true
		}
	}
	if !ok || !found || !endpointValid(svc.Endpoint) {
		return nil, 503, errors.New("content service unavailable")
	}
	origin, ok := g.BusinessEndpoint("artifact")
	if !ok {
		return nil, 503, errors.New("invalid content service endpoint")
	}
	u, err := url.Parse(origin)
	if err != nil {
		return nil, 503, errors.New("invalid content service endpoint")
	}
	token := g.resolveToken("artifact")
	if token == "" {
		return nil, 503, errors.New("internal service credential unavailable")
	}
	u.Path = path
	u.RawPath = ""
	u.RawQuery = query
	// The caller owns its source (a desktop file or inbound HTTP body).
	// Closing the outbound request must not close that source a second time.
	var requestBody io.Reader
	if body != nil {
		requestBody = io.NopCloser(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), requestBody)
	if err != nil {
		return nil, 400, errors.New("invalid content request")
	}
	req.ContentLength = length
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-User-Id", p.SubjectID)
	req.Header.Set("X-Organization-Id", p.OrganizationID)
	req.Header.Set("X-Request-Id", p.RequestID)
	req.Header.Set("X-Studio-Client", "1")
	if uploadDraft != "" {
		req.Header.Set("X-World-Draft-Id", uploadDraft)
	}
	if uploadProject != "" {
		req.Header.Set("X-Project-Id", uploadProject)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept-Encoding", "identity")
	client := &http.Client{Transport: g.httpClient.Transport, Timeout: 30 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return nil, 502, errors.New("content service unavailable")
	}
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		response.Body.Close()
		return nil, 502, errors.New("content redirect rejected")
	}
	return response, response.StatusCode, nil
}
