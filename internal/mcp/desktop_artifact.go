package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// DesktopArtifact coordinates real Artifact HTTP operations with persistent
// caller-side authority. It is not mounted publicly by this constructor.
type DesktopArtifact struct {
	gateway  *Gateway
	registry *desktopconnection.UploadRegistry
	storeID  string
}

func (d *DesktopArtifact) UsesConsumer(c *desktopconnection.CredentialConsumer) bool {
	return d != nil && d.registry.UsesConsumer(c)
}

func NewDesktopArtifact(g *Gateway, r *desktopconnection.UploadRegistry, storeID string) (*DesktopArtifact, error) {
	if g == nil || g.httpClient == nil || r == nil || !project.ValidID(storeID) {
		return nil, project.ErrInvalid
	}
	return &DesktopArtifact{g, r, storeID}, nil
}

type DesktopUpload struct {
	UploadID    string `json:"upload_id"`
	VersionID   string `json:"version_id"`
	ArtifactID  string `json:"artifact_id"`
	State       string `json:"state"`
	ContentPath string `json:"content_path"`
}

func (u DesktopUpload) valid() bool {
	return project.ValidID(u.UploadID) && project.ValidID(u.VersionID) && project.ValidID(u.ArtifactID) &&
		(u.State == "prepared" || u.State == "committed") && u.ContentPath == "/v2/artifacts/uploads/"+u.UploadID+"/content"
}
func (u DesktopUpload) matches(r desktopconnection.UploadRegistration) bool {
	return u.valid() && r.ContentRef != nil && u.UploadID == r.UploadID && u.VersionID == r.ContentRef.VersionID && u.ArtifactID == r.ContentRef.ArtifactID
}
func uploadReply(r desktopconnection.UploadRegistration) DesktopUpload {
	state := "prepared"
	if r.State == "completed" {
		state = "committed"
	}
	return DesktopUpload{r.UploadID, r.ContentRef.VersionID, r.ContentRef.ArtifactID, state, "/v2/artifacts/uploads/" + r.UploadID + "/content"}
}

func artifactMIME(s string) bool {
	m, _, e := mime.ParseMediaType(s)
	return e == nil && len(s) <= 256 && strings.Contains(m, "/") && !strings.ContainsAny(s, "\r\n\x00")
}

// json calls only server-built private paths. No retries, redirects, arbitrary
// caller URL, Cookie or external bearer are admitted at this boundary.
func (d *DesktopArtifact) json(ctx context.Context, p project.Principal, method, path string, input, out any) error {
	return d.projectJSON(ctx, p, method, path, "", input, out)
}
func (d *DesktopArtifact) projectJSON(ctx context.Context, p project.Principal, method, path, projectID string, input, out any) error {
	return d.gateway.scopedJSON(ctx, p, "artifact", method, path, projectID, "", input, out)
}

func (g *Gateway) scopedJSON(ctx context.Context, p project.Principal, domain, method, path, projectID, draft string, input, out any) error {
	if g == nil || g.httpClient == nil {
		return project.ErrDependency
	}
	if !p.Valid() {
		return project.ErrForbidden
	}
	origin, ok := g.BusinessEndpoint(domain)
	if !ok {
		return project.ErrDependency
	}
	token := g.resolveToken(domain)
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return project.ErrDependency
	}
	var body []byte
	if input != nil {
		var e error
		body, e = json.Marshal(input)
		if e != nil || len(body) > 16<<10 {
			return project.ErrInvalid
		}
	}
	timeout, limit := time.Second, int64(16<<10)
	thumbnail := domain == "project" && path == projectThumbnailPath
	if thumbnail {
		// A cold poster may require a 20-second decode. Only this private
		// response can carry a base64-encoded WebP of up to 4 MiB.
		timeout, limit = 30*time.Second, 6<<20
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, method, origin+path, bytes.NewReader(body))
	if e != nil {
		return project.ErrDependency
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-User-Id", p.SubjectID)
	req.Header.Set("X-Organization-Id", p.OrganizationID)
	req.Header.Set("X-Request-Id", p.RequestID)
	if projectID != "" {
		if !project.ValidID(projectID) {
			return project.ErrInvalid
		}
		req.Header.Set("X-Project-Id", projectID)
	}
	if draft != "" {
		if projectID != "" || !project.ValidID(draft) {
			return project.ErrInvalid
		}
		req.Header.Set("X-World-Draft-Id", draft)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	client := &http.Client{Transport: g.httpClient.Transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, e := client.Do(req)
	if e != nil {
		return project.ErrDependency
	}
	defer response.Body.Close()
	if response.ContentLength > limit || response.Uncompressed || len(response.Header.Values("Content-Encoding")) != 0 || len(response.Header.Values("Content-Type")) != 1 || response.Header.Get("Content-Type") != "application/json" {
		return project.ErrDependency
	}
	budgetAccess := domain == "project" && path == projectBudgetAccessPath
	verifyArtifact := domain == "artifact" && (path == mediaBudgetRefPath || strings.HasSuffix(path, "/scope"))
	if (domain == "world" || budgetAccess || verifyArtifact || thumbnail) && (len(response.Header.Values("X-Request-Id")) != 1 || response.Header.Get("X-Request-Id") != p.RequestID) {
		return project.ErrDependency
	}
	if response.StatusCode != 200 {
		var failure struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"request_id"`
		}
		if strictjson.Decode(response.Body, 16<<10, &failure) != nil || failure.RequestID != p.RequestID {
			return project.ErrDependency
		}
		switch {
		case thumbnail && response.StatusCode == 415 && failure.Code == "UNSUPPORTED_MEDIA",
			thumbnail && response.StatusCode == 422 && failure.Code == "PAYLOAD_TOO_LARGE",
			thumbnail && response.StatusCode == 429 && failure.Code == "RATE_LIMITED":
			return thumbnailStatus(response.StatusCode)
		case response.StatusCode == 400 && failure.Code == "INVALID_ARGUMENT":
			return project.ErrInvalid
		case response.StatusCode == 403 && failure.Code == "PERMISSION_DENIED":
			return project.ErrForbidden
		case response.StatusCode == 404 && failure.Code == "NOT_FOUND":
			return project.ErrNotFound
		case response.StatusCode == 409 && failure.Code == "IDEMPOTENCY_CONFLICT":
			return project.ErrIdempotency
		case response.StatusCode == 409 && failure.Code == "CONTENT_NOT_READY":
			return project.ErrNotReady
		default:
			return project.ErrDependency
		}
	}
	// Budget replies contain explicit null reason and points fields. Keep
	// the closed non-null decoder for every other business protocol.
	if budgetAccess {
		raw, err := strictjson.ReadValue(response.Body, 4096)
		if err != nil || json.Unmarshal(raw, out) != nil {
			return project.ErrDependency
		}
		return nil
	}
	if strictjson.Decode(response.Body, limit, out) != nil {
		return project.ErrDependency
	}
	return nil
}

// PrepareNew creates a new object only. Existing-artifact version writes must
// first resolve their prior real business association; this helper cannot be
// used to bypass that still-required tool-level resolver.
func (d *DesktopArtifact) PrepareNew(ctx context.Context, a *desktopconnection.CredentialAuthorization, i desktopconnection.UploadIntent, kind, mimeType string) (DesktopUpload, error) {
	return d.prepare(ctx, a, i, kind, mimeType, nil)
}

func artifactWriteSHA(i desktopconnection.UploadIntent, kind, mimeType, artifactID string) string {
	b, _ := json.Marshal(struct {
		WriteID, ProjectID, ArtifactID, Kind, MIME, SHA256 string
		Size                                               int64
	}{i.WriteID, i.ProjectID, artifactID, kind, mimeType, i.SHA256, i.Size})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// prepare accepts an existing container only after proving its prior fixed
// reference under the same current Project. It never trusts source as proof.
func (d *DesktopArtifact) prepare(ctx context.Context, a *desktopconnection.CredentialAuthorization, i desktopconnection.UploadIntent, kind, mimeType string, prior *project.ContentRef) (DesktopUpload, error) {
	if (kind != "user_import" && kind != "user_edit") || !artifactMIME(mimeType) {
		return DesktopUpload{}, project.ErrInvalid
	}
	artifactID := ""
	if prior != nil {
		if !prior.Valid() || prior.StoreID != d.storeID {
			return DesktopUpload{}, project.ErrInvalid
		}
		if e := d.authorizeProjectRead(ctx, a, project.Access{ProjectID: i.ProjectID, RevisionID: i.RevisionID}, *prior); e != nil {
			return DesktopUpload{}, e
		}
		artifactID = prior.ArtifactID
	}
	descriptor := artifactWriteSHA(i, kind, mimeType, artifactID)
	if i.RequestSHA256 != "" && i.RequestSHA256 != descriptor {
		return DesktopUpload{}, project.ErrIdempotency
	}
	i.RequestSHA256 = descriptor
	u, e := d.registry.Begin(ctx, a, i)
	if e != nil {
		return DesktopUpload{}, e
	}
	if u.State == "completed" {
		v, e := d.completedMetadata(ctx, a, u)
		if e != nil {
			return DesktopUpload{}, e
		}
		if v.MIME != mimeType || v.Source.Kind != kind || (artifactID != "" && v.ArtifactID != artifactID) {
			return DesktopUpload{}, project.ErrIdempotency
		}
		return uploadReply(u), nil
	}
	request := struct {
		WriteID    string         `json:"write_id"`
		ArtifactID string         `json:"artifact_id,omitempty"`
		Source     project.Source `json:"source"`
		SHA256     string         `json:"sha256"`
		Size       int64          `json:"size"`
		MIME       string         `json:"mime"`
	}{i.WriteID, artifactID, project.Source{Kind: kind, ProjectID: i.ProjectID}, i.SHA256, i.Size, mimeType}
	var reply DesktopUpload
	if e = d.json(ctx, a.Principal(), "POST", "/v2/artifacts/uploads", request, &reply); e != nil {
		return DesktopUpload{}, e
	}
	if !reply.valid() || (artifactID != "" && (reply.ArtifactID != artifactID || reply.VersionID == prior.VersionID)) {
		return DesktopUpload{}, project.ErrDependency
	}
	ref := project.ContentRef{StoreID: d.storeID, ArtifactID: reply.ArtifactID, VersionID: reply.VersionID}
	if _, e = d.registry.BindPrepared(ctx, a, u.RegistrationID, u.Revision, reply.UploadID, ref); e != nil {
		return DesktopUpload{}, e
	}
	return reply, nil
}

func (d *DesktopArtifact) Status(ctx context.Context, a *desktopconnection.CredentialAuthorization, uploadID string) (DesktopUpload, error) {
	u, e := d.registry.ResolveUpload(ctx, a, uploadID)
	if e != nil {
		return DesktopUpload{}, e
	}
	var reply DesktopUpload
	if e = d.json(ctx, a.Principal(), "GET", "/v2/artifacts/uploads/"+u.UploadID, nil, &reply); e != nil {
		return DesktopUpload{}, e
	}
	if !reply.matches(u) || (u.State == "completed" && reply.State != "committed") {
		return DesktopUpload{}, project.ErrDependency
	}
	return reply, nil
}

// Put rejects before consuming bytes unless the persistent original binding
// and current Project write permission both pass. PUT never marks completed.
func (d *DesktopArtifact) Put(ctx context.Context, a *desktopconnection.CredentialAuthorization, uploadID string, src io.Reader, size int64) (DesktopUpload, error) {
	if src == nil || size < 0 || size > 1<<30 {
		return DesktopUpload{}, project.ErrInvalid
	}
	u, e := d.registry.ResolveUpload(ctx, a, uploadID)
	if e != nil {
		return DesktopUpload{}, e
	}
	if u.State == "completed" || u.Intent.Size != size {
		return DesktopUpload{}, project.ErrInvalid
	}
	u, e = d.registry.StartUploading(ctx, a, u.RegistrationID, u.Revision)
	if e != nil {
		return DesktopUpload{}, e
	}
	resp, status, e := d.gateway.Transfer(ctx, a.Principal(), "PUT", "/v2/artifacts/uploads/"+u.UploadID+"/content", "", src, size)
	if e != nil {
		return DesktopUpload{}, project.ErrDependency
	}
	defer resp.Body.Close()
	var reply DesktopUpload
	if status != 200 || resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) != 0 || resp.Header.Get("Content-Type") != "application/json" || strictjson.Decode(resp.Body, 16<<10, &reply) != nil || !reply.matches(u) {
		return DesktopUpload{}, project.ErrDependency
	}
	return reply, nil
}

func validDesktopArtifactVersion(v project.ContentVersion, u desktopconnection.UploadRegistration, store string) bool {
	descriptorOK := u.Intent.RequestSHA256 == "" || u.Intent.RequestSHA256 == artifactWriteSHA(u.Intent, v.Source.Kind, v.MIME, "") || u.Intent.RequestSHA256 == artifactWriteSHA(u.Intent, v.Source.Kind, v.MIME, v.ArtifactID)
	return descriptorOK && v.SchemaVersion == 2 && v.ContentRef.Valid() && u.ContentRef != nil && v.ContentRef == *u.ContentRef && v.StoreID == store &&
		v.OrganizationID == u.OrganizationID && v.CreatedBy == u.SubjectID && v.SHA256 == u.Intent.SHA256 && v.Size == u.Intent.Size &&
		v.VersionNo > 0 && !v.CreatedAt.IsZero() && artifactMIME(v.MIME) &&
		(v.Source.Kind == "user_import" || v.Source.Kind == "user_edit") && v.Source == (project.Source{Kind: v.Source.Kind, ProjectID: u.Intent.ProjectID})
}

func (d *DesktopArtifact) Commit(ctx context.Context, a *desktopconnection.CredentialAuthorization, uploadID string) (project.ContentVersion, error) {
	u, e := d.registry.ResolveUpload(ctx, a, uploadID)
	if e != nil {
		return project.ContentVersion{}, e
	}
	if u.State == "completed" {
		return d.completedMetadata(ctx, a, u)
	}
	if u.State == "prepared" {
		u, e = d.registry.StartUploading(ctx, a, u.RegistrationID, u.Revision)
		if e != nil {
			return project.ContentVersion{}, e
		}
	}
	var v project.ContentVersion
	if e = d.json(ctx, a.Principal(), "POST", "/v2/artifacts/uploads/"+u.UploadID+"/commit", nil, &v); e != nil {
		return project.ContentVersion{}, e
	}
	if !validDesktopArtifactVersion(v, u, d.storeID) {
		return project.ContentVersion{}, project.ErrDependency
	}
	if _, e = d.registry.Complete(ctx, a, u.RegistrationID, u.Revision); e != nil {
		return project.ContentVersion{}, e
	}
	return v, nil
}

func artifactMetadataPath(ref project.ContentRef) string {
	q := url.Values{"store_id": {ref.StoreID}, "artifact_id": {ref.ArtifactID}}
	return "/v2/artifacts/" + ref.VersionID + "?" + q.Encode()
}
func (d *DesktopArtifact) completedMetadata(ctx context.Context, a *desktopconnection.CredentialAuthorization, u desktopconnection.UploadRegistration) (project.ContentVersion, error) {
	if u.ContentRef == nil {
		return project.ContentVersion{}, project.ErrDependency
	}
	current, e := d.registry.ResolveCompleted(ctx, a, *u.ContentRef)
	if e != nil {
		return project.ContentVersion{}, e
	}
	var v project.ContentVersion
	if e = d.json(ctx, a.Principal(), "GET", artifactMetadataPath(*u.ContentRef), nil, &v); e != nil {
		return project.ContentVersion{}, e
	}
	if !validDesktopArtifactVersion(v, current, d.storeID) {
		return project.ContentVersion{}, project.ErrDependency
	}
	if _, e = d.registry.ResolveCompleted(ctx, a, *u.ContentRef); e != nil {
		return project.ContentVersion{}, e
	}
	return v, nil
}

// ReadCompleted is a bounded full read for the same subject's pre-commit
// upload, not a general Project/World/Image read or a trusted fact evaluator.
func (d *DesktopArtifact) ReadCompleted(ctx context.Context, a *desktopconnection.CredentialAuthorization, ref project.ContentRef, max int64) ([]byte, error) {
	if max < 1 || max > 1<<20 {
		return nil, project.ErrInvalid
	}
	u, e := d.registry.ResolveCompleted(ctx, a, ref)
	if e != nil {
		return nil, e
	}
	v, e := d.completedMetadata(ctx, a, u)
	if e != nil {
		return nil, e
	}
	if v.Size > max {
		return nil, project.ErrInvalid
	}
	// Metadata success is not cached permission for a later content request.
	if _, e = d.registry.ResolveCompleted(ctx, a, ref); e != nil {
		return nil, e
	}
	resp, status, e := d.gateway.readCompletedUpload(ctx, a.Principal(), ref)
	if e != nil {
		return nil, project.ErrDependency
	}
	defer resp.Body.Close()
	if status != 200 || resp.ContentLength != v.Size || resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) != 0 {
		return nil, project.ErrDependency
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if e != nil || int64(len(data)) != v.Size {
		return nil, project.ErrDependency
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != v.SHA256 {
		return nil, project.ErrDependency
	}
	if _, e = d.registry.ResolveCompleted(ctx, a, ref); e != nil {
		return nil, e
	}
	return data, nil
}
