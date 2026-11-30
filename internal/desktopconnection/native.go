package desktopconnection

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const NativeMCP = "native_mcp"
const ManagedInstall = "managed_install"

var ErrPreparationExpired = errors.New("native preparation expired")

// NativeTarget is controlled server configuration, never browser input. The
// exact configuration digest and organization must be rechecked on every use.
type NativeTarget struct {
	StationID, OrganizationID, PublicOrigin, EnvironmentRef     string
	ProviderRef, EntryRef, ConfigSHA256, HostProductID, ScopeID string
	ExpiresAt                                                   time.Time
}

// NativeIdentity contains fresh real-browser and provider-directory facts.
// DirectoryRevision is an upstream revision, not a locally invented version.
type NativeIdentity struct {
	BrowserEvidenceIdentity
	DirectoryRevision     string
	CheckedAt, ValidUntil time.Time
}

// NativeConnectionAuthority is deliberately independent of release authority.
// Missing adapters fail closed. Neither method creates a login or permissions.
type NativeConnectionAuthority interface {
	ResolveNativeEntry(context.Context, string) (NativeTarget, error)
	AuthorizeNative(context.Context, string, NativeTarget) (NativeIdentity, error)
}
type NativeConnections struct {
	store     *Store
	authority NativeConnectionAuthority
}

func NewNativeConnections(store *Store, authority NativeConnectionAuthority) (*NativeConnections, error) {
	if store == nil || store.pool == nil || !runtimePresent(authority) {
		return nil, ErrInvalid
	}
	if store.native != nil {
		return nil, ErrInvalid
	}
	n := &NativeConnections{store, authority}
	store.native = n
	return n, nil
}
func (n *NativeConnections) ConnectionStore() *Store { return n.store }

type NativePreparation struct {
	PreparationID string    `json:"preparation_id"`
	ExpiresAt     time.Time `json:"expires_at"`
}
type nativePreparation struct {
	NativePreparation
	target                                                       NativeTarget
	device, browserHash, status                                  string
	revision                                                     int64
	login, session, subject, mapping, directory, key, connection *string
	mappingEpoch, revocation                                     *int64
	consumed                                                     *time.Time
}

const nativeColumns = `preparation_id::text,expires_at,station_id::text,organization_id::text,environment_ref,provider_ref,entry_ref,entry_config_sha256,host_product_id,scope_id,device_id,browser_hash,status,revision,login_intent_id::text,business_session_id::text,subject_id::text,mapping_id::text,mapping_epoch,user_revocation_version,directory_revision,consumed_by_key::text,connection_id::text,consumed_at`

func scanNative(row pgx.Row) (nativePreparation, error) {
	var p nativePreparation
	e := row.Scan(&p.PreparationID, &p.ExpiresAt, &p.target.StationID, &p.target.OrganizationID, &p.target.EnvironmentRef, &p.target.ProviderRef, &p.target.EntryRef, &p.target.ConfigSHA256, &p.target.HostProductID, &p.target.ScopeID, &p.device, &p.browserHash, &p.status, &p.revision, &p.login, &p.session, &p.subject, &p.mapping, &p.mappingEpoch, &p.revocation, &p.directory, &p.key, &p.connection, &p.consumed)
	if errors.Is(e, pgx.ErrNoRows) {
		return p, ErrForbidden
	}
	if e != nil {
		return p, ErrUnavailable
	}
	return p, nil
}
func nativeSecret(s string) bool {
	b, e := base64.RawURLEncoding.DecodeString(s)
	return e == nil && len(b) == 32 && base64.RawURLEncoding.EncodeToString(b) == s
}
func nativeHash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func nativeBinding(p nativePreparation, secret string) bool {
	return nativeSecret(secret) && subtle.ConstantTimeCompare([]byte(p.browserHash), []byte(nativeHash(secret))) == 1
}
func (n *NativeConnections) target(ctx context.Context, entry string) (NativeTarget, error) {
	if !reference.MatchString(entry) {
		return NativeTarget{}, ErrInvalid
	}
	t, e := n.authority.ResolveNativeEntry(ctx, entry)
	if e != nil {
		return NativeTarget{}, nativeAuthorityError(e)
	}
	if t.EntryRef != entry || t.StationID != n.store.station || t.PublicOrigin != n.store.origin || t.EnvironmentRef != n.store.environment || !validID(t.OrganizationID) || !reference.MatchString(t.ProviderRef) || !validDigest(t.ConfigSHA256) || t.HostProductID != "workbuddy" || !SupportedWorkBuddyScope(t.ScopeID) || !t.ExpiresAt.After(time.Now()) {
		return NativeTarget{}, ErrUnavailable
	}
	return t, nil
}
func nativeAuthorityError(e error) error {
	for _, v := range []error{ErrUnauthorized, ErrForbidden} {
		if errors.Is(e, v) {
			return v
		}
	}
	return ErrUnavailable
}
func sameNativeTarget(a, b NativeTarget) bool {
	a.PublicOrigin, b.PublicOrigin = "", ""
	a.ExpiresAt, b.ExpiresAt = time.Time{}, time.Time{}
	return a == b
}
func (n *NativeConnections) Prepare(ctx context.Context, entry string) (NativePreparation, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	t, e := n.target(ctx, entry)
	if e != nil {
		return NativePreparation{}, "", e
	}
	raw := make([]byte, 32)
	if _, e = rand.Read(raw); e != nil {
		return NativePreparation{}, "", ErrUnavailable
	}
	secret := base64.RawURLEncoding.EncodeToString(raw)
	expiry := time.Now().Add(4*time.Minute + 55*time.Second)
	if t.ExpiresAt.Before(expiry) {
		expiry = t.ExpiresAt
	}
	p, e := scanNative(n.store.pool.QueryRow(ctx, `INSERT INTO studio.desktop_native_preparations(preparation_id,station_id,organization_id,environment_ref,provider_ref,entry_ref,entry_config_sha256,host_product_id,scope_id,device_id,browser_hash,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING `+nativeColumns,
		uuid.Must(uuid.NewV7()).String(), t.StationID, t.OrganizationID, t.EnvironmentRef, t.ProviderRef, t.EntryRef, t.ConfigSHA256, t.HostProductID, t.ScopeID, uuid.Must(uuid.NewV7()).String(), nativeHash(secret), expiry))
	if e != nil {
		return NativePreparation{}, "", e
	}
	return p.NativePreparation, secret, nil
}
func (n *NativeConnections) read(ctx context.Context, q verificationQuerier, id, secret string, lock bool) (nativePreparation, error) {
	if !validID(id) || !nativeSecret(secret) {
		return nativePreparation{}, ErrForbidden
	}
	query := "SELECT " + nativeColumns + ` FROM studio.desktop_native_preparations WHERE preparation_id=$1 AND station_id=$2 AND environment_ref=$3`
	if lock {
		query += " FOR UPDATE"
	}
	p, e := scanNative(q.QueryRow(ctx, query, id, n.store.station, n.store.environment))
	if e != nil {
		return p, e
	}
	if !nativeBinding(p, secret) {
		return nativePreparation{}, ErrForbidden
	}
	if !p.ExpiresAt.After(time.Now()) {
		return nativePreparation{}, ErrPreparationExpired
	}
	if p.status == "cancelled" || p.status == "expired" {
		return nativePreparation{}, ErrForbidden
	}
	return p, nil
}

// LoginTarget performs no identity creation. Its stable digest excludes state
// revisions so login binding does not invalidate the flow it just prepared.
func (n *NativeConnections) LoginTarget(ctx context.Context, id, secret string) (NativeTarget, string, error) {
	p, e := n.read(ctx, n.store.pool, id, secret, false)
	if e != nil {
		return NativeTarget{}, "", e
	}
	if p.status != "prepared" {
		return NativeTarget{}, "", ErrForbidden
	}
	t, e := n.target(ctx, p.target.EntryRef)
	if e != nil {
		return NativeTarget{}, "", e
	}
	if !sameNativeTarget(t, p.target) {
		return NativeTarget{}, "", ErrForbidden
	}
	if p.ExpiresAt.Before(t.ExpiresAt) {
		t.ExpiresAt = p.ExpiresAt
	}
	return t, requestHash(struct{ Domain, Preparation, Config string }{"vf-native-login-target-v1", id, t.ConfigSHA256}), nil
}

// BindLogin must run in the same transaction that inserts the browser flow.
// It never permits a second intent, including after a lost prepare response.
func (n *NativeConnections) BindLogin(ctx context.Context, tx pgx.Tx, id, secret, intent string) error {
	if !validID(intent) {
		return ErrInvalid
	}
	p, e := n.read(ctx, tx, id, secret, true)
	if e != nil {
		return e
	}
	if p.status != "prepared" || p.login != nil {
		return ErrIdempotency
	}
	if _, e = tx.Exec(ctx, `UPDATE studio.desktop_native_preparations SET login_intent_id=$2,revision=revision+1 WHERE preparation_id=$1`, id, intent); e != nil {
		return ErrUnavailable
	}
	return nil
}
func validNativeIdentity(i NativeIdentity, t NativeTarget, started time.Time) bool {
	now := time.Now()
	expected := BrowserIdentity{t.StationID, t.OrganizationID, i.SubjectID, "business_browser"}
	return evidenceIdentityValid(i.BrowserEvidenceIdentity, expected) && validDirectoryRevision(i.DirectoryRevision) && !i.CheckedAt.Before(started.Add(-5*time.Second)) && !i.CheckedAt.After(now.Add(5*time.Second)) && i.ValidUntil.After(now) && !i.ValidUntil.After(i.CheckedAt.Add(2*time.Second)) && !i.ValidUntil.After(i.ExpiresAt)
}
func nativeIdentityMatches(p nativePreparation, i NativeIdentity) bool {
	return p.session != nil && *p.session == i.SessionID && p.subject != nil && *p.subject == i.SubjectID && p.mapping != nil && *p.mapping == i.MappingID && p.mappingEpoch != nil && *p.mappingEpoch == i.MappingEpoch && p.revocation != nil && *p.revocation == i.UserRevocationVersion && p.directory != nil && *p.directory == i.DirectoryRevision
}
func (n *NativeConnections) Create(ctx context.Context, session, key, id, secret string) (Connection, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !validKey(key) {
		return Connection{}, false, ErrInvalid
	}
	if session == "" {
		return Connection{}, false, ErrUnauthorized
	}
	before, e := n.read(ctx, n.store.pool, id, secret, false)
	if e != nil {
		return Connection{}, false, e
	}
	target, e := n.target(ctx, before.target.EntryRef)
	if e != nil {
		return Connection{}, false, e
	}
	if !sameNativeTarget(target, before.target) {
		return Connection{}, false, ErrForbidden
	}
	started := time.Now()
	identity, e := n.authority.AuthorizeNative(ctx, session, target)
	if e != nil {
		return Connection{}, false, nativeAuthorityError(e)
	}
	if !validNativeIdentity(identity, target, started) {
		return Connection{}, false, ErrUnauthorized
	}
	// Re-read controlled configuration after the upstream lookup, before locks.
	after, e := n.target(ctx, target.EntryRef)
	if e != nil {
		return Connection{}, false, e
	}
	if !sameNativeTarget(target, after) || !after.ExpiresAt.After(time.Now()) {
		return Connection{}, false, ErrForbidden
	}
	tx, e := n.store.pool.Begin(ctx)
	if e != nil {
		return Connection{}, false, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	p := identity.BrowserIdentity
	if e = n.store.lock(ctx, tx, p, key); e != nil {
		return Connection{}, false, e
	}
	preparation, e := n.read(ctx, tx, id, secret, true)
	if e != nil {
		return Connection{}, false, e
	}
	// This comparison also protects against local binding changes between reads.
	if !sameNativeTarget(preparation.target, target) || !identity.ValidUntil.After(time.Now()) || !target.ExpiresAt.After(time.Now()) {
		return Connection{}, false, ErrForbidden
	}
	hash := requestHash(struct{ Action, Preparation string }{"native-create-v1", id})
	var ignored Connection
	replayID, hit, e := n.store.replay(ctx, tx, p, key, hash, &ignored)
	if e != nil {
		return Connection{}, false, e
	}
	if preparation.status == "consumed" {
		if !hit || preparation.key == nil || *preparation.key != key || preparation.connection == nil || *preparation.connection != replayID || !nativeIdentityMatches(preparation, identity) {
			return Connection{}, false, ErrIdempotency
		}
		current, e := scan(tx.QueryRow(ctx, "SELECT "+columns+` FROM studio.desktop_connections WHERE connection_id=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4 AND environment_ref=$5 FOR SHARE`, replayID, n.store.station, p.OrganizationID, p.SubjectID, n.store.environment))
		if e != nil {
			return Connection{}, false, e
		}
		if current.DeletedAt != nil {
			return Connection{}, false, ErrNotFound
		}
		if current.ConnectionMode != NativeMCP || current.NativePreparationID == nil || *current.NativePreparationID != id {
			return Connection{}, false, ErrForbidden
		}
		if !identity.ValidUntil.After(time.Now()) {
			return Connection{}, false, ErrUnauthorized
		}
		return current, true, nil
	}
	if hit {
		return Connection{}, false, ErrIdempotency
	}
	if preparation.status == "prepared" {
		// Do not turn an unfinished login flow into an authenticated preparation.
		if preparation.login != nil {
			var confirmed bool
			e = tx.QueryRow(ctx, `SELECT status='completed' AND session_id=$2 FROM studio.business_browser_flows WHERE intent_id=$1 AND station_id=$3`, *preparation.login, identity.SessionID, n.store.station).Scan(&confirmed)
			if e != nil || !confirmed {
				return Connection{}, false, ErrForbidden
			}
		}
		if _, e = tx.Exec(ctx, `UPDATE studio.desktop_native_preparations SET status='authenticated',business_session_id=$2,subject_id=$3,mapping_id=$4,mapping_epoch=$5,user_revocation_version=$6,directory_revision=$7,revision=revision+1 WHERE preparation_id=$1`, id, identity.SessionID, identity.SubjectID, identity.MappingID, identity.MappingEpoch, identity.UserRevocationVersion, identity.DirectoryRevision); e != nil {
			return Connection{}, false, ErrUnavailable
		}
	} else if preparation.status != "authenticated" || !nativeIdentityMatches(preparation, identity) {
		return Connection{}, false, ErrForbidden
	}
	connectionID := uuid.Must(uuid.NewV7()).String()
	out, e := scan(tx.QueryRow(ctx, `INSERT INTO studio.desktop_connections(connection_id,station_id,organization_id,subject_id,device_id,host_product_id,scope_id,environment_ref,connection_mode,native_preparation_id,label)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,'native_mcp',$9,'WorkBuddy') ON CONFLICT DO NOTHING RETURNING `+columns, connectionID, n.store.station, p.OrganizationID, p.SubjectID, preparation.device, target.HostProductID, target.ScopeID, n.store.environment, id))
	if errors.Is(e, ErrNotFound) {
		return Connection{}, false, ErrExists
	}
	if e != nil {
		return Connection{}, false, e
	}
	if _, e = tx.Exec(ctx, `UPDATE studio.desktop_native_preparations SET status='consumed',consumed_by_key=$2,connection_id=$3,consumed_at=clock_timestamp(),revision=revision+1 WHERE preparation_id=$1`, id, key, connectionID); e != nil {
		return Connection{}, false, ErrUnavailable
	}
	if e = n.store.record(ctx, tx, p, key, hash, connectionID, "desktop-connection.native-create", out); e != nil {
		return Connection{}, false, e
	}
	if !identity.ValidUntil.After(time.Now()) || !target.ExpiresAt.After(time.Now()) {
		return Connection{}, false, ErrUnauthorized
	}
	if tx.Commit(ctx) != nil {
		return Connection{}, false, ErrUnavailable
	}
	return out, false, nil
}

// updateNativeLabel shares the original revision/idempotency transaction and
// never routes an empty release through the managed update SQL or authority.
func (s *Store) updateNativeLabel(ctx context.Context, tx pgx.Tx, p BrowserIdentity, key string, revision int64, c Connection, r UpdateRequest) (Connection, error) {
	if r.Label == nil || r.IntentID != nil || r.ReleaseID != nil || r.ManifestSHA256 != nil || !validLabel(*r.Label) {
		return Connection{}, ErrInvalid
	}
	hash := requestHash(struct {
		Action, ID string
		Revision   int64
		Request    UpdateRequest
	}{"patch", c.ConnectionID, revision, r})
	var ignored Connection
	_, hit, e := s.replay(ctx, tx, p, key, hash, &ignored)
	if e != nil {
		return Connection{}, e
	}
	if hit {
		return c, nil
	}
	if c.Revision != revision {
		return Connection{}, ErrRevision
	}
	out, e := scan(tx.QueryRow(ctx, `UPDATE studio.desktop_connections SET label=$2,revision=revision+1,updated_at=clock_timestamp() WHERE connection_id=$1 RETURNING `+columns, c.ConnectionID, *r.Label))
	if e != nil {
		return Connection{}, e
	}
	if e = s.record(ctx, tx, p, key, hash, c.ConnectionID, "desktop-connection.patch", out); e != nil {
		return Connection{}, e
	}
	if tx.Commit(ctx) != nil {
		return Connection{}, ErrUnavailable
	}
	return out, nil
}

func validDirectoryRevision(s string) bool {
	if len(s) < 1 || len(s) > 256 {
		return false
	}
	for _, b := range []byte(s) {
		if b < 33 || b > 126 {
			return false
		}
	}
	return true
}

func (s *Store) hasCreationAuthority() bool {
	return runtimePresent(s.intents) || (s.native != nil && s.native.store == s && runtimePresent(s.native.authority))
}
