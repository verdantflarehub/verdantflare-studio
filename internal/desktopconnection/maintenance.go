package desktopconnection

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type ConnectionPage struct {
	Items      []Connection `json:"items"`
	NextCursor string       `json:"next_cursor"`
}

func (s *Store) cursorBinding(p BrowserIdentity) string {
	return requestHash(struct{ Station, Organization, Subject, Environment string }{s.station, p.OrganizationID, p.SubjectID, s.environment})
}
func (s *Store) decodeCursor(raw string, p BrowserIdentity) (string, error) {
	if raw == "" {
		return "", nil
	}
	if len(raw) > 512 {
		return "", ErrInvalid
	}
	b, e := base64.RawURLEncoding.DecodeString(raw)
	if e != nil || base64.RawURLEncoding.EncodeToString(b) != raw {
		return "", ErrInvalid
	}
	var c struct {
		Last    string `json:"last"`
		Binding string `json:"binding"`
	}
	if strictjson.Decode(bytes.NewReader(b), 512, &c) != nil || !validID(c.Last) || c.Binding != s.cursorBinding(p) {
		return "", ErrInvalid
	}
	return c.Last, nil
}
func (s *Store) encodeCursor(last string, p BrowserIdentity) string {
	// This is a pagination binding, not a MAC or an authorization token. Every
	// query still authenticates and constrains its own tenant/owner/environment.
	raw := `{"last":"` + last + `","binding":"` + s.cursorBinding(p) + `"}`
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}
func (s *Store) List(ctx context.Context, session, cursor string, limit int) (ConnectionPage, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p, e := s.identity(ctx, session)
	if e != nil {
		return ConnectionPage{}, e
	}
	return s.list(ctx, p, cursor, limit)
}

// list consumes an already authenticated identity; rows are always closed before
// returning, including the limit+1 lookahead, so callers can safely call authority.
func (s *Store) list(ctx context.Context, p BrowserIdentity, cursor string, limit int) (ConnectionPage, error) {
	return s.listModes(ctx, p, cursor, limit, false)
}

// v2 cursors cannot be reused on v1 (or vice versa). Filtering happens before
// pagination, so a native row cannot consume a legacy page's lookahead.
func (s *Store) ListAll(ctx context.Context, session, cursor string, limit int) (ConnectionPage, error) {
	p, e := s.identity(ctx, session)
	if e != nil {
		return ConnectionPage{}, e
	}
	return s.listModes(ctx, p, cursor, limit, true)
}
func (s *Store) listModes(ctx context.Context, p BrowserIdentity, cursor string, limit int, all bool) (ConnectionPage, error) {
	if all && cursor != "" {
		if !strings.HasPrefix(cursor, "v2.") {
			return ConnectionPage{}, ErrInvalid
		}
		cursor = strings.TrimPrefix(cursor, "v2.")
	}
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return ConnectionPage{}, ErrInvalid
	}
	last, e := s.decodeCursor(cursor, p)
	if e != nil {
		return ConnectionPage{}, e
	}
	// NULL has a fixed inferred UUID type and avoids parsing a fake sentinel ID.
	var after any
	if last != "" {
		after = last
	}
	rows, e := s.pool.Query(ctx, "SELECT "+columns+` FROM studio.desktop_connections
 WHERE station_id=$1 AND organization_id=$2 AND subject_id=$3 AND environment_ref=$4
 AND deleted_at IS NULL AND ($5::uuid IS NULL OR connection_id>$5::uuid)
 AND ($7 OR connection_mode='managed_install')
 ORDER BY connection_id LIMIT $6`, s.station, p.OrganizationID, p.SubjectID, s.environment, after, limit+1, all)
	if e != nil {
		return ConnectionPage{}, ErrUnavailable
	}
	defer rows.Close()
	out := ConnectionPage{Items: make([]Connection, 0, limit)}
	for rows.Next() {
		c, e := scan(rows)
		if e != nil {
			return ConnectionPage{}, e
		}
		if len(out.Items) == limit {
			out.NextCursor = s.encodeCursor(out.Items[limit-1].ConnectionID, p)
			if all {
				out.NextCursor = "v2." + out.NextCursor
			}
			break
		}
		out.Items = append(out.Items, c)
	}
	if rows.Err() != nil {
		return ConnectionPage{}, ErrUnavailable
	}
	return out, nil
}

type UpdateRequest struct {
	Label          *string `json:"label,omitempty"`
	IntentID       *string `json:"intent_id,omitempty"`
	ReleaseID      *string `json:"release_id,omitempty"`
	ManifestSHA256 *string `json:"manifest_sha256,omitempty"`
}

func mergeUpdate(c Connection, r UpdateRequest) (CreateRequest, bool) {
	version := r.IntentID != nil || r.ReleaseID != nil || r.ManifestSHA256 != nil
	if r.Label == nil && !version {
		return CreateRequest{}, false
	}
	if version && (r.IntentID == nil || r.ReleaseID == nil || r.ManifestSHA256 == nil) {
		return CreateRequest{}, false
	}
	next := CreateRequest{c.IntentID, c.DeviceID, c.HostProductID, c.ScopeID, c.EnvironmentRef, c.ReleaseID, c.ManifestSHA256, c.Label}
	if r.Label != nil {
		next.Label = *r.Label
	}
	if version {
		next.IntentID = *r.IntentID
		next.ReleaseID = *r.ReleaseID
		next.ManifestSHA256 = *r.ManifestSHA256
	}
	return next, validCreate(next)
}

func (s *Store) Update(ctx context.Context, session, key, id string, revision int64, r UpdateRequest) (Connection, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p, e := s.identity(ctx, session)
	if e != nil {
		return Connection{}, e
	}
	if !validKey(key) || !validID(id) || revision < 1 {
		return Connection{}, ErrInvalid
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return Connection{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	if e = s.lock(ctx, tx, p, key); e != nil {
		return Connection{}, e
	}
	c, e := scan(tx.QueryRow(ctx, "SELECT "+columns+` FROM studio.desktop_connections
 WHERE connection_id=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4 AND environment_ref=$5 FOR UPDATE`, id, s.station, p.OrganizationID, p.SubjectID, s.environment))
	if e != nil {
		return Connection{}, e
	}
	if c.DeletedAt != nil {
		return Connection{}, ErrNotFound
	}
	if c.ConnectionMode == NativeMCP {
		return s.updateNativeLabel(ctx, tx, p, key, revision, c, r)
	}
	if s.intents == nil {
		return Connection{}, ErrUnavailable
	}
	next, ok := mergeUpdate(c, r)
	if !ok {
		return Connection{}, ErrInvalid
	}
	// IntentAuthority uses the request deadline; it must not call back into this
	// connection transaction. Both normal writes and idempotent replays recheck.
	if e = s.intents.CheckIntent(ctx, p, next); e != nil {
		if errors.Is(e, ErrForbidden) {
			return Connection{}, ErrForbidden
		}
		return Connection{}, ErrUnavailable
	}
	hash := requestHash(struct {
		Action, ID string
		Revision   int64
		Request    UpdateRequest
	}{"patch", id, revision, r})
	var out Connection
	_, hit, e := s.replay(ctx, tx, p, key, hash, &out)
	if e != nil {
		return Connection{}, e
	}
	if hit {
		out.ConnectionMode = c.ConnectionMode
		return out, nil
	}
	if c.Revision != revision {
		return Connection{}, ErrRevision
	}
	if c.Revision == math.MaxInt64 {
		return Connection{}, ErrUnavailable
	}
	changed := c.IntentID != next.IntentID || c.ReleaseID != next.ReleaseID || c.ManifestSHA256 != next.ManifestSHA256
	var config *string = c.ConfigSHA256
	if changed {
		config = nil
	}
	out, e = scan(tx.QueryRow(ctx, `UPDATE studio.desktop_connections SET intent_id=$2,release_id=$3,
 manifest_sha256=$4,label=$5,config_sha256=$6,revision=revision+1,updated_at=clock_timestamp()
 WHERE connection_id=$1 RETURNING `+columns, id, next.IntentID, next.ReleaseID, next.ManifestSHA256, next.Label, config))
	if e != nil {
		return Connection{}, e
	}
	if e = s.record(ctx, tx, p, key, hash, id, "desktop-connection.patch", out); e != nil {
		return Connection{}, e
	}
	if tx.Commit(ctx) != nil {
		return Connection{}, ErrUnavailable
	}
	return out, nil
}

type RevocationState struct {
	OperationID string     `json:"revocation_operation_id"`
	Status      string     `json:"status"`
	CheckedAt   *time.Time `json:"checked_at"`
}

func (s *Store) GetRevocation(ctx context.Context, session, operation string) (RevocationState, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p, e := s.identity(ctx, session)
	if e != nil {
		return RevocationState{}, e
	}
	if !validID(operation) {
		return RevocationState{}, ErrNotFound
	}
	var out RevocationState
	e = s.pool.QueryRow(ctx, `SELECT o.operation_id::text,o.status,o.checked_at FROM studio.desktop_credential_outbox o
 JOIN studio.desktop_connections c ON c.connection_id=o.connection_id
 AND c.station_id=o.station_id AND c.organization_id=o.organization_id AND c.subject_id=o.subject_id
 WHERE o.operation_id=$1 AND o.station_id=$2 AND o.organization_id=$3 AND o.subject_id=$4 AND c.environment_ref=$5`, operation, s.station, p.OrganizationID, p.SubjectID, s.environment).Scan(&out.OperationID, &out.Status, &out.CheckedAt)
	if errors.Is(e, pgx.ErrNoRows) {
		return RevocationState{}, ErrNotFound
	}
	if e != nil {
		return RevocationState{}, ErrUnavailable
	}
	return out, nil
}
