package desktopoauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// CSRFProof is independent of the flow state and business credential. The
// binding comes only from its HttpOnly cookie, proof from the same-origin page.
type BrowserCSRFProof struct {
	ID      string `json:"csrf_id"`
	Binding string `json:"-"`
	Proof   string `json:"csrf_token"`
}
type BrowserCSRFIssue struct {
	BrowserCSRFProof
	ExpiresAt time.Time `json:"expires_at"`
}

func validBrowserCSRFProof(in BrowserCSRFProof) bool {
	return browserID(in.ID) && browserSecret(in.Binding) && browserSecret(in.Proof) && in.Binding != in.Proof
}

func (s *BrowserFlowService) IssueCSRF(ctx context.Context) (BrowserCSRFIssue, error) {
	var empty BrowserCSRFIssue
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	id, e := flowID()
	if e != nil {
		return empty, e
	}
	binding, proof, e := NewBrowserFlowSecrets()
	if e != nil {
		return empty, e
	}
	bh, ph := sha256.Sum256([]byte(binding)), sha256.Sum256([]byte(proof))
	var expires time.Time
	e = s.pool.QueryRow(ctx, `WITH stamp AS (SELECT clock_timestamp() AS now)
 INSERT INTO studio.business_browser_csrf(csrf_id,station_id,browser_hash,proof_hash,created_at,expires_at)
 SELECT $1,$2,$3,$4,now,now+interval '5 minutes' FROM stamp RETURNING expires_at`, id, s.station, bh[:], ph[:]).Scan(&expires)
	if e != nil {
		return empty, ErrUnavailable
	}
	return BrowserCSRFIssue{BrowserCSRFProof{id, binding, proof}, expires.UTC()}, nil
}

func (s *BrowserFlowService) csrf(ctx context.Context, q browserFlowQuery, in BrowserCSRFProof, locked bool) ([]byte, *string, error) {
	if !validBrowserCSRFProof(in) {
		return nil, nil, ErrBrowserDenied
	}
	suffix := ""
	if locked {
		suffix = " FOR UPDATE"
	}
	var bh, ph []byte
	var used *string
	e := q.QueryRow(ctx, `SELECT browser_hash,proof_hash,consumed_by::text FROM studio.business_browser_csrf
 WHERE csrf_id=$1 AND station_id=$2 AND expires_at>clock_timestamp()`+suffix, in.ID, s.station).Scan(&bh, &ph, &used)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, nil, ErrBrowserDenied
	}
	if e != nil {
		return nil, nil, ErrUnavailable
	}
	wantBinding, wantProof := sha256.Sum256([]byte(in.Binding)), sha256.Sum256([]byte(in.Proof))
	if subtle.ConstantTimeCompare(bh, wantBinding[:]) != 1 || subtle.ConstantTimeCompare(ph, wantProof[:]) != 1 {
		return nil, nil, ErrBrowserDenied
	}
	return ph, used, nil
}

// CheckCSRF is a fresh durable check on every mutation; consumed preparations
// may still protect subsequent actions until the fixed original expiry.
func (s *BrowserFlowService) CheckCSRF(ctx context.Context, in BrowserCSRFProof) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	digest, _, e := s.csrf(ctx, s.pool, in, false)
	return digest, e
}

// PrepareWithCSRF creates the original flow and consumes its bootstrap in ONE
// transaction. A response loss cannot create an upstream orphan: no I/O to Core
// occurs here. A second preparation using the same bootstrap always fails.
// The controller must resolve target fields from trusted business state first.
func (s *BrowserFlowService) PrepareWithCSRF(ctx context.Context, proof BrowserCSRFProof, in BrowserFlowStart) (BrowserFlowInfo, error) {
	return s.prepareWithCSRF(ctx, proof, in, "")
}

func (s *BrowserFlowService) prepareWithCSRF(ctx context.Context, proof BrowserCSRFProof, in BrowserFlowStart, target string) (BrowserFlowInfo, error) {
	return s.prepareWithCSRFBinding(ctx, proof, in, target, nil)
}
func (s *BrowserFlowService) prepareWithCSRFBinding(ctx context.Context, proof BrowserCSRFProof, in BrowserFlowStart, target string, bind func(context.Context, pgx.Tx) error) (BrowserFlowInfo, error) {
	var empty BrowserFlowInfo
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	_, used, e := s.csrf(ctx, tx, proof, true)
	if e != nil {
		return empty, e
	}
	if used != nil {
		return empty, ErrBrowserDenied
	}
	out, e := s.prepareInTransaction(ctx, tx, in)
	if e != nil {
		return empty, e
	}
	if target != "" {
		if !browserOpaque(target, 256) {
			return empty, ErrBrowserDenied
		}
		if _, e = tx.Exec(ctx, `INSERT INTO studio.business_browser_flow_targets(intent_id,station_id,target_ref) VALUES($1,$2,$3)`, in.IntentID, s.station, target); e != nil {
			return empty, ErrUnavailable
		}
	}
	if bind != nil {
		if e = bind(ctx, tx); e != nil {
			return empty, e
		}
	}
	tag, e := tx.Exec(ctx, `UPDATE studio.business_browser_csrf SET consumed_by=$3,consumed_at=clock_timestamp()
 WHERE csrf_id=$1 AND station_id=$2 AND consumed_by IS NULL AND expires_at>clock_timestamp()`, proof.ID, s.station, in.IntentID)
	if e != nil {
		return empty, ErrUnavailable
	}
	if tag.RowsAffected() != 1 {
		return empty, ErrBrowserDenied
	}
	if tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	return out, nil
}
