package desktopconnection

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// UploadIntent is the fixed Project write binding. It is not an Artifact source
// label and is never accepted as proof of permission by itself.
type UploadIntent struct {
	ProjectID, RevisionID, WriteID, SHA256 string
	Size                                   int64
	RequestSHA256                          string
}

func (i UploadIntent) valid() bool {
	return validID(i.ProjectID) && validID(i.RevisionID) && validID(i.WriteID) && validDigest(i.SHA256) && i.Size >= 0 && i.Size <= 1<<30 && (i.RequestSHA256 == "" || validDigest(i.RequestSHA256))
}

// The production adapter must call Project's authorize_transfer on every call,
// under this request's real principal. It must not cache positive results.
type UploadWriteAuthority interface {
	AuthorizeUploadWrite(context.Context, project.Principal, UploadIntent, *project.ContentRef) error
}

type UploadRegistration struct {
	RegistrationID, StationID, OrganizationID, SubjectID, ConnectionID string
	MappingID                                                          string
	MappingEpoch                                                       int64
	Intent                                                             UploadIntent
	UploadID                                                           string
	ContentRef                                                         *project.ContentRef
	State                                                              string
	Revision                                                           int64
	CreatedAt, UpdatedAt, ExpiresAt                                    time.Time
}

// UploadRegistry records server-observed transport facts only. Its mutation
// methods are internal coordination APIs, not routes or client claims. Bind is
// called AFTER verifying Prepare, Complete AFTER verifying Artifact Commit.
// This module does not call Artifact or prove a transport already happened.
type UploadRegistry struct {
	consumer  *CredentialConsumer
	authority UploadWriteAuthority
}

// UsesConsumer checks controlled composition, not permission or host input.
func (r *UploadRegistry) UsesConsumer(c *CredentialConsumer) bool {
	return r != nil && c != nil && r.consumer == c
}

func NewUploadRegistry(c *CredentialConsumer, a UploadWriteAuthority) (*UploadRegistry, error) {
	if c == nil || c.store == nil || c.store.pool == nil || a == nil {
		return nil, ErrInvalid
	}
	return &UploadRegistry{c, a}, nil
}

const uploadColumns = `registration_id::text,station_id::text,organization_id::text,subject_id::text,connection_id::text,
 mapping_id::text,mapping_epoch,target_id::text,target_revision_id::text,write_id::text,sha256,size,
 COALESCE(upload_id::text,''),COALESCE(store_id::text,''),COALESCE(artifact_id::text,''),COALESCE(version_id::text,''),
 state,revision,created_at,updated_at,expires_at,request_sha256`

func scanUpload(row pgx.Row) (UploadRegistration, error) {
	var r UploadRegistration
	var ref project.ContentRef
	e := row.Scan(&r.RegistrationID, &r.StationID, &r.OrganizationID, &r.SubjectID, &r.ConnectionID,
		&r.MappingID, &r.MappingEpoch, &r.Intent.ProjectID, &r.Intent.RevisionID, &r.Intent.WriteID, &r.Intent.SHA256, &r.Intent.Size,
		&r.UploadID, &ref.StoreID, &ref.ArtifactID, &ref.VersionID, &r.State, &r.Revision, &r.CreatedAt, &r.UpdatedAt, &r.ExpiresAt, &r.Intent.RequestSHA256)
	if errors.Is(e, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if e != nil {
		return r, ErrUnavailable
	}
	if r.UploadID != "" {
		r.ContentRef = &ref
	}
	return r, nil
}

func (r *UploadRegistry) check(ctx context.Context, a *CredentialAuthorization) error {
	if a == nil || !validID(a.mappingID) || a.mappingEpoch <= 0 {
		return ErrUnauthorized
	}
	return r.consumer.Recheck(ctx, a, a.principal.RequestID)
}

// CheckRequest validates the same private authorization object for read/tool
// dispatches that do not mutate an upload. It grants no content permission.
func (r *UploadRegistry) CheckRequest(ctx context.Context, a *CredentialAuthorization) error {
	return r.check(ctx, a)
}

func uploadMatches(a *CredentialAuthorization, u UploadRegistration) bool {
	return u.StationID == a.binding.StationID && u.OrganizationID == a.principal.OrganizationID &&
		u.SubjectID == a.principal.SubjectID && u.ConnectionID == a.binding.ConnectionID &&
		u.MappingID == a.mappingID && u.MappingEpoch == a.mappingEpoch
}

func (r *UploadRegistry) authorize(ctx context.Context, a *CredentialAuthorization, i UploadIntent, ref *project.ContentRef) error {
	if e := r.check(ctx, a); e != nil {
		return e
	}
	if e := r.authority.AuthorizeUploadWrite(ctx, a.principal, i, ref); e != nil {
		if errors.Is(e, project.ErrForbidden) {
			return ErrForbidden
		}
		if errors.Is(e, project.ErrConflict) {
			return ErrRevision
		}
		return ErrUnavailable
	}
	return r.check(ctx, a)
}

// lockConnection follows the global connection-before-registration lock order.
// No external request occurs while holding this transaction/connection.
func (r *UploadRegistry) lockConnection(ctx context.Context, tx pgx.Tx, a *CredentialAuthorization) error {
	if e := r.checkDeadline(a); e != nil {
		return e
	}
	c, e := scan(tx.QueryRow(ctx, "SELECT "+columns+` FROM studio.desktop_connections
 WHERE connection_id=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4 AND environment_ref=$5 FOR SHARE`,
		a.binding.ConnectionID, a.binding.StationID, a.principal.OrganizationID, a.principal.SubjectID, r.consumer.store.environment))
	if e != nil {
		return e
	}
	if c.DeletedAt != nil || c.Revision != a.binding.Revision || c.AuthorizationEpoch != a.binding.AuthorizationEpoch {
		return ErrForbidden
	}
	return r.checkDeadline(a)
}

func (r *UploadRegistry) checkDeadline(a *CredentialAuthorization) error {
	if a == nil || a.owner != r.consumer || !a.validUntil.After(time.Now()) {
		return ErrUnauthorized
	}
	select {
	case <-a.requestDone:
		return ErrUnauthorized
	default:
		return nil
	}
}

// Begin commits preparing BEFORE callers may send a Prepare to Artifact. A
// replay still requires fresh identity and Project authority; it cannot retarget
// or repair a revoked/mismatched original mapping by using the same subject.
func (r *UploadRegistry) Begin(ctx context.Context, a *CredentialAuthorization, i UploadIntent) (UploadRegistration, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !i.valid() {
		return UploadRegistration{}, ErrInvalid
	}
	if e := r.authorize(ctx, a, i, nil); e != nil {
		return UploadRegistration{}, e
	}
	tx, e := r.consumer.store.pool.Begin(ctx)
	if e != nil {
		return UploadRegistration{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	if e = r.lockConnection(ctx, tx, a); e != nil {
		return UploadRegistration{}, e
	}
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,11))`, a.principal.OrganizationID+":"+a.principal.SubjectID+":"+i.WriteID); e != nil {
		return UploadRegistration{}, ErrUnavailable
	}
	var retired bool
	if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM studio.desktop_artifact_upload_tombstones
 WHERE key_sha256=studio.desktop_upload_key($1,$2,$3))`, a.principal.OrganizationID, a.principal.SubjectID, i.WriteID).Scan(&retired); e != nil {
		return UploadRegistration{}, ErrUnavailable
	}
	if retired {
		return UploadRegistration{}, ErrIdempotency
	}
	u, e := scanUpload(tx.QueryRow(ctx, "SELECT "+uploadColumns+` FROM studio.desktop_artifact_uploads
 WHERE organization_id=$1 AND subject_id=$2 AND write_id=$3 FOR UPDATE`, a.principal.OrganizationID, a.principal.SubjectID, i.WriteID))
	if e == nil {
		var current bool
		if e = tx.QueryRow(ctx, `SELECT expires_at>clock_timestamp() OR state='completed' FROM studio.desktop_artifact_uploads WHERE registration_id=$1`, u.RegistrationID).Scan(&current); e != nil {
			return UploadRegistration{}, ErrUnavailable
		}
		if !uploadMatches(a, u) || u.Intent != i || u.State == "failed" || u.State == "expired" || !current {
			return UploadRegistration{}, ErrIdempotency
		}
		// completed is returned only for read/reconciliation. Callers must never
		// issue a fresh Prepare or PUT for this terminal record.
		return u, r.commit(ctx, tx, a)
	}
	if !errors.Is(e, ErrNotFound) {
		return UploadRegistration{}, e
	}
	id, e := uuid.NewV7()
	if e != nil {
		return UploadRegistration{}, ErrUnavailable
	}
	u, e = scanUpload(tx.QueryRow(ctx, `INSERT INTO studio.desktop_artifact_uploads
 (registration_id,station_id,organization_id,subject_id,connection_id,mapping_id,mapping_epoch,target_kind,target_id,target_revision_id,write_id,sha256,size,request_sha256,created_at,updated_at,expires_at)
 SELECT $1,$2,$3,$4,$5,$6,$7,'project',$8,$9,$10,$11,$12,$13,t,t,t+interval '24 hours' FROM (SELECT clock_timestamp() t) clock
 RETURNING `+uploadColumns, id.String(), a.binding.StationID, a.principal.OrganizationID, a.principal.SubjectID, a.binding.ConnectionID,
		a.mappingID, a.mappingEpoch, i.ProjectID, i.RevisionID, i.WriteID, i.SHA256, i.Size, i.RequestSHA256))
	if e != nil {
		return UploadRegistration{}, e
	}
	return u, r.commit(ctx, tx, a)
}

func (r *UploadRegistry) commit(ctx context.Context, tx pgx.Tx, a *CredentialAuthorization) error {
	if e := r.checkDeadline(a); e != nil {
		return e
	}
	if tx.Commit(ctx) != nil {
		return ErrUnavailable
	}
	return nil
}

// BindPrepared accepts only a reply already validated by the controlled
// Artifact adapter. It does not accept externally supplied ownership claims.
func (r *UploadRegistry) BindPrepared(ctx context.Context, a *CredentialAuthorization, registration string, revision int64, upload string, ref project.ContentRef) (UploadRegistration, error) {
	if !validID(upload) || !ref.Valid() {
		return UploadRegistration{}, ErrInvalid
	}
	return r.mutate(ctx, a, registration, revision, "prepared", upload, &ref)
}

// StartUploading must succeed BEFORE any bytes are forwarded. A whole-object
// retry advances revision, so concurrent stale callers cannot both dispatch.
func (r *UploadRegistry) StartUploading(ctx context.Context, a *CredentialAuthorization, registration string, revision int64) (UploadRegistration, error) {
	return r.mutate(ctx, a, registration, revision, "uploading", "", nil)
}

// Complete is called only after verifying a committed Artifact Version matches
// the persisted upload/ref/SHA/size. It is not a public completion protocol.
func (r *UploadRegistry) Complete(ctx context.Context, a *CredentialAuthorization, registration string, revision int64) (UploadRegistration, error) {
	return r.mutate(ctx, a, registration, revision, "completed", "", nil)
}

func (r *UploadRegistry) mutate(ctx context.Context, a *CredentialAuthorization, registration string, revision int64, next, upload string, ref *project.ContentRef) (UploadRegistration, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !validID(registration) || revision < 1 {
		return UploadRegistration{}, ErrInvalid
	}
	if e := r.check(ctx, a); e != nil {
		return UploadRegistration{}, e
	}
	u, e := r.lookup(ctx, a, "registration_id", registration)
	if e != nil {
		return UploadRegistration{}, e
	}
	if !uploadMatches(a, u) {
		return UploadRegistration{}, ErrForbidden
	}
	if u.Revision != revision {
		return UploadRegistration{}, ErrRevision
	}
	if e = r.authorize(ctx, a, u.Intent, u.ContentRef); e != nil {
		return UploadRegistration{}, e
	}
	tx, e := r.consumer.store.pool.Begin(ctx)
	if e != nil {
		return UploadRegistration{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	if e = r.lockConnection(ctx, tx, a); e != nil {
		return UploadRegistration{}, e
	}
	u, e = scanUpload(tx.QueryRow(ctx, "SELECT "+uploadColumns+` FROM studio.desktop_artifact_uploads
 WHERE registration_id=$1 AND organization_id=$2 AND subject_id=$3 FOR UPDATE`, registration, a.principal.OrganizationID, a.principal.SubjectID))
	if e != nil {
		return UploadRegistration{}, e
	}
	if !uploadMatches(a, u) {
		return UploadRegistration{}, ErrForbidden
	}
	if u.Revision != revision {
		return UploadRegistration{}, ErrRevision
	}
	var current bool
	if e = tx.QueryRow(ctx, `SELECT expires_at>clock_timestamp() FROM studio.desktop_artifact_uploads WHERE registration_id=$1`, registration).Scan(&current); e != nil {
		return UploadRegistration{}, ErrUnavailable
	}
	if !current || u.State == "completed" || u.State == "expired" || u.State == "failed" {
		return UploadRegistration{}, ErrForbidden
	}
	if next == "prepared" && u.State != "preparing" {
		// Exact response reconciliation does not change the binding or revision.
		if u.UploadID == upload && u.ContentRef != nil && *u.ContentRef == *ref {
			return u, r.commit(ctx, tx, a)
		}
		return UploadRegistration{}, ErrIdempotency
	}
	if (next == "uploading" && u.State != "prepared" && u.State != "uploading") || (next == "completed" && u.State != "uploading") {
		return UploadRegistration{}, ErrRevision
	}
	var out UploadRegistration
	if next == "prepared" {
		out, e = scanUpload(tx.QueryRow(ctx, `UPDATE studio.desktop_artifact_uploads SET state='prepared',upload_id=$3,store_id=$4,artifact_id=$5,version_id=$6,revision=revision+1,updated_at=clock_timestamp()
 WHERE registration_id=$1 AND revision=$2 AND expires_at>clock_timestamp() RETURNING `+uploadColumns, registration, revision, upload, ref.StoreID, ref.ArtifactID, ref.VersionID))
	} else {
		out, e = scanUpload(tx.QueryRow(ctx, `UPDATE studio.desktop_artifact_uploads SET state=$3,revision=revision+1,updated_at=clock_timestamp()
 WHERE registration_id=$1 AND revision=$2 AND expires_at>clock_timestamp() RETURNING `+uploadColumns, registration, revision, next))
	}
	if e != nil {
		return UploadRegistration{}, e
	}
	return out, r.commit(ctx, tx, a)
}

func (r *UploadRegistry) lookup(ctx context.Context, a *CredentialAuthorization, field, value string) (UploadRegistration, error) {
	// field is selected by server code only; it is never a user identifier.
	if field != "registration_id" && field != "upload_id" && field != "version_id" && field != "write_id" {
		return UploadRegistration{}, ErrInvalid
	}
	return scanUpload(r.consumer.store.pool.QueryRow(ctx, "SELECT "+uploadColumns+` FROM studio.desktop_artifact_uploads
 WHERE `+field+`=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4`, value, a.binding.StationID, a.principal.OrganizationID, a.principal.SubjectID))
}

// ResolveUpload resolves only this subject's persistent binding; a client
// cannot substitute a target alongside an upload ID. Mutations must still CAS.
func (r *UploadRegistry) ResolveUpload(ctx context.Context, a *CredentialAuthorization, upload string) (UploadRegistration, error) {
	return r.resolve(ctx, a, "upload_id", upload, nil)
}

// ResolveWrite retains the first target revision on retries. Only the original
// subject/connection/mapping may recover it, with fresh current write authority.
func (r *UploadRegistry) ResolveWrite(ctx context.Context, a *CredentialAuthorization, write string) (UploadRegistration, error) {
	return r.resolve(ctx, a, "write_id", write, nil)
}

// ResolveCompleted is the narrow pre-commit readback path. It repeats the
// original Project write check instead of pretending a manifest contains ref.
func (r *UploadRegistry) ResolveCompleted(ctx context.Context, a *CredentialAuthorization, ref project.ContentRef) (UploadRegistration, error) {
	if !ref.Valid() {
		return UploadRegistration{}, ErrInvalid
	}
	return r.resolve(ctx, a, "version_id", ref.VersionID, &ref)
}

func (r *UploadRegistry) resolve(ctx context.Context, a *CredentialAuthorization, field, value string, completed *project.ContentRef) (UploadRegistration, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !validID(value) {
		return UploadRegistration{}, ErrInvalid
	}
	if e := r.check(ctx, a); e != nil {
		return UploadRegistration{}, e
	}
	u, e := r.lookup(ctx, a, field, value)
	if e != nil {
		return UploadRegistration{}, e
	}
	if !uploadMatches(a, u) || u.State == "expired" || u.State == "failed" ||
		(completed != nil && (u.State != "completed" || u.ContentRef == nil || *u.ContentRef != *completed)) {
		return UploadRegistration{}, ErrForbidden
	}
	if e = r.authorize(ctx, a, u.Intent, u.ContentRef); e != nil {
		return UploadRegistration{}, e
	}
	// The domain round trip may overlap expiry/compaction or another dispatch.
	// Re-read the row and lock the current connection before releasing a binding.
	tx, e := r.consumer.store.pool.Begin(ctx)
	if e != nil {
		return UploadRegistration{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	if e = r.lockConnection(ctx, tx, a); e != nil {
		return UploadRegistration{}, e
	}
	after, e := scanUpload(tx.QueryRow(ctx, "SELECT "+uploadColumns+` FROM studio.desktop_artifact_uploads
 WHERE registration_id=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4
 AND (state='completed' OR expires_at>clock_timestamp()) FOR SHARE`, u.RegistrationID, a.binding.StationID, a.principal.OrganizationID, a.principal.SubjectID))
	if e != nil {
		return UploadRegistration{}, e
	}
	if after.Revision != u.Revision || !uploadMatches(a, after) {
		return UploadRegistration{}, ErrRevision
	}
	return after, r.commit(ctx, tx, a)
}
