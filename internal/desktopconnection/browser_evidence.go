package desktopconnection

import (
	"context"
	"errors"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// BrowserEvidenceIdentity is returned only by the Store's configured live
// browser authority. It is not public input and cannot mint an MCP credential.
type BrowserEvidenceIdentity struct {
	BrowserIdentity
	SessionID, MappingID                string
	MappingEpoch, UserRevocationVersion int64
	ExpiresAt                           time.Time
}

type BrowserEvidenceAuthority interface {
	ResolveEvidenceBrowser(context.Context, string) (BrowserEvidenceIdentity, error)
}

// BrowserEvidenceRead is a browser-only read capability for one completed
// registration and original request. It cannot create or mutate uploads.
type BrowserEvidenceRead struct {
	owner        *UploadRegistry
	principal    project.Principal
	identity     BrowserEvidenceIdentity
	binding      Context
	registration UploadRegistration
	requestDone  <-chan struct{}
	validUntil   time.Time
}

func (a *BrowserEvidenceRead) Principal() project.Principal {
	if a == nil {
		return project.Principal{}
	}
	return a.principal
}

// MatchesConnection rejects a stale verification context before Artifact I/O.
func (a *BrowserEvidenceRead) MatchesConnection(c Connection) bool {
	return a != nil && a.owner != nil && a.owner.consumer != nil && a.owner.consumer.store != nil && c.DeletedAt == nil &&
		a.binding.Status == "active" && a.binding.ConnectionID == c.ConnectionID && a.binding.StationID == c.StationID &&
		a.binding.OrganizationID == c.OrganizationID && a.binding.OwnerUserID == c.OwnerUserID &&
		a.binding.DeviceID == c.DeviceID && a.binding.HostProductID == c.HostProductID && a.binding.ScopeID == c.ScopeID &&
		a.binding.Revision == c.Revision && a.binding.AuthorizationEpoch == c.AuthorizationEpoch &&
		a.owner.consumer.store.environment == c.EnvironmentRef
}

func (r *UploadRegistry) ConnectionStore() *Store {
	if r == nil || r.consumer == nil {
		return nil
	}
	return r.consumer.store
}

func sameBrowserEvidenceIdentity(a, b BrowserEvidenceIdentity) bool {
	a.ExpiresAt, b.ExpiresAt = time.Time{}, time.Time{}
	return a == b
}

func sameEvidenceRegistration(a, b UploadRegistration) bool {
	if a.ContentRef == nil || b.ContentRef == nil || *a.ContentRef != *b.ContentRef {
		return false
	}
	a.ContentRef, b.ContentRef = nil, nil
	return a == b
}

func (a *BrowserEvidenceRead) SameRequestBinding(b *BrowserEvidenceRead) bool {
	return a != nil && b != nil && a.owner != nil && a.owner == b.owner && a.principal.Valid() &&
		a.principal == b.principal && a.binding == b.binding && a.requestDone == b.requestDone &&
		sameBrowserEvidenceIdentity(a.identity, b.identity) && !b.identity.ExpiresAt.After(a.identity.ExpiresAt) &&
		sameEvidenceRegistration(a.registration, b.registration)
}

func evidenceIdentityValid(p BrowserEvidenceIdentity, expected BrowserIdentity) bool {
	return p.BrowserIdentity == expected && expected.Kind == "business_browser" &&
		validID(p.StationID) && validID(p.OrganizationID) && validID(p.SubjectID) && validID(p.SessionID) && validID(p.MappingID) &&
		p.MappingEpoch > 0 && p.UserRevocationVersion >= 0 && p.ExpiresAt.After(time.Now()) && !p.ExpiresAt.After(time.Now().Add(8*time.Hour))
}

func (r *UploadRegistry) browserEvidenceBinding(ctx context.Context, secret string, expected BrowserIdentity, connection string, ref project.ContentRef) (BrowserEvidenceIdentity, Context, UploadRegistration, error) {
	var p BrowserEvidenceIdentity
	var binding Context
	var u UploadRegistration
	authority, ok := r.consumer.store.browser.(BrowserEvidenceAuthority)
	if !ok {
		return p, binding, u, ErrUnavailable
	}
	p, e := authority.ResolveEvidenceBrowser(ctx, secret)
	if e != nil {
		if errors.Is(e, ErrUnauthorized) || errors.Is(e, ErrForbidden) {
			return p, binding, u, ErrUnauthorized
		}
		return p, binding, u, ErrUnavailable
	}
	if !evidenceIdentityValid(p, expected) || p.StationID != r.consumer.store.station {
		return p, binding, u, ErrUnauthorized
	}
	binding, e = r.consumer.store.CurrentContext(ctx, connection)
	if e != nil {
		return p, binding, u, e
	}
	if binding.Status != "active" || binding.OrganizationID != p.OrganizationID || binding.OwnerUserID != p.SubjectID || binding.HostProductID != "workbuddy" || !SupportedWorkBuddyScope(binding.ScopeID) {
		return p, binding, u, ErrForbidden
	}
	u, e = r.browserEvidenceRegistration(ctx, p, binding, ref)
	return p, binding, u, e
}

func (r *UploadRegistry) browserEvidenceRegistration(ctx context.Context, p BrowserEvidenceIdentity, binding Context, ref project.ContentRef) (UploadRegistration, error) {
	u, e := scanUpload(r.consumer.store.pool.QueryRow(ctx, "SELECT "+uploadColumns+` FROM studio.desktop_artifact_uploads
 WHERE station_id=$1 AND organization_id=$2 AND subject_id=$3 AND connection_id=$4
 AND store_id=$5 AND artifact_id=$6 AND version_id=$7 AND state='completed'`,
		p.StationID, p.OrganizationID, p.SubjectID, binding.ConnectionID, ref.StoreID, ref.ArtifactID, ref.VersionID))
	// The schema's UNIQUE(organization_id,store_id,artifact_id,version_id)
	// guarantees uniqueness, including expired/revoked historical records.
	if e != nil {
		return u, e
	}
	if u.ContentRef == nil || *u.ContentRef != ref || u.MappingID != p.MappingID || u.MappingEpoch != p.MappingEpoch ||
		!u.Intent.valid() || !validDigest(u.Intent.RequestSHA256) || u.Intent.Size < 1 || u.Intent.Size > 64<<10 {
		return UploadRegistration{}, ErrForbidden
	}
	return u, nil
}

// ResolveBrowserEvidence always resolves the ORIGINAL secret through the
// configured browser authority and repeats Project write authorization. No
// database lease spans either dependency call. It retains no secret itself.
func (r *UploadRegistry) ResolveBrowserEvidence(ctx context.Context, secret string, expected BrowserIdentity, connection string, ref project.ContentRef, requestID string) (*BrowserEvidenceRead, error) {
	if r == nil || r.consumer == nil || r.consumer.store == nil || len(secret) == 0 || len(secret) > 4096 || !validID(connection) || !ref.Valid() || !validID(requestID) {
		return nil, ErrInvalid
	}
	done := ctx.Done()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return nil, ErrUnauthorized
	}
	p, binding, u, e := r.browserEvidenceBinding(ctx, secret, expected, connection, ref)
	if e != nil {
		return nil, e
	}
	principal := project.Principal{OrganizationID: p.OrganizationID, SubjectID: p.SubjectID, RequestID: requestID}
	if e = r.authority.AuthorizeUploadWrite(ctx, principal, u.Intent, u.ContentRef); e != nil {
		if errors.Is(e, project.ErrForbidden) {
			return nil, ErrForbidden
		}
		if errors.Is(e, project.ErrConflict) {
			return nil, ErrRevision
		}
		return nil, ErrUnavailable
	}
	afterP, afterBinding, afterU, e := r.browserEvidenceBinding(ctx, secret, expected, connection, ref)
	if e != nil {
		return nil, e
	}
	if !sameBrowserEvidenceIdentity(p, afterP) || afterP.ExpiresAt.After(p.ExpiresAt) || binding != afterBinding || !sameEvidenceRegistration(u, afterU) || ctx.Err() != nil {
		return nil, ErrForbidden
	}
	until := time.Now().Add(2 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(until) {
		until = end
	}
	if afterP.ExpiresAt.Before(until) {
		until = afterP.ExpiresAt
	}
	return &BrowserEvidenceRead{r, principal, afterP, binding, u, done, until}, nil
}

// CheckBrowserEvidence verifies the short dispatch lease, cancellation and
// primary Store facts. A later external dispatch must freshly Resolve again.
func (r *UploadRegistry) CheckBrowserEvidence(ctx context.Context, a *BrowserEvidenceRead) (UploadRegistration, error) {
	if a == nil || a.owner != r || r == nil || r.consumer == nil || r.consumer.store == nil ||
		a.registration.ContentRef == nil || !a.registration.ContentRef.Valid() ||
		!a.principal.Valid() || !a.validUntil.After(time.Now()) || ctx.Err() != nil {
		return UploadRegistration{}, ErrUnauthorized
	}
	select {
	case <-a.requestDone:
		return UploadRegistration{}, ErrUnauthorized
	default:
	}
	binding, e := r.consumer.store.CurrentContext(ctx, a.binding.ConnectionID)
	if e != nil {
		return UploadRegistration{}, e
	}
	if binding != a.binding {
		return UploadRegistration{}, ErrForbidden
	}
	u, e := r.browserEvidenceRegistration(ctx, a.identity, binding, *a.registration.ContentRef)
	if e != nil {
		return UploadRegistration{}, e
	}
	if !sameEvidenceRegistration(a.registration, u) {
		return UploadRegistration{}, ErrRevision
	}
	if ctx.Err() != nil || !a.validUntil.After(time.Now()) {
		return UploadRegistration{}, ErrUnauthorized
	}
	select {
	case <-a.requestDone:
		return UploadRegistration{}, ErrUnauthorized
	default:
	}
	return u, nil
}
