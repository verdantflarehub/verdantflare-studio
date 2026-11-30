package desktopconnection

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// PublicOrigin is controlled Store configuration, never an incoming Host or
// forwarded header. Public adapters must match it before accepting requests.
func (s *Store) PublicOrigin() string { return s.origin }

// ExistingTarget returns only a currently authenticated owner's active target
// reference after a uniqueness conflict; request fields never select identity.
func (s *Store) ExistingTarget(ctx context.Context, session string, r CreateRequest) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p, e := s.identity(ctx, session)
	if e != nil {
		return "", e
	}
	if !validCreate(r) || r.EnvironmentRef != s.environment {
		return "", ErrInvalid
	}
	var id string
	e = s.pool.QueryRow(ctx, `SELECT connection_id::text FROM studio.desktop_connections WHERE station_id=$1 AND organization_id=$2 AND subject_id=$3 AND device_id=$4 AND host_product_id=$5 AND scope_id=$6 AND environment_ref=$7 AND deleted_at IS NULL`, s.station, p.OrganizationID, p.SubjectID, r.DeviceID, r.HostProductID, r.ScopeID, s.environment).Scan(&id)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if e != nil {
		return "", ErrUnavailable
	}
	return id, nil
}

// OwnedConnectionMode includes deleted rows solely for version negotiation on
// idempotent deletion/revocation reads. It never reveals another owner's row.
func (s *Store) OwnedConnectionMode(ctx context.Context, session, id string, revocation bool) (string, error) {
	p, e := s.identity(ctx, session)
	if e != nil {
		return "", e
	}
	if !validID(id) {
		return "", ErrNotFound
	}
	var mode string
	query := `SELECT connection_mode FROM studio.desktop_connections WHERE connection_id=$1 AND station_id=$2 AND organization_id=$3 AND subject_id=$4 AND environment_ref=$5`
	if revocation {
		query = `SELECT c.connection_mode FROM studio.desktop_connections c JOIN studio.desktop_credential_outbox o ON o.connection_id=c.connection_id WHERE o.operation_id=$1 AND c.station_id=$2 AND c.organization_id=$3 AND c.subject_id=$4 AND c.environment_ref=$5`
	}
	e = s.pool.QueryRow(ctx, query, id, s.station, p.OrganizationID, p.SubjectID, s.environment).Scan(&mode)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if e != nil {
		return "", ErrUnavailable
	}
	return mode, nil
}
