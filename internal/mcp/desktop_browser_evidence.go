package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const localEvidenceLimit int64 = 64 << 10

// ReadBrowserEvidence is the browser-only completed-upload readback. Each
// external dispatch and the return require a fresh original-session resolution;
// the opaque capability is never converted to an MCP credential.
func (d *DesktopArtifact) ReadBrowserEvidence(ctx context.Context, ref project.ContentRef, digest string, resolve func(context.Context) (*desktopconnection.BrowserEvidenceRead, error)) ([]byte, error) {
	if d == nil || d.registry == nil || resolve == nil || !ref.Valid() || ref.StoreID != d.storeID || !localEvidenceSHA(digest) {
		return nil, project.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var original *desktopconnection.BrowserEvidenceRead
	fresh := func() (*desktopconnection.BrowserEvidenceRead, desktopconnection.UploadRegistration, error) {
		a, e := resolve(ctx)
		if e != nil {
			return nil, desktopconnection.UploadRegistration{}, e
		}
		if original != nil && !original.SameRequestBinding(a) {
			return nil, desktopconnection.UploadRegistration{}, desktopconnection.ErrForbidden
		}
		u, e := d.registry.CheckBrowserEvidence(ctx, a)
		if e != nil {
			return nil, u, e
		}
		if u.ContentRef == nil || *u.ContentRef != ref || u.Intent.SHA256 != digest || u.Intent.RequestSHA256 == "" || u.Intent.Size < 1 || u.Intent.Size > localEvidenceLimit {
			return nil, u, desktopconnection.ErrForbidden
		}
		if original == nil {
			original = a
		}
		return a, u, nil
	}
	a, u, e := fresh()
	if e != nil {
		return nil, e
	}
	var v project.ContentVersion
	if e = d.json(ctx, a.Principal(), "GET", artifactMetadataPath(ref), nil, &v); e != nil {
		return nil, e
	}
	if !validDesktopArtifactVersion(v, u, d.storeID) || v.MIME != "application/json" || v.Size < 1 || v.Size > localEvidenceLimit {
		return nil, project.ErrDependency
	}
	a, _, e = fresh()
	if e != nil {
		return nil, e
	}
	q := url.Values{"store_id": {ref.StoreID}, "artifact_id": {ref.ArtifactID}}
	resp, status, e := d.gateway.Transfer(ctx, a.Principal(), "GET", "/v2/artifacts/"+ref.VersionID+"/content", q.Encode(), nil, 0)
	if e != nil {
		return nil, project.ErrDependency
	}
	defer resp.Body.Close()
	if !validDesktopDownloadHeaders(resp, status, v) {
		return nil, project.ErrDependency
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, localEvidenceLimit+1))
	if e != nil || int64(len(data)) != v.Size {
		return nil, project.ErrDependency
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != v.SHA256 {
		return nil, project.ErrDependency
	}
	if _, _, e = fresh(); e != nil {
		return nil, e
	}
	return data, nil
}

// DesktopLocalEvidence is a controlled reader, not a host verifier. Its result
// can only be persisted as local_reported by VerificationStore.
type DesktopLocalEvidence struct{ artifact *DesktopArtifact }

func NewDesktopLocalEvidence(d *DesktopArtifact) (*DesktopLocalEvidence, error) {
	if d == nil || d.registry == nil || d.gateway == nil {
		return nil, project.ErrInvalid
	}
	return &DesktopLocalEvidence{d}, nil
}

func (r *DesktopLocalEvidence) ConnectionStore() *desktopconnection.Store {
	if r == nil || r.artifact == nil {
		return nil
	}
	return r.artifact.registry.ConnectionStore()
}

func localEvidenceSHA(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == s
}

// LocalEvidenceMaterial is the closed installer log. It has no trusted source,
// verdict, timestamp, user identity, URL or executable field.
type LocalEvidenceMaterial struct {
	SchemaVersion      int    `json:"schema_version"`
	ObservationID      string `json:"observation_id"`
	Kind               string `json:"kind"`
	ConnectionID       string `json:"connection_id"`
	VerificationID     string `json:"verification_id"`
	ConnectionRevision int64  `json:"connection_revision"`
	AuthorizationEpoch int64  `json:"authorization_epoch"`
	DeviceID           string `json:"device_id"`
	HostProductID      string `json:"host_product_id"`
	ScopeID            string `json:"scope_id"`
	EnvironmentRef     string `json:"environment_ref"`
	ReleaseID          string `json:"release_id"`
	ManifestSHA256     string `json:"manifest_sha256"`
	ConfigSHA256       string `json:"config_sha256"`
}

func (r *DesktopLocalEvidence) ReadLocal(ctx context.Context, session string, p desktopconnection.BrowserIdentity, c desktopconnection.Connection, v desktopconnection.Verification, input desktopconnection.ObservationRequest) (desktopconnection.LocalEvidenceConfirmation, error) {
	var empty desktopconnection.LocalEvidenceConfirmation
	if r == nil || r.artifact == nil || !localEvidenceContext(p, c, v, input) {
		return empty, desktopconnection.ErrForbidden
	}
	id, e := uuid.NewV7()
	if e != nil {
		return empty, desktopconnection.ErrUnavailable
	}
	ref := project.ContentRef{StoreID: input.EvidenceRef.StoreID, ArtifactID: input.EvidenceRef.ArtifactID, VersionID: input.EvidenceRef.VersionID}
	data, e := r.artifact.ReadBrowserEvidence(ctx, ref, input.EvidenceSHA256, func(dispatch context.Context) (*desktopconnection.BrowserEvidenceRead, error) {
		a, e := r.artifact.registry.ResolveBrowserEvidence(dispatch, session, p, c.ConnectionID, ref, id.String())
		if e == nil && !a.MatchesConnection(c) {
			return nil, desktopconnection.ErrForbidden
		}
		return a, e
	})
	if e != nil {
		if errors.Is(e, desktopconnection.ErrForbidden) || errors.Is(e, desktopconnection.ErrUnauthorized) || errors.Is(e, project.ErrForbidden) || errors.Is(e, desktopconnection.ErrNotFound) {
			return empty, desktopconnection.ErrForbidden
		}
		return empty, desktopconnection.ErrUnavailable
	}
	var log LocalEvidenceMaterial
	if strictjson.Decode(bytes.NewReader(data), localEvidenceLimit, &log) != nil || log != expectedLocalEvidence(c, v, input) {
		return empty, desktopconnection.ErrForbidden
	}
	return desktopconnection.LocalEvidenceConfirmation{EvidenceRef: input.EvidenceRef, EvidenceSHA256: input.EvidenceSHA256, AdapterVersion: "vf-local-evidence-v1"}, nil
}

func expectedLocalEvidence(c desktopconnection.Connection, v desktopconnection.Verification, r desktopconnection.ObservationRequest) LocalEvidenceMaterial {
	return LocalEvidenceMaterial{1, r.ObservationID, r.Kind, c.ConnectionID, v.VerificationID, c.Revision, c.AuthorizationEpoch, c.DeviceID, c.HostProductID, c.ScopeID, c.EnvironmentRef, c.ReleaseID, c.ManifestSHA256, v.ConfigSHA256}
}

func localEvidenceContext(p desktopconnection.BrowserIdentity, c desktopconnection.Connection, v desktopconnection.Verification, r desktopconnection.ObservationRequest) bool {
	if p.Kind != "business_browser" || !project.ValidID(p.StationID) || !project.ValidID(p.SubjectID) || !project.ValidID(p.OrganizationID) ||
		p.StationID != c.StationID || p.OrganizationID != c.OrganizationID || p.SubjectID != c.OwnerUserID || c.DeletedAt != nil ||
		!project.ValidID(c.ConnectionID) || !project.ValidID(v.VerificationID) || !project.ValidID(r.ObservationID) ||
		v.ConnectionID != c.ConnectionID || v.ConnectionRevision != c.Revision || v.AuthorizationEpoch != c.AuthorizationEpoch || c.Revision < 1 || c.AuthorizationEpoch < 1 ||
		c.HostProductID != "workbuddy" || !desktopconnection.SupportedWorkBuddyScope(c.ScopeID) || c.DeviceID == "" || c.EnvironmentRef == "" || c.ReleaseID == "" ||
		!localEvidenceSHA(c.ManifestSHA256) || !localEvidenceSHA(v.ConfigSHA256) || !localEvidenceSHA(r.EvidenceSHA256) ||
		(v.Status != "pending" && v.Status != "collecting") || !v.ExpiresAt.After(time.Now()) {
		return false
	}
	switch r.Kind {
	case "installed", "loaded", "connected", "capabilities_ready":
		return true
	}
	return false
}

var _ desktopconnection.LocalEvidenceReader = (*DesktopLocalEvidence)(nil)
