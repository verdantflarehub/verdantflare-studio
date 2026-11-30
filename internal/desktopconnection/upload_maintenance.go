package desktopconnection

import (
	"context"
	"time"
)

// Maintain runs bounded database-only retention. Production must schedule it
// hourly; this function does not install a scheduler or delete Artifact content.
// Terminal transitions and tombstone+prune are atomic under row locks.
func (r *UploadRegistry) Maintain(ctx context.Context, limit int) (expired, pruned int64, err error) {
	return r.consumer.store.MaintainUploadRegistrations(ctx, limit)
}

// MaintainUploadRegistrations is database-only maintenance owned by this Store.
// It does not create an upload authority or grant access to Artifact content.
func (s *Store) MaintainUploadRegistrations(ctx context.Context, limit int) (expired, pruned int64, err error) {
	if s == nil || s.pool == nil || !validID(s.station) || !reference.MatchString(s.environment) {
		return 0, 0, ErrInvalid
	}
	if limit < 1 || limit > 1000 {
		return 0, 0, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return 0, 0, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	result, e := tx.Exec(ctx, `WITH candidates AS (
 SELECT registration_id FROM studio.desktop_artifact_uploads
 WHERE station_id=$1 AND EXISTS (SELECT 1 FROM studio.desktop_connections c WHERE c.connection_id=desktop_artifact_uploads.connection_id AND c.station_id=$1 AND c.environment_ref=$3) AND state IN ('preparing','prepared','uploading') AND expires_at<=clock_timestamp()
 ORDER BY expires_at,registration_id LIMIT $2 FOR UPDATE SKIP LOCKED)
 UPDATE studio.desktop_artifact_uploads u SET state='expired',revision=revision+1,updated_at=clock_timestamp()
 FROM candidates c WHERE u.registration_id=c.registration_id`, s.station, limit, s.environment)
	if e != nil {
		return 0, 0, ErrUnavailable
	}
	expired = result.RowsAffected()
	// Keep candidates locked across tombstone creation and guarded deletion.
	rows, e := tx.Query(ctx, `SELECT registration_id::text FROM studio.desktop_artifact_uploads
 WHERE station_id=$1 AND EXISTS (SELECT 1 FROM studio.desktop_connections c WHERE c.connection_id=desktop_artifact_uploads.connection_id AND c.station_id=$1 AND c.environment_ref=$3) AND state IN ('completed','expired','failed') AND updated_at<=clock_timestamp()-interval '90 days'
 ORDER BY updated_at,registration_id LIMIT $2 FOR UPDATE SKIP LOCKED`, s.station, limit, s.environment)
	if e != nil {
		return 0, 0, ErrUnavailable
	}
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			rows.Close()
			return 0, 0, ErrUnavailable
		}
		ids = append(ids, id)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return 0, 0, ErrUnavailable
	}
	for _, id := range ids {
		if _, e = tx.Exec(ctx, `INSERT INTO studio.desktop_artifact_upload_tombstones(key_sha256,target_sha256,state)
 SELECT studio.desktop_upload_key(organization_id,subject_id,write_id),studio.desktop_upload_target(target_kind,target_id,target_revision_id),state
 FROM studio.desktop_artifact_uploads WHERE registration_id=$1 ON CONFLICT DO NOTHING`, id); e != nil {
			return 0, 0, ErrUnavailable
		}
		result, e = tx.Exec(ctx, `DELETE FROM studio.desktop_artifact_uploads WHERE registration_id=$1`, id)
		if e != nil {
			return 0, 0, ErrUnavailable
		}
		pruned += result.RowsAffected()
	}
	if tx.Commit(ctx) != nil {
		return 0, 0, ErrUnavailable
	}
	return expired, pruned, nil
}
