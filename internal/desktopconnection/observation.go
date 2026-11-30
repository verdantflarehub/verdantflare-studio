package desktopconnection

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

func validObservation(r ObservationRequest) bool {
	if !validID(r.ObservationID) || !validID(r.EvidenceRef.StoreID) || !validID(r.EvidenceRef.ArtifactID) || !validID(r.EvidenceRef.VersionID) || !validDigest(r.EvidenceSHA256) {
		return false
	}
	switch r.Kind {
	case "installed", "loaded", "connected", "capabilities_ready":
		return true
	}
	return false
}

func readObservation(ctx context.Context, tx pgx.Tx, verification string, r ObservationRequest) (Observation, bool, error) {
	var o Observation
	var ref []byte
	var hash string
	e := tx.QueryRow(ctx, `SELECT observation_id::text,kind,evidence_ref,evidence_sha256,source,adapter_version,received_at,request_sha256
 FROM studio.desktop_observations WHERE verification_id=$1 AND observation_id=$2`, verification, r.ObservationID).Scan(&o.ObservationID, &o.Kind, &ref, &o.EvidenceSHA256, &o.Source, &o.AdapterVersion, &o.ReceivedAt, &hash)
	if errors.Is(e, pgx.ErrNoRows) {
		return o, false, nil
	}
	if e != nil || json.Unmarshal(ref, &o.EvidenceRef) != nil {
		return o, false, ErrUnavailable
	}
	if hash != requestHash(r) {
		return Observation{}, true, ErrIdempotency
	}
	o.ReceivedAt = o.ReceivedAt.UTC()
	return o, true, nil
}

// observationBatch locks connection before batch, matching PATCH invalidation.
// It commits stale transitions before returning and never retains a pool lease
// during a material read. Identity was freshly resolved by current().
func (s *VerificationStore) observationBatch(ctx context.Context, p BrowserIdentity, before Connection, snapshot VerificationSnapshot, id string) (pgx.Tx, Verification, error) {
	tx, e := s.store.pool.Begin(ctx)
	if e != nil {
		return nil, Verification{}, ErrUnavailable
	}
	c, e := s.connection(ctx, tx, p, before.ConnectionID, true)
	if e != nil {
		tx.Rollback(context.Background())
		return nil, Verification{}, e
	}
	if verificationContext(c) != verificationContext(before) {
		tx.Rollback(context.Background())
		return nil, Verification{}, ErrRevision
	}
	v, stale, e := s.checkLocked(ctx, tx, p, c, snapshot, id)
	if e != nil {
		tx.Rollback(context.Background())
		return nil, Verification{}, e
	}
	if stale {
		if tx.Commit(ctx) != nil {
			return nil, Verification{}, ErrUnavailable
		}
		return nil, v, ErrVerificationStale
	}
	return tx, v, nil
}

func (s *VerificationStore) AddLocalEvidence(ctx context.Context, session, connectionID, verificationID string, r ObservationRequest) (Observation, Verification, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if !validID(verificationID) || !validObservation(r) {
		return Observation{}, Verification{}, ErrInvalid
	}
	p, before, snapshot, e := s.current(ctx, session, connectionID)
	if e != nil {
		return Observation{}, Verification{}, e
	}
	if s.reader == nil {
		return Observation{}, Verification{}, ErrUnavailable
	}
	tx, v, e := s.observationBatch(ctx, p, before, snapshot, verificationID)
	if e != nil {
		return Observation{}, v, e
	}
	old, hit, e := readObservation(ctx, tx, verificationID, r)
	if e != nil {
		tx.Rollback(context.Background())
		return Observation{}, v, e
	}
	if hit {
		if tx.Commit(ctx) != nil {
			return Observation{}, Verification{}, ErrUnavailable
		}
		return old, v, nil
	}
	var count int
	if e = tx.QueryRow(ctx, `SELECT count(*) FROM studio.desktop_observations WHERE verification_id=$1`, verificationID).Scan(&count); e != nil {
		tx.Rollback(context.Background())
		return Observation{}, v, ErrUnavailable
	}
	// Release the pool connection before controlled external evidence I/O.
	if tx.Commit(ctx) != nil {
		return Observation{}, Verification{}, ErrUnavailable
	}
	if count >= 64 {
		return Observation{}, v, ErrObservationLimit
	}
	confirmation, e := s.reader.ReadLocal(ctx, session, p, before, v, r)
	if e != nil {
		if errors.Is(e, ErrForbidden) {
			return Observation{}, v, ErrForbidden
		}
		return Observation{}, v, ErrUnavailable
	}
	if confirmation.EvidenceRef != r.EvidenceRef || confirmation.EvidenceSHA256 != r.EvidenceSHA256 || !reference.MatchString(confirmation.AdapterVersion) {
		return Observation{}, v, ErrUnavailable
	}
	// Recheck real authority after material I/O as well; an intervening mapping
	// or capability change must not attach evidence under the previous identity.
	afterP, after, afterSnapshot, e := s.current(ctx, session, connectionID)
	if e != nil {
		return Observation{}, v, e
	}
	if afterP != p || verificationContext(after) != verificationContext(before) {
		return Observation{}, v, ErrRevision
	}
	tx, v, e = s.observationBatch(ctx, p, after, afterSnapshot, verificationID)
	if e != nil {
		return Observation{}, v, e
	}
	defer tx.Rollback(context.Background())
	old, hit, e = readObservation(ctx, tx, verificationID, r)
	if e != nil {
		return Observation{}, v, e
	}
	if hit {
		if tx.Commit(ctx) != nil {
			return Observation{}, Verification{}, ErrUnavailable
		}
		return old, v, nil
	}
	if e = tx.QueryRow(ctx, `SELECT count(*) FROM studio.desktop_observations WHERE verification_id=$1`, verificationID).Scan(&count); e != nil {
		return Observation{}, v, ErrUnavailable
	}
	if count >= 64 {
		return Observation{}, v, ErrObservationLimit
	}
	ref, _ := json.Marshal(r.EvidenceRef)
	out := Observation{ObservationRequest: r, Source: "local_reported", AdapterVersion: confirmation.AdapterVersion}
	if e = tx.QueryRow(ctx, `INSERT INTO studio.desktop_observations(verification_id,observation_id,kind,evidence_ref,evidence_sha256,request_sha256,source,adapter_version)
 VALUES($1,$2,$3,$4,$5,$6,'local_reported',$7) RETURNING received_at`, verificationID, r.ObservationID, r.Kind, ref, r.EvidenceSHA256, requestHash(r), confirmation.AdapterVersion).Scan(&out.ReceivedAt); e != nil {
		return Observation{}, v, ErrUnavailable
	}
	if v.Status == "pending" {
		if _, e = tx.Exec(ctx, `UPDATE studio.desktop_verifications SET status='collecting' WHERE verification_id=$1`, verificationID); e != nil {
			return Observation{}, v, ErrUnavailable
		}
		v.Status = "collecting"
	}
	if e = s.audit(ctx, tx, p, connectionID, "desktop-verification.local-reported"); e != nil {
		return Observation{}, v, e
	}
	if tx.Commit(ctx) != nil {
		return Observation{}, Verification{}, ErrUnavailable
	}
	out.ReceivedAt = out.ReceivedAt.UTC()
	return out, v, nil
}
