// Package desktopconnection owns Studio's durable desktop connection facts.
// A connection is a target binding, never evidence of installation or consent.
package desktopconnection

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid      = errors.New("desktop connection request invalid")
	ErrUnauthorized = errors.New("business browser identity required")
	ErrForbidden    = errors.New("desktop connection forbidden")
	ErrUnavailable  = errors.New("desktop connection dependency unavailable")
	ErrNotFound     = errors.New("desktop connection not found")
	ErrExists       = errors.New("desktop connection target exists")
	ErrIdempotency  = errors.New("desktop connection idempotency conflict")
	ErrRevision     = errors.New("desktop connection revision mismatch")
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var reference = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
var dnsLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var numericHost = regexp.MustCompile(`^(?:[0-9]+|0[xX][0-9a-fA-F]*)$`)

func validID(s string) bool {
	id, e := uuid.Parse(s)
	return e == nil && id.Version() == 7 && id.String() == s
}
func validKey(s string) bool {
	id, e := uuid.Parse(s)
	return e == nil && (id.Version() == 4 || id.Version() == 7) && id.String() == s
}
func validDigest(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == s
}
func validOrigin(s string) bool {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || s != "https://"+u.Host || strings.ContainsAny(s, "\\% \t\r\n?#") {
		return false
	}
	host := u.Hostname()
	labels := strings.Split(host, ".")
	if len(host) > 253 || net.ParseIP(host) != nil || numericHost.MatchString(labels[len(labels)-1]) {
		return false
	}
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	authority := host
	if p := u.Port(); p != "" {
		n, e := strconv.Atoi(p)
		if e != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p || p == "443" {
			return false
		}
		authority += ":" + p
	}
	return u.Host == authority
}

// BrowserIdentity is the result of a real Core business_browser lookup. The
// dependency must recheck session, provider, membership and mapping each call.
// Administrator sessions, business_mcp and probes must be refused by it.
type BrowserIdentity struct {
	StationID, OrganizationID, SubjectID, Kind string
}
type BrowserAuthority interface {
	ResolveBrowser(context.Context, string) (BrowserIdentity, error)
}

// IntentAuthority checks the current signed release, withdrawal state, target
// environment, owner and expiry. It cannot create permissions or identities.
type IntentAuthority interface {
	CheckIntent(context.Context, BrowserIdentity, CreateRequest) error
}
type CreateRequest struct {
	IntentID       string `json:"intent_id"`
	DeviceID       string `json:"device_id"`
	HostProductID  string `json:"host_product_id"`
	ScopeID        string `json:"scope_id"`
	EnvironmentRef string `json:"environment_ref"`
	ReleaseID      string `json:"release_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
	Label          string `json:"label"`
}
type Connection struct {
	// Internal strings preserve managed consumers. Native public v2 projections
	// encode absent release fields as JSON null; v1 never exposes native rows.
	ConnectionMode      string     `json:"-"`
	NativePreparationID *string    `json:"-"`
	ConnectionID        string     `json:"connection_id"`
	StationID           string     `json:"station_id"`
	OrganizationID      string     `json:"organization_id"`
	OwnerUserID         string     `json:"owner_user_id"`
	DeviceID            string     `json:"device_id"`
	HostProductID       string     `json:"host_product_id"`
	ScopeID             string     `json:"scope_id"`
	EnvironmentRef      string     `json:"environment_ref"`
	IntentID            string     `json:"intent_id"`
	ReleaseID           string     `json:"release_id"`
	ManifestSHA256      string     `json:"manifest_sha256"`
	ConfigSHA256        *string    `json:"config_sha256"`
	Label               string     `json:"label"`
	Revision            int64      `json:"revision"`
	AuthorizationEpoch  int64      `json:"authorization_epoch"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
	DeletedAt           *time.Time `json:"deleted_at"`
}
type Context struct {
	ConnectionID       string `json:"connection_id"`
	StationID          string `json:"station_id"`
	OrganizationID     string `json:"organization_id"`
	OwnerUserID        string `json:"owner_user_id"`
	DeviceID           string `json:"device_id"`
	HostProductID      string `json:"host_product_id"`
	ScopeID            string `json:"scope_id"`
	Status             string `json:"status"`
	Revision           int64  `json:"connection_revision"`
	AuthorizationEpoch int64  `json:"authorization_epoch"`
	Resource           string `json:"resource"`
}
type Revocation struct {
	OperationID        string `json:"revocation_operation_id"`
	Status             string `json:"status"`
	ConnectionID       string `json:"connection_id"`
	Revision           int64  `json:"revision"`
	AuthorizationEpoch int64  `json:"authorization_epoch"`
}
type Store struct {
	pool                         *pgxpool.Pool
	station, origin, environment string
	browser                      BrowserAuthority
	intents                      IntentAuthority
	native                       *NativeConnections
}

// Nil adapters disable public operations. They never install a test identity or
// administrator fallback. Internal context remains a service-only DB read.
func New(pool *pgxpool.Pool, station, origin, environment string, browser BrowserAuthority, intents IntentAuthority) (*Store, error) {
	if pool == nil || !validID(station) || !validOrigin(origin) || !reference.MatchString(environment) {
		return nil, ErrInvalid
	}
	return &Store{pool: pool, station: station, origin: origin, environment: environment, browser: browser, intents: intents}, nil
}
func (s *Store) StationID() string      { return s.station }
func (s *Store) EnvironmentRef() string { return s.environment }
func (s *Store) identity(ctx context.Context, session string) (BrowserIdentity, error) {
	if s.browser == nil {
		return BrowserIdentity{}, ErrUnavailable
	}
	if len(session) == 0 || len(session) > 4096 {
		return BrowserIdentity{}, ErrUnauthorized
	}
	p, e := s.browser.ResolveBrowser(ctx, session)
	if e != nil {
		if errors.Is(e, ErrUnauthorized) || errors.Is(e, ErrForbidden) {
			return BrowserIdentity{}, ErrUnauthorized
		}
		return BrowserIdentity{}, ErrUnavailable
	}
	if p.Kind != "business_browser" || p.StationID != s.station || !validID(p.OrganizationID) || !validID(p.SubjectID) {
		return BrowserIdentity{}, ErrUnauthorized
	}
	return p, nil
}
func validCreate(r CreateRequest) bool {
	if !validID(r.IntentID) || !identifier.MatchString(r.DeviceID) || !identifier.MatchString(r.ScopeID) || !reference.MatchString(r.EnvironmentRef) || !reference.MatchString(r.ReleaseID) || !validDigest(r.ManifestSHA256) || !validLabel(r.Label) {
		return false
	}
	switch r.HostProductID {
	case "codex", "claude", "antigravity", "workbuddy", "deepseek":
		return true
	}
	return false
}
func validLabel(label string) bool {
	if len(label) > 128 || !utf8.ValidString(label) {
		return false
	}
	for _, c := range label {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}

const columns = `connection_id::text,station_id::text,organization_id::text,subject_id::text,device_id,host_product_id,scope_id,environment_ref,COALESCE(intent_id::text,''),COALESCE(release_id,''),COALESCE(manifest_sha256,''),config_sha256,label,revision,authorization_epoch,created_at,updated_at,deleted_at,connection_mode,native_preparation_id::text`

func scan(row pgx.Row) (Connection, error) {
	var c Connection
	e := row.Scan(&c.ConnectionID, &c.StationID, &c.OrganizationID, &c.OwnerUserID, &c.DeviceID, &c.HostProductID, &c.ScopeID, &c.EnvironmentRef, &c.IntentID, &c.ReleaseID, &c.ManifestSHA256, &c.ConfigSHA256, &c.Label, &c.Revision, &c.AuthorizationEpoch, &c.CreatedAt, &c.UpdatedAt, &c.DeletedAt, &c.ConnectionMode, &c.NativePreparationID)
	if errors.Is(e, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	if e != nil {
		return c, ErrUnavailable
	}
	return c, nil
}
func requestHash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func (s *Store) lock(ctx context.Context, tx pgx.Tx, p BrowserIdentity, key string) error {
	_, e := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,5))", s.station+":"+p.OrganizationID+":"+p.SubjectID+":"+s.environment+":"+key)
	if e != nil {
		return ErrUnavailable
	}
	return nil
}
func (s *Store) replay(ctx context.Context, tx pgx.Tx, p BrowserIdentity, key, hash string, out any) (string, bool, error) {
	var oldHash, id string
	var data []byte
	var current bool
	e := tx.QueryRow(ctx, `SELECT request_sha256,connection_id::text,response,expires_at>clock_timestamp()
 FROM studio.desktop_idempotency WHERE station_id=$1 AND organization_id=$2 AND subject_id=$3 AND environment_ref=$4 AND idempotency_key=$5`, s.station, p.OrganizationID, p.SubjectID, s.environment, key).Scan(&oldHash, &id, &data, &current)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", false, nil
	}
	if e != nil {
		return "", false, ErrUnavailable
	}
	// Expired keys never authorize a second execution while their old record is
	// present. Cleanup and target uniqueness independently prevent resurrection.
	if oldHash != hash || !current {
		return "", false, ErrIdempotency
	}
	if json.Unmarshal(data, out) != nil {
		return "", false, ErrUnavailable
	}
	return id, true, nil
}
func (s *Store) record(ctx context.Context, tx pgx.Tx, p BrowserIdentity, key, hash, id, action string, response any) error {
	b, e := json.Marshal(response)
	if e != nil {
		return ErrUnavailable
	}
	if _, e = tx.Exec(ctx, `INSERT INTO studio.desktop_idempotency(station_id,organization_id,subject_id,environment_ref,idempotency_key,request_sha256,connection_id,response) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, s.station, p.OrganizationID, p.SubjectID, s.environment, key, hash, id, b); e != nil {
		return ErrUnavailable
	}
	if _, e = tx.Exec(ctx, `INSERT INTO studio.studio_events(event_id,organization_id,subject_id,request_id,action,resource_id) VALUES($1,$2,$3,$4,$5,$6)`, uuid.Must(uuid.NewV7()).String(), p.OrganizationID, p.SubjectID, uuid.Must(uuid.NewV7()).String(), action, id); e != nil {
		return ErrUnavailable
	}
	return nil
}
func (s *Store) Create(ctx context.Context, session, key string, r CreateRequest) (Connection, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p, e := s.identity(ctx, session)
	if e != nil {
		return Connection{}, e
	}
	if !validKey(key) || !validCreate(r) || r.EnvironmentRef != s.environment {
		return Connection{}, ErrInvalid
	}
	if s.intents == nil {
		return Connection{}, ErrUnavailable
	}
	if e = s.intents.CheckIntent(ctx, p, r); e != nil {
		if errors.Is(e, ErrForbidden) {
			return Connection{}, ErrForbidden
		}
		return Connection{}, ErrUnavailable
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return Connection{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	if e = s.lock(ctx, tx, p, key); e != nil {
		return Connection{}, e
	}
	hash := requestHash(struct {
		Action  string
		Request CreateRequest
	}{"create", r})
	var out Connection
	id, hit, e := s.replay(ctx, tx, p, key, hash, &out)
	if e != nil {
		return out, e
	}
	if hit {
		current, e := scan(tx.QueryRow(ctx, "SELECT "+columns+" FROM studio.desktop_connections WHERE connection_id=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4 AND environment_ref=$5 FOR SHARE", id, s.station, p.OrganizationID, p.SubjectID, s.environment))
		if e != nil {
			return Connection{}, e
		}
		if current.DeletedAt != nil {
			return Connection{}, ErrNotFound
		}
		out.ConnectionMode = current.ConnectionMode
		return out, nil
	}
	id = uuid.Must(uuid.NewV7()).String()
	out, e = scan(tx.QueryRow(ctx, `INSERT INTO studio.desktop_connections(connection_id,station_id,organization_id,subject_id,device_id,host_product_id,scope_id,environment_ref,intent_id,release_id,manifest_sha256,label)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) ON CONFLICT DO NOTHING RETURNING `+columns, id, s.station, p.OrganizationID, p.SubjectID, r.DeviceID, r.HostProductID, r.ScopeID, s.environment, r.IntentID, r.ReleaseID, r.ManifestSHA256, r.Label))
	if errors.Is(e, ErrNotFound) {
		return Connection{}, ErrExists
	}
	if e != nil {
		return Connection{}, e
	}
	if e = s.record(ctx, tx, p, key, hash, id, "desktop-connection.create", out); e != nil {
		return Connection{}, e
	}
	if tx.Commit(ctx) != nil {
		return Connection{}, ErrUnavailable
	}
	return out, nil
}
func (s *Store) Get(ctx context.Context, session, id string) (Connection, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p, e := s.identity(ctx, session)
	if e != nil {
		return Connection{}, e
	}
	if !validID(id) {
		return Connection{}, ErrNotFound
	}
	return scan(s.pool.QueryRow(ctx, "SELECT "+columns+" FROM studio.desktop_connections WHERE connection_id=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4 AND environment_ref=$5 AND deleted_at IS NULL", id, s.station, p.OrganizationID, p.SubjectID, s.environment))
}
func (s *Store) Delete(ctx context.Context, session, key, id string, revision int64) (Revocation, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p, e := s.identity(ctx, session)
	if e != nil {
		return Revocation{}, e
	}
	if !validKey(key) || !validID(id) || revision < 1 {
		return Revocation{}, ErrInvalid
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return Revocation{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	if e = s.lock(ctx, tx, p, key); e != nil {
		return Revocation{}, e
	}
	hash := requestHash(struct {
		Action, ID string
		Revision   int64
	}{"delete", id, revision})
	var out Revocation
	_, hit, e := s.replay(ctx, tx, p, key, hash, &out)
	if e != nil {
		return out, e
	}
	if hit {
		return out, nil
	}
	c, e := scan(tx.QueryRow(ctx, "SELECT "+columns+" FROM studio.desktop_connections WHERE connection_id=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4 AND environment_ref=$5 FOR UPDATE", id, s.station, p.OrganizationID, p.SubjectID, s.environment))
	if e != nil {
		return out, e
	}
	if c.DeletedAt != nil {
		return out, ErrNotFound
	}
	if c.Revision != revision {
		return out, ErrRevision
	}
	if c.Revision == math.MaxInt64 || c.AuthorizationEpoch == math.MaxInt64 {
		return out, ErrUnavailable
	}
	out = Revocation{uuid.Must(uuid.NewV7()).String(), "pending", id, c.Revision + 1, c.AuthorizationEpoch + 1}
	if _, e = tx.Exec(ctx, `UPDATE studio.desktop_connections SET deleted_at=clock_timestamp(),updated_at=clock_timestamp(),revision=$2,authorization_epoch=$3 WHERE connection_id=$1`, id, out.Revision, out.AuthorizationEpoch); e != nil {
		return Revocation{}, ErrUnavailable
	}
	if _, e = tx.Exec(ctx, `INSERT INTO studio.desktop_credential_outbox(operation_id,station_id,organization_id,subject_id,connection_id,connection_revision,authorization_epoch) VALUES($1,$2,$3,$4,$5,$6,$7)`, out.OperationID, s.station, p.OrganizationID, p.SubjectID, id, out.Revision, out.AuthorizationEpoch); e != nil {
		return Revocation{}, ErrUnavailable
	}
	if e = s.record(ctx, tx, p, key, hash, id, "desktop-connection.delete", out); e != nil {
		return Revocation{}, e
	}
	if tx.Commit(ctx) != nil {
		return Revocation{}, ErrUnavailable
	}
	return out, nil
}

// CurrentContext is used exclusively behind route-scoped Core service auth.
// It reads the local primary, never Core introspection or a cached Principal.
func (s *Store) CurrentContext(ctx context.Context, id string) (Context, error) {
	if !validID(id) {
		return Context{}, ErrForbidden
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	c, e := scan(s.pool.QueryRow(ctx, "SELECT "+columns+" FROM studio.desktop_connections WHERE connection_id=$1 AND station_id=$2 AND environment_ref=$3", id, s.station, s.environment))
	if errors.Is(e, ErrNotFound) {
		return Context{}, ErrForbidden
	}
	if e != nil {
		return Context{}, e
	}
	status := "active"
	if c.DeletedAt != nil {
		status = "deleted"
	}
	return Context{c.ConnectionID, c.StationID, c.OrganizationID, c.OwnerUserID, c.DeviceID, c.HostProductID, c.ScopeID, status, c.Revision, c.AuthorizationEpoch, s.origin + "/mcp/desktop/" + c.ConnectionID}, nil
}
