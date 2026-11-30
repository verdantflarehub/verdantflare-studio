package desktopconnection

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// MaterialCheck reports received materials, never a trusted desktop verdict.
type MaterialCheck struct {
	Kind         string        `json:"kind"`
	Status       string        `json:"status"`
	Observations []Observation `json:"observations"`
}

type MaterialProjection struct {
	Connection
	Verification *Verification   `json:"verification"`
	Checks       []MaterialCheck `json:"checks"`
}

func latestVerification(ctx context.Context, q verificationQuerier, connectionID string) (Verification, error) {
	return scanVerification(q.QueryRow(ctx, "SELECT "+verificationColumns+` FROM studio.desktop_verifications WHERE connection_id=$1 ORDER BY created_at DESC,verification_id DESC LIMIT 1`, connectionID))
}

func materialProjection(c Connection, v *Verification, observations []Observation) (MaterialProjection, error) {
	out := MaterialProjection{Connection: c, Verification: v, Checks: make([]MaterialCheck, 4)}
	if len(observations) > 64 || (v == nil && len(observations) != 0) {
		return MaterialProjection{}, ErrUnavailable
	}
	status := "pending"
	if v != nil {
		if v.ConnectionID != c.ConnectionID {
			return MaterialProjection{}, ErrUnavailable
		}
		switch v.Status {
		case "pending", "collecting":
		case "expired", "invalidated":
			status = v.Status
		default:
			return MaterialProjection{}, ErrUnavailable
		}
	}
	for i, kind := range []string{"installed", "loaded", "connected", "capabilities_ready"} {
		out.Checks[i] = MaterialCheck{kind, status, []Observation{}}
	}
	for _, o := range observations {
		if !validObservation(o.ObservationRequest) || o.Source != "local_reported" || !reference.MatchString(o.AdapterVersion) || o.ReceivedAt.IsZero() {
			return MaterialProjection{}, ErrUnavailable
		}
		for i := range out.Checks {
			if out.Checks[i].Kind == o.Kind {
				out.Checks[i].Observations = append(out.Checks[i].Observations, o)
				if status == "pending" {
					out.Checks[i].Status = "reported_unverified"
				}
				break
			}
		}
	}
	return out, nil
}

func projectionObservations(ctx context.Context, tx pgx.Tx, verificationID string) ([]Observation, error) {
	rows, e := tx.Query(ctx, `SELECT observation_id::text,kind,evidence_ref,evidence_sha256,source,adapter_version,received_at FROM studio.desktop_observations WHERE verification_id=$1 ORDER BY received_at,observation_id LIMIT 65`, verificationID)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	out := []Observation{}
	for rows.Next() {
		var o Observation
		var ref []byte
		if e = rows.Scan(&o.ObservationID, &o.Kind, &ref, &o.EvidenceSHA256, &o.Source, &o.AdapterVersion, &o.ReceivedAt); e != nil || json.Unmarshal(ref, &o.EvidenceRef) != nil {
			return nil, ErrUnavailable
		}
		o.ReceivedAt = o.ReceivedAt.UTC()
		out = append(out, o)
	}
	if rows.Err() != nil || len(out) > 64 {
		return nil, ErrUnavailable
	}
	return out, nil
}

// Projection revalidates the latest batch against current authority outside
// the transaction. A pre-OAuth connection without a batch needs only the real
// browser identity, not a business MCP credential that has yet to be issued.
// Connection lock precedes batch lock, matching Start/AddLocalEvidence/PATCH.
func (s *VerificationStore) Projection(ctx context.Context, session, connectionID string) (MaterialProjection, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	p, e := s.store.identity(ctx, session)
	if e != nil {
		return MaterialProjection{}, e
	}
	if !validID(connectionID) {
		return MaterialProjection{}, ErrNotFound
	}
	before, e := s.connection(ctx, s.store.pool, p, connectionID, false)
	if e != nil {
		return MaterialProjection{}, e
	}
	_, e = latestVerification(ctx, s.store.pool, connectionID)
	if e != nil && !errors.Is(e, ErrNotFound) {
		return MaterialProjection{}, e
	}
	hasSnapshot := e == nil
	var snapshot VerificationSnapshot
	if hasSnapshot {
		var freshP BrowserIdentity
		var fresh Connection
		freshP, fresh, snapshot, e = s.current(ctx, session, connectionID)
		if e != nil {
			return MaterialProjection{}, e
		}
		if freshP != p || verificationContext(fresh) != verificationContext(before) {
			return MaterialProjection{}, ErrRevision
		}
	}
	tx, e := s.store.pool.Begin(ctx)
	if e != nil {
		return MaterialProjection{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	c, e := s.connection(ctx, tx, p, connectionID, true)
	if e != nil {
		return MaterialProjection{}, e
	}
	if verificationContext(c) != verificationContext(before) {
		return MaterialProjection{}, ErrRevision
	}
	out, e := s.projectionLocked(ctx, tx, p, c, snapshot, hasSnapshot)
	if e != nil {
		return MaterialProjection{}, e
	}
	if tx.Commit(ctx) != nil {
		return MaterialProjection{}, ErrUnavailable
	}
	return out, nil
}

// projectionLocked does not commit: list callers must commit all items and
// invalidation audits together, or roll them all back. The connection is locked.
func (s *VerificationStore) projectionLocked(ctx context.Context, tx pgx.Tx, p BrowserIdentity, c Connection, snapshot VerificationSnapshot, hasSnapshot bool) (MaterialProjection, error) {
	v, e := latestVerification(ctx, tx, c.ConnectionID)
	if errors.Is(e, ErrNotFound) {
		return materialProjection(c, nil, nil)
	}
	if e != nil {
		return MaterialProjection{}, e
	}
	if !hasSnapshot {
		// A first batch appeared after the pre-read. Retry with fresh authority;
		// do not silently omit it or make an external call under this lock.
		return MaterialProjection{}, ErrUnavailable
	}
	v, _, e = s.checkLocked(ctx, tx, p, c, snapshot, v.VerificationID)
	if e != nil {
		return MaterialProjection{}, e
	}
	observations, e := projectionObservations(ctx, tx, v.VerificationID)
	if e != nil {
		return MaterialProjection{}, e
	}
	return materialProjection(c, &v, observations)
}

type MaterialProjectionPage struct {
	Items      []MaterialProjection `json:"items"`
	NextCursor string               `json:"next_cursor"`
}

// ListProjections gathers current facts without holding any pool lease across
// authority calls, then atomically projects the page. Calling Projection in a
// loop would commit earlier invalidations even when a later item fails.
func (s *VerificationStore) ListProjections(ctx context.Context, session, cursor string, limit int) (MaterialProjectionPage, error) {
	return s.listProjectionModes(ctx, session, cursor, limit, false)
}
func (s *VerificationStore) ListAllProjections(ctx context.Context, session, cursor string, limit int) (MaterialProjectionPage, error) {
	return s.listProjectionModes(ctx, session, cursor, limit, true)
}
func (s *VerificationStore) listProjectionModes(ctx context.Context, session, cursor string, limit int, all bool) (MaterialProjectionPage, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	p, e := s.store.identity(ctx, session)
	if e != nil {
		return MaterialProjectionPage{}, e
	}
	page, e := s.store.listModes(ctx, p, cursor, limit, all)
	if e != nil {
		return MaterialProjectionPage{}, e
	}
	snapshots := make([]VerificationSnapshot, len(page.Items))
	hasSnapshot := make([]bool, len(page.Items))
	for i, c := range page.Items {
		_, e = latestVerification(ctx, s.store.pool, c.ConnectionID)
		if errors.Is(e, ErrNotFound) {
			continue
		}
		if e != nil {
			return MaterialProjectionPage{}, e
		}
		freshP, fresh, snapshot, e := s.current(ctx, session, c.ConnectionID)
		if e != nil {
			return MaterialProjectionPage{}, e
		}
		if freshP != p {
			return MaterialProjectionPage{}, ErrUnauthorized
		}
		if verificationContext(fresh) != verificationContext(c) {
			return MaterialProjectionPage{}, ErrRevision
		}
		snapshots[i], hasSnapshot[i] = snapshot, true
	}
	// Also recheck pre-OAuth and empty pages. A different identity must not be
	// able to inherit the previous identity's page or its bound next cursor.
	freshP, e := s.store.identity(ctx, session)
	if e != nil {
		return MaterialProjectionPage{}, e
	}
	if freshP != p {
		return MaterialProjectionPage{}, ErrUnauthorized
	}
	tx, e := s.store.pool.Begin(ctx)
	if e != nil {
		return MaterialProjectionPage{}, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	locked := make([]Connection, len(page.Items))
	// list orders by ID; lock every connection in that order before any batch.
	for i, before := range page.Items {
		c, e := s.connection(ctx, tx, p, before.ConnectionID, true)
		if e != nil {
			return MaterialProjectionPage{}, e
		}
		if verificationContext(c) != verificationContext(before) {
			return MaterialProjectionPage{}, ErrRevision
		}
		locked[i] = c
	}
	out := MaterialProjectionPage{Items: make([]MaterialProjection, 0, len(locked)), NextCursor: page.NextCursor}
	for i, c := range locked {
		item, e := s.projectionLocked(ctx, tx, p, c, snapshots[i], hasSnapshot[i])
		if e != nil {
			return MaterialProjectionPage{}, e
		}
		out.Items = append(out.Items, item)
	}
	if tx.Commit(ctx) != nil {
		return MaterialProjectionPage{}, ErrUnavailable
	}
	return out, nil
}
