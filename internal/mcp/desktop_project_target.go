package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// This matches the split Project wire, including lifecycle/role facts. Reusing
// Studio's legacy OpenResult would silently miss those newer required fields.
type desktopProjectSnapshot struct {
	project.Result
	HeadRevisionID   string    `json:"head_revision_id"`
	ParentRevisionID string    `json:"parent_revision_id"`
	CreatedAt        time.Time `json:"created_at"`
	CanWrite         bool      `json:"can_write"`
	CanDelete        bool      `json:"can_delete"`
	LifecycleVersion int64     `json:"lifecycle_version"`
}

func validDesktopProjectSnapshot(s desktopProjectSnapshot, id string) bool {
	return s.ProjectID == id && project.ValidID(s.RevisionID) && s.RevisionID == s.HeadRevisionID &&
		(s.ParentRevisionID == "" || project.ValidID(s.ParentRevisionID)) && s.ManifestRef.Valid() &&
		s.Manifest.ProjectID == id && s.Manifest.Validate() == nil && s.Invalidated != nil &&
		s.CanWrite && s.LifecycleVersion >= 0 && !s.CreatedAt.IsZero()
}

func (d *DesktopArtifact) projectWriteSnapshot(ctx context.Context, a *desktopconnection.CredentialAuthorization, id string) (desktopProjectSnapshot, error) {
	if !project.ValidID(id) {
		return desktopProjectSnapshot{}, project.ErrInvalid
	}
	if e := d.registry.CheckRequest(ctx, a); e != nil {
		return desktopProjectSnapshot{}, e
	}
	snapshot, e := d.gateway.projectWriteSnapshot(ctx, a.Principal(), id)
	if e != nil {
		return desktopProjectSnapshot{}, e
	}
	if e = d.registry.CheckRequest(ctx, a); e != nil {
		return desktopProjectSnapshot{}, e
	}
	return snapshot, nil
}

func (g *Gateway) projectWriteSnapshot(ctx context.Context, p project.Principal, id string) (desktopProjectSnapshot, error) {
	origin, ok := g.BusinessEndpoint("project")
	if !ok {
		return desktopProjectSnapshot{}, project.ErrDependency
	}
	token := g.resolveToken("project")
	if len(token) < 32 || strings.ContainsAny(token, " \r\n\t") {
		return desktopProjectSnapshot{}, project.ErrDependency
	}
	input := struct {
		ProjectID    string `json:"project_id"`
		RequireWrite bool   `json:"require_write"`
	}{id, true}
	body, _ := json.Marshal(input)
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "POST", origin+"/internal/v1/project/open", bytes.NewReader(body))
	if e != nil {
		return desktopProjectSnapshot{}, project.ErrDependency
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
		return desktopProjectSnapshot{}, project.ErrDependency
	}
	defer resp.Body.Close()
	const limit = project.MaxManifestBytes + (64 << 10)
	if resp.ContentLength > limit || resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) != 0 || len(resp.Header.Values("Content-Type")) != 1 || resp.Header.Get("Content-Type") != "application/json" || len(resp.Header.Values("X-Request-Id")) != 1 || resp.Header.Get("X-Request-Id") != p.RequestID {
		return desktopProjectSnapshot{}, project.ErrDependency
	}
	if resp.StatusCode != 200 {
		var failure struct {
			Code      string            `json:"code"`
			Message   string            `json:"message"`
			RequestID string            `json:"request_id"`
			Details   map[string]string `json:"details,omitempty"`
		}
		if strictjson.Decode(resp.Body, 16<<10, &failure) != nil || failure.RequestID != p.RequestID {
			return desktopProjectSnapshot{}, project.ErrDependency
		}
		if (resp.StatusCode == 403 && failure.Code == "PERMISSION_DENIED") || (resp.StatusCode == 404 && failure.Code == "NOT_FOUND") {
			return desktopProjectSnapshot{}, project.ErrForbidden
		}
		if resp.StatusCode == 409 && failure.Code == "CONTENT_NOT_READY" {
			return desktopProjectSnapshot{}, project.ErrNotReady
		}
		return desktopProjectSnapshot{}, project.ErrDependency
	}
	raw, e := strictjson.ReadValue(resp.Body, limit)
	if e != nil {
		return desktopProjectSnapshot{}, project.ErrDependency
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 11 {
		return desktopProjectSnapshot{}, project.ErrDependency
	}
	var snapshot desktopProjectSnapshot
	if strictjson.Decode(bytes.NewReader(raw), limit, &snapshot) != nil || !validDesktopProjectSnapshot(snapshot, id) {
		return desktopProjectSnapshot{}, project.ErrDependency
	}
	return snapshot, nil
}

func snapshotArtifact(s desktopProjectSnapshot, artifactID string) (project.ContentRef, bool) {
	if s.ManifestRef.ArtifactID == artifactID {
		return s.ManifestRef, true
	}
	for _, f := range s.Manifest.Files {
		if f.Content.ArtifactID == artifactID {
			return f.Content, true
		}
	}
	return project.ContentRef{}, false
}

func (d *DesktopArtifact) resolveWriteIntent(ctx context.Context, a *desktopconnection.CredentialAuthorization, source project.Source, write, hash string, size int64, artifactID, mimeType string) (desktopconnection.UploadIntent, *project.ContentRef, error) {
	if (source.Kind != "user_import" && source.Kind != "user_edit") || source != (project.Source{Kind: source.Kind, ProjectID: source.ProjectID}) || !project.ValidID(source.ProjectID) || !project.ValidID(write) || !projectTransferSHA(hash) || size < 0 || size > 1<<30 || (artifactID != "" && !project.ValidID(artifactID)) {
		return desktopconnection.UploadIntent{}, nil, project.ErrInvalid
	}
	i := desktopconnection.UploadIntent{ProjectID: source.ProjectID, WriteID: write, SHA256: hash, Size: size}
	i.RequestSHA256 = artifactWriteSHA(i, source.Kind, mimeType, artifactID)
	original, e := d.registry.ResolveWrite(ctx, a, write)
	if e == nil {
		if original.Intent.ProjectID != i.ProjectID || original.Intent.WriteID != i.WriteID || original.Intent.SHA256 != i.SHA256 || original.Intent.Size != i.Size || original.Intent.RequestSHA256 != i.RequestSHA256 {
			return desktopconnection.UploadIntent{}, nil, project.ErrIdempotency
		}
		i = original.Intent
		if artifactID == "" {
			return i, nil, nil
		}
	} else if !errors.Is(e, desktopconnection.ErrNotFound) {
		return desktopconnection.UploadIntent{}, nil, e
	}
	s, e := d.projectWriteSnapshot(ctx, a, source.ProjectID)
	if e != nil {
		return desktopconnection.UploadIntent{}, nil, e
	}
	if i.RevisionID != "" && i.RevisionID != s.RevisionID {
		return desktopconnection.UploadIntent{}, nil, project.ErrConflict
	}
	i.RevisionID = s.RevisionID
	if artifactID == "" {
		return i, nil, nil
	}
	ref, found := snapshotArtifact(s, artifactID)
	if !found {
		return desktopconnection.UploadIntent{}, nil, project.ErrForbidden
	}
	if e = d.authorizeProjectRead(ctx, a, project.Access{ProjectID: s.ProjectID, RevisionID: s.RevisionID}, ref); e != nil {
		return desktopconnection.UploadIntent{}, nil, e
	}
	return i, &ref, nil
}

func (d *DesktopArtifact) authorizeProjectRead(ctx context.Context, a *desktopconnection.CredentialAuthorization, access project.Access, ref project.ContentRef) error {
	if !ref.Valid() || !project.ValidID(access.ProjectID) || !project.ValidID(access.RevisionID) || access != (project.Access{ProjectID: access.ProjectID, RevisionID: access.RevisionID}) {
		return project.ErrInvalid
	}
	if e := d.registry.CheckRequest(ctx, a); e != nil {
		return e
	}
	_, e := d.gateway.AuthorizeProjectTransfer(ctx, a.Principal(), ProjectTransferRequest{Action: "read", Target: ProjectTransferTarget{Kind: "project", ProjectID: access.ProjectID, RevisionID: access.RevisionID}, ContentRef: &ref})
	if e != nil {
		return e
	}
	return d.registry.CheckRequest(ctx, a)
}
