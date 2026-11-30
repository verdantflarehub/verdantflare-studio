package desktopconnection

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ErrVerificationStale = errors.New("desktop verification no longer current")
var ErrObservationLimit = errors.New("desktop observation limit reached")

// VerificationAuthority reads current membership/mapping epochs, credentials
// and service capability versions. It must not synthesize these from a request
// or a prior success. A missing adapter disables this API, not its checks.
type VerificationAuthority interface {
	Snapshot(context.Context, string, BrowserIdentity, Connection) (VerificationSnapshot, error)
}
type VerificationSnapshot struct {
	IdentitySHA256     string
	CapabilitiesSHA256 string
}
type EvidenceRef struct {
	StoreID    string `json:"store_id"`
	ArtifactID string `json:"artifact_id"`
	VersionID  string `json:"version_id"`
}
type ObservationRequest struct {
	ObservationID  string      `json:"observation_id"`
	Kind           string      `json:"kind"`
	EvidenceRef    EvidenceRef `json:"evidence_ref"`
	EvidenceSHA256 string      `json:"evidence_sha256"`
}

// ReadLocal must authorize this exact fixed ContentRef, read bounded controlled
// content and verify its SHA/type. No URLs, executable uploads or caller source
// labels are accepted. This confirmation can only yield local_reported.
type LocalEvidenceReader interface {
	ReadLocal(context.Context, string, BrowserIdentity, Connection, Verification, ObservationRequest) (LocalEvidenceConfirmation, error)
}
type LocalEvidenceConfirmation struct {
	EvidenceRef    EvidenceRef
	EvidenceSHA256 string
	AdapterVersion string
}
type Verification struct {
	VerificationID     string     `json:"verification_id"`
	ConnectionID       string     `json:"connection_id"`
	ConnectionRevision int64      `json:"connection_revision"`
	AuthorizationEpoch int64      `json:"authorization_epoch"`
	ContextSHA256      string     `json:"-"`
	IdentitySHA256     string     `json:"-"`
	CapabilitiesSHA256 string     `json:"capabilities_sha256"`
	ConfigSHA256       string     `json:"config_sha256"`
	Status             string     `json:"status"`
	CreatedAt          time.Time  `json:"created_at"`
	ExpiresAt          time.Time  `json:"expires_at"`
	InvalidatedAt      *time.Time `json:"invalidated_at"`
	RequiredChecks     []string   `json:"required_checks"`
}
type Observation struct {
	ObservationRequest
	Source         string    `json:"source"`
	AdapterVersion string    `json:"adapter_version"`
	ReceivedAt     time.Time `json:"received_at"`
}
type VerificationStore struct {
	store     *Store
	authority VerificationAuthority
	reader    LocalEvidenceReader
}

// ConnectionStore allows public adapters to enforce exact Store ownership;
// matching a Station ID alone does not establish the same environment/identity.
func (s *VerificationStore) ConnectionStore() *Store { return s.store }

func NewVerificationStore(store *Store, authority VerificationAuthority, reader LocalEvidenceReader) (*VerificationStore, error) {
	if store == nil || store.pool == nil {
		return nil, ErrInvalid
	}
	if owned, ok := reader.(interface{ ConnectionStore() *Store }); ok && owned.ConnectionStore() != store {
		return nil, ErrInvalid
	}
	return &VerificationStore{store, authority, reader}, nil
}
func (s *VerificationStore) current(ctx context.Context, session, id string) (BrowserIdentity, Connection, VerificationSnapshot, error) {
	p, e := s.store.identity(ctx, session)
	if e != nil {
		return p, Connection{}, VerificationSnapshot{}, e
	}
	if !validID(id) {
		return p, Connection{}, VerificationSnapshot{}, ErrNotFound
	}
	c, e := s.connection(ctx, s.store.pool, p, id, false)
	if e != nil {
		return p, c, VerificationSnapshot{}, e
	}
	if s.authority == nil {
		return p, c, VerificationSnapshot{}, ErrUnavailable
	}
	// No transaction or pool connection survives into the authority call.
	v, e := s.authority.Snapshot(ctx, session, p, c)
	if e != nil || !validDigest(v.IdentitySHA256) || !validDigest(v.CapabilitiesSHA256) {
		if errors.Is(e, ErrForbidden) || errors.Is(e, ErrUnauthorized) {
			return p, c, v, ErrUnauthorized
		}
		return p, c, v, ErrUnavailable
	}
	return p, c, v, nil
}

type verificationQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *VerificationStore) connection(ctx context.Context, q verificationQuerier, p BrowserIdentity, id string, lock bool) (Connection, error) {
	query := "SELECT " + columns + ` FROM studio.desktop_connections WHERE connection_id=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4 AND environment_ref=$5 AND deleted_at IS NULL`
	if lock {
		query += " FOR UPDATE"
	}
	return scan(q.QueryRow(ctx, query, id, s.store.station, p.OrganizationID, p.SubjectID, s.store.environment))
}
func verificationContext(c Connection) string {
	if c.ConnectionMode == NativeMCP {
		return requestHash(struct {
			Domain, Mode                                                         string
			Preparation                                                          *string
			Intent, Release, Manifest                                            *string
			ID, Station, Organization, Subject, Device, Host, Scope, Environment string
			Revision, Epoch                                                      int64
			Config                                                               *string
		}{"vf-native-connection-context-v1", NativeMCP, c.NativePreparationID, nil, nil, nil,
			c.ConnectionID, c.StationID, c.OrganizationID, c.OwnerUserID, c.DeviceID, c.HostProductID, c.ScopeID, c.EnvironmentRef, c.Revision, c.AuthorizationEpoch, c.ConfigSHA256})
	}
	// Includes the fixed target, revision/epoch, release, intent and nullable
	// trusted config hash. Label/timestamps do not act as authorization facts.
	return requestHash(struct {
		ID, Station, Organization, Subject, Device, Host, Scope, Environment, Intent, Release, Manifest string
		Revision, Epoch                                                                                 int64
		Config                                                                                          *string
	}{c.ConnectionID, c.StationID, c.OrganizationID, c.OwnerUserID, c.DeviceID, c.HostProductID, c.ScopeID, c.EnvironmentRef, c.IntentID, c.ReleaseID, c.ManifestSHA256, c.Revision, c.AuthorizationEpoch, c.ConfigSHA256})
}

const verificationColumns = `verification_id::text,connection_id::text,connection_revision,authorization_epoch,context_sha256,identity_sha256,capabilities_sha256,config_sha256,status,created_at,expires_at,invalidated_at`

func scanVerification(row pgx.Row) (Verification, error) {
	var v Verification
	e := row.Scan(&v.VerificationID, &v.ConnectionID, &v.ConnectionRevision, &v.AuthorizationEpoch, &v.ContextSHA256, &v.IdentitySHA256, &v.CapabilitiesSHA256, &v.ConfigSHA256, &v.Status, &v.CreatedAt, &v.ExpiresAt, &v.InvalidatedAt)
	if errors.Is(e, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if e != nil {
		return v, ErrUnavailable
	}
	v.RequiredChecks = []string{"installed", "loaded", "connected", "capabilities_ready"}
	v.CreatedAt, v.ExpiresAt = v.CreatedAt.UTC(), v.ExpiresAt.UTC()
	return v, nil
}
func (s *VerificationStore) audit(ctx context.Context, tx pgx.Tx, p BrowserIdentity, id, action string) error {
	_, e := tx.Exec(ctx, `INSERT INTO studio.studio_events(event_id,organization_id,subject_id,request_id,action,resource_id) VALUES($1,$2,$3,$4,$5,$6)`, uuid.Must(uuid.NewV7()).String(), p.OrganizationID, p.SubjectID, uuid.Must(uuid.NewV7()).String(), action, id)
	if e != nil {
		return ErrUnavailable
	}
	return nil
}

// checkLocked is called with the connection locked first, then the batch. It
// persists expiry/invalidation in the same transaction as its audit. Callers
// must commit even when stale=true, but must not run the requested operation.
func (s *VerificationStore) checkLocked(ctx context.Context, tx pgx.Tx, p BrowserIdentity, c Connection, snapshot VerificationSnapshot, id string) (v Verification, stale bool, err error) {
	v, err = scanVerification(tx.QueryRow(ctx, "SELECT "+verificationColumns+` FROM studio.desktop_verifications WHERE verification_id=$1 AND connection_id=$2 FOR UPDATE`, id, c.ConnectionID))
	if err != nil {
		return
	}
	if v.Status == "invalidated" || v.Status == "expired" {
		return v, true, nil
	}
	var now time.Time
	if err = tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return v, false, ErrUnavailable
	}
	status := ""
	if v.ContextSHA256 != verificationContext(c) || v.IdentitySHA256 != snapshot.IdentitySHA256 || v.CapabilitiesSHA256 != snapshot.CapabilitiesSHA256 {
		status = "invalidated"
	} else if !now.Before(v.ExpiresAt) {
		status = "expired"
	}
	if status == "" {
		return v, false, nil
	}
	v, err = scanVerification(tx.QueryRow(ctx, `UPDATE studio.desktop_verifications SET status=$2,invalidated_at=CASE WHEN $2='invalidated' THEN clock_timestamp() ELSE NULL END WHERE verification_id=$1 RETURNING `+verificationColumns, id, status))
	if err == nil {
		err = s.audit(ctx, tx, p, c.ConnectionID, "desktop-verification."+status)
	}
	return v, true, err
}

func (s *VerificationStore) Start(ctx context.Context, session, key, id string, revision int64, configSHA256 string) (Verification, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if !validKey(key) || revision < 1 || !validDigest(configSHA256) {
		return Verification{}, ErrInvalid
	}
	p, before, snapshot, e := s.current(ctx, session, id)
	if e != nil {
		return Verification{}, e
	}
	tx, e := s.store.pool.Begin(ctx)
	if e != nil {
		return Verification{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	if e = s.store.lock(ctx, tx, p, key); e != nil {
		return Verification{}, e
	}
	c, e := s.connection(ctx, tx, p, id, true)
	if e != nil {
		return Verification{}, e
	}
	if c.Revision != revision || verificationContext(c) != verificationContext(before) {
		return Verification{}, ErrRevision
	}
	hash := requestHash(struct {
		Action, ID, Config string
		Revision           int64
	}{"verification.start", id, configSHA256, revision})
	var out Verification
	_, hit, e := s.store.replay(ctx, tx, p, key, hash, &out)
	if e != nil {
		return out, e
	}
	if hit {
		var stale bool
		out, stale, e = s.checkLocked(ctx, tx, p, c, snapshot, out.VerificationID)
		if e != nil || tx.Commit(ctx) != nil {
			return Verification{}, ErrUnavailable
		}
		if stale {
			return out, ErrVerificationStale
		}
		return out, nil
	}
	out, e = scanVerification(tx.QueryRow(ctx, `WITH t AS (SELECT clock_timestamp() AS n)
 INSERT INTO studio.desktop_verifications(verification_id,connection_id,connection_revision,authorization_epoch,context_sha256,identity_sha256,capabilities_sha256,config_sha256,created_at,expires_at)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,n,n+interval '10 minutes' FROM t RETURNING `+verificationColumns,
		uuid.Must(uuid.NewV7()).String(), id, c.Revision, c.AuthorizationEpoch, verificationContext(c), snapshot.IdentitySHA256, snapshot.CapabilitiesSHA256, configSHA256))
	if e != nil {
		return out, e
	}
	if e = s.store.record(ctx, tx, p, key, hash, id, "desktop-verification.start", out); e != nil {
		return Verification{}, e
	}
	if tx.Commit(ctx) != nil {
		return Verification{}, ErrUnavailable
	}
	return out, nil
}

func (s *VerificationStore) Get(ctx context.Context, session, connectionID, verificationID string) (Verification, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if !validID(verificationID) {
		return Verification{}, ErrNotFound
	}
	p, before, snapshot, e := s.current(ctx, session, connectionID)
	if e != nil {
		return Verification{}, e
	}
	tx, e := s.store.pool.Begin(ctx)
	if e != nil {
		return Verification{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	c, e := s.connection(ctx, tx, p, connectionID, true)
	if e != nil {
		return Verification{}, e
	}
	if verificationContext(c) != verificationContext(before) {
		return Verification{}, ErrRevision
	}
	v, _, e := s.checkLocked(ctx, tx, p, c, snapshot, verificationID)
	if e != nil {
		return Verification{}, e
	}
	if tx.Commit(ctx) != nil {
		return Verification{}, ErrUnavailable
	}
	return v, nil
}
