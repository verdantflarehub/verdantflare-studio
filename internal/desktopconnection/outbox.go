package desktopconnection

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const revokeConnectionRoute = "/internal/identity/desktop-credentials/revoke-connection/v1"

// The production caller is the registered, fixed-authority TLS service client.
// It receives no browser/session/user Bearer and cannot choose a per-call URL.
type RevocationCaller interface {
	Receiver() string
	Call(context.Context, string, any) ([]byte, error)
}
type RevocationDispatcher struct {
	store *Store
	core  RevocationCaller
}

func NewRevocationDispatcher(store *Store, core RevocationCaller) (*RevocationDispatcher, error) {
	if store == nil || store.pool == nil || !validID(store.station) || core == nil || core.Receiver() != "core" {
		return nil, ErrInvalid
	}
	return &RevocationDispatcher{store, core}, nil
}

type revocationRequest struct {
	OperationID  string `json:"operation_id"`
	StationID    string `json:"station_id"`
	ConnectionID string `json:"connection_id"`
	Epoch        int64  `json:"authorization_epoch"`
}
type revocationReceipt struct {
	OperationID string `json:"operation_id"`
	State       string `json:"state"`
	Epoch       int64  `json:"authorization_epoch"`
}

func validateRevocationReceipt(raw []byte, in revocationRequest) error {
	var out revocationReceipt
	if strictjson.Decode(bytes.NewReader(raw), 16<<10, &out) != nil || out.OperationID != in.OperationID || out.State != "revoked" || out.Epoch != in.Epoch {
		return ErrUnavailable
	}
	return nil
}

// DeliverNext delivers at most one committed task. true means a task was
// selected, NOT that revocation succeeded; only a nil error acknowledges it.
// No loop or goroutine is started here. Runtime scheduling needs its own wiring.
func (d *RevocationDispatcher) DeliverNext(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	s := d.store
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return false, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	var in revocationRequest
	var revision, currentRevision, currentEpoch int64
	var deleted bool
	e = tx.QueryRow(ctx, `SELECT o.operation_id::text,o.station_id::text,o.connection_id::text,o.authorization_epoch,
 o.connection_revision,c.revision,c.authorization_epoch,c.deleted_at IS NOT NULL
 FROM studio.desktop_credential_outbox o JOIN studio.desktop_connections c
 ON c.connection_id=o.connection_id AND c.station_id=o.station_id
 AND c.organization_id=o.organization_id AND c.subject_id=o.subject_id
 WHERE o.station_id=$1 AND c.environment_ref=$2 AND o.status IN ('pending','retrying')
 AND (o.checked_at IS NULL OR o.checked_at<=clock_timestamp()-interval '60 seconds')
 ORDER BY o.created_at,o.operation_id LIMIT 1 FOR UPDATE OF o SKIP LOCKED`, s.station, s.environment).
		Scan(&in.OperationID, &in.StationID, &in.ConnectionID, &in.Epoch, &revision, &currentRevision, &currentEpoch, &deleted)
	if errors.Is(e, pgx.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, ErrUnavailable
	}
	var raw []byte
	result := ErrUnavailable
	if deleted && revision == currentRevision && in.Epoch == currentEpoch && in.Epoch > 0 && in.StationID == s.station && validID(in.OperationID) && validID(in.ConnectionID) {
		callCtx, callCancel := context.WithTimeout(ctx, 2*time.Second)
		raw, e = d.core.Call(callCtx, revokeConnectionRoute, in)
		callCancel()
		if e == nil {
			result = validateRevocationReceipt(raw, in)
		}
	}
	status := "retrying"
	var digest *string
	if result == nil {
		status = "applied"
		sum := sha256.Sum256(raw)
		v := hex.EncodeToString(sum[:])
		digest = &v
	}
	// A cancelled owner request never triggers a detached bookkeeping write.
	if ctx.Err() != nil {
		return true, ErrUnavailable
	}
	if _, e = tx.Exec(ctx, `UPDATE studio.desktop_credential_outbox SET status=$2,checked_at=clock_timestamp(),receipt_sha256=$3 WHERE operation_id=$1`, in.OperationID, status, digest); e != nil {
		return true, ErrUnavailable
	}
	if tx.Commit(ctx) != nil {
		return true, ErrUnavailable
	}
	return true, result
}
