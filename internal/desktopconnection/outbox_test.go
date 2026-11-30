package desktopconnection

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

type revokeFixture struct {
	call func(context.Context, string, any) ([]byte, error)
}

func (f revokeFixture) Receiver() string { return "core" }
func (f revokeFixture) Call(ctx context.Context, route string, p any) ([]byte, error) {
	return f.call(ctx, route, p)
}
func ack(in revocationRequest) []byte {
	raw, _ := json.Marshal(revocationReceipt{in.OperationID, "revoked", in.Epoch})
	return raw
}

func TestConnectionRevocationDeliveryAndOwnerStatus(t *testing.T) {
	s, _, _, pool, r := newFixture(t)
	ctx := t.Context()
	c, e := s.Create(ctx, "browser-fixture", id(), r)
	if e != nil {
		t.Fatal(e)
	}
	rev, e := s.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 1)
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	var raw []byte
	d, e := NewRevocationDispatcher(s, revokeFixture{func(_ context.Context, route string, p any) ([]byte, error) {
		calls++
		in := p.(revocationRequest)
		if route != revokeConnectionRoute || in.OperationID != rev.OperationID || in.StationID != s.station || in.ConnectionID != c.ConnectionID || in.Epoch != 2 {
			t.Fatal("worker changed immutable revocation")
		}
		raw = ack(in)
		return raw, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	if selected, e := d.DeliverNext(ctx); !selected || e != nil {
		t.Fatal("delivery failed", e)
	}
	if selected, e := d.DeliverNext(ctx); selected || e != nil || calls != 1 {
		t.Fatal("applied task redelivered", e)
	}
	state, e := s.GetRevocation(ctx, "browser-fixture", rev.OperationID)
	if e != nil || state.Status != "applied" || state.CheckedAt == nil {
		t.Fatal("applied receipt not visible", e)
	}
	var digest string
	sum := sha256.Sum256(raw)
	if e = pool.QueryRow(ctx, "SELECT receipt_sha256 FROM studio.desktop_credential_outbox WHERE operation_id=$1", rev.OperationID).Scan(&digest); e != nil || digest != hex.EncodeToString(sum[:]) {
		t.Fatal("receipt binding missing", e)
	}
}

func TestConnectionRevocationFailureBackoffAndExactReplay(t *testing.T) {
	s, _, _, pool, r := newFixture(t)
	ctx := t.Context()
	for _, kind := range []string{"lost-response", "wrong-operation", "wrong-epoch", "not-final", "unknown-field", "duplicate-field"} {
		t.Run(kind, func(t *testing.T) {
			r.DeviceID = id()
			c, e := s.Create(ctx, "browser-fixture", id(), r)
			if e != nil {
				t.Fatal(e)
			}
			rev, e := s.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 1)
			if e != nil {
				t.Fatal(e)
			}
			calls := 0
			d, e := NewRevocationDispatcher(s, revokeFixture{func(_ context.Context, _ string, p any) ([]byte, error) {
				calls++
				in := p.(revocationRequest)
				if in.OperationID != rev.OperationID {
					t.Fatal("retry generated another operation")
				}
				if calls > 1 {
					return ack(in), nil
				}
				switch kind {
				case "lost-response":
					return nil, errors.New("private credential path must not escape")
				case "wrong-operation":
					in.OperationID = id()
					return ack(in), nil
				case "wrong-epoch":
					in.Epoch++
					return ack(in), nil
				case "not-final":
					return []byte(strings.Replace(string(ack(in)), "revoked", "pending", 1)), nil
				case "unknown-field":
					return []byte(strings.TrimSuffix(string(ack(in)), "}") + `,"token":"must-not-escape"}`), nil
				default:
					return []byte(strings.TrimSuffix(string(ack(in)), "}") + `,"state":"revoked"}`), nil
				}
			}})
			if e != nil {
				t.Fatal(e)
			}
			if selected, e := d.DeliverNext(ctx); !selected || !errors.Is(e, ErrUnavailable) || strings.Contains(e.Error(), "private") {
				t.Fatal("failed receipt marked successful or leaked detail", e)
			}
			state, e := s.GetRevocation(ctx, "browser-fixture", rev.OperationID)
			if e != nil || state.Status != "retrying" || state.CheckedAt == nil {
				t.Fatal("retry state missing", e)
			}
			if selected, e := d.DeliverNext(ctx); selected || e != nil || calls != 1 {
				t.Fatal("retry backoff bypassed", e)
			}
			if _, e = pool.Exec(ctx, "UPDATE studio.desktop_credential_outbox SET checked_at=clock_timestamp()-interval '61 seconds' WHERE operation_id=$1", rev.OperationID); e != nil {
				t.Fatal(e)
			}
			if selected, e := d.DeliverNext(ctx); !selected || e != nil || calls != 2 {
				t.Fatal("same operation could not recover", e)
			}
		})
	}
}

func TestConnectionRevocationConcurrentClaimAndCommitRecovery(t *testing.T) {
	s, _, _, pool, r := newFixture(t)
	ctx := t.Context()
	c, e := s.Create(ctx, "browser-fixture", id(), r)
	if e != nil {
		t.Fatal(e)
	}
	rev, e := s.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 1)
	if e != nil {
		t.Fatal(e)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int64
	d, e := NewRevocationDispatcher(s, revokeFixture{func(_ context.Context, _ string, p any) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return ack(p.(revocationRequest)), nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	first := make(chan error, 1)
	go func() { _, e := d.DeliverNext(ctx); first <- e }()
	<-started
	if selected, e := d.DeliverNext(ctx); selected || e != nil {
		close(release)
		t.Fatal("second worker claimed locked task", e)
	}
	close(release)
	if e = <-first; e != nil || calls.Load() != 1 {
		t.Fatal("first worker failed", e)
	}
	// A new task with a failed local applied write must retain its original ID
	// even if the remote receiver had already committed the operation.
	r.DeviceID = id()
	c, e = s.Create(ctx, "browser-fixture", id(), r)
	if e != nil {
		t.Fatal(e)
	}
	rev, e = s.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 1)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Exec(ctx, `ALTER TABLE studio.desktop_credential_outbox ADD CONSTRAINT test_no_applied CHECK(status<>'applied') NOT VALID`); e != nil {
		t.Fatal(e)
	}
	var operation string
	calls.Store(0)
	d, _ = NewRevocationDispatcher(s, revokeFixture{func(_ context.Context, _ string, p any) ([]byte, error) {
		in := p.(revocationRequest)
		calls.Add(1)
		if operation == "" {
			operation = in.OperationID
		}
		if operation != in.OperationID {
			t.Fatal("unknown result retried different operation")
		}
		return ack(in), nil
	}})
	if selected, e := d.DeliverNext(ctx); !selected || !errors.Is(e, ErrUnavailable) {
		t.Fatal("uncommitted applied state reported success", e)
	}
	state, e := s.GetRevocation(ctx, "browser-fixture", rev.OperationID)
	if e != nil || state.Status != "pending" || state.CheckedAt != nil {
		t.Fatal("failed transaction partially committed", e)
	}
	if _, e = pool.Exec(ctx, "ALTER TABLE studio.desktop_credential_outbox DROP CONSTRAINT test_no_applied"); e != nil {
		t.Fatal(e)
	}
	if selected, e := d.DeliverNext(ctx); !selected || e != nil || calls.Load() != 2 || operation != rev.OperationID {
		t.Fatal("original operation did not recover", e)
	}
}

func TestConnectionRevocationCancellationAndInvalidSource(t *testing.T) {
	s, _, _, pool, r := newFixture(t)
	ctx := t.Context()
	c, e := s.Create(ctx, "browser-fixture", id(), r)
	if e != nil {
		t.Fatal(e)
	}
	// A forged outbox row against an active connection cannot cause a Core call.
	op := id()
	if _, e = pool.Exec(ctx, `INSERT INTO studio.desktop_credential_outbox(operation_id,station_id,organization_id,subject_id,connection_id,connection_revision,authorization_epoch) VALUES($1,$2,$3,$4,$5,1,1)`, op, s.station, c.OrganizationID, c.OwnerUserID, c.ConnectionID); e != nil {
		t.Fatal(e)
	}
	calls := 0
	d, _ := NewRevocationDispatcher(s, revokeFixture{func(context.Context, string, any) ([]byte, error) { calls++; return nil, nil }})
	if selected, e := d.DeliverNext(ctx); !selected || !errors.Is(e, ErrUnavailable) || calls != 0 {
		t.Fatal("active connection used as committed deletion", e)
	}
	if _, e = pool.Exec(ctx, "DELETE FROM studio.desktop_credential_outbox WHERE operation_id=$1", op); e != nil {
		t.Fatal(e)
	}
	rev, e := s.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 1)
	if e != nil {
		t.Fatal(e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	d, _ = NewRevocationDispatcher(s, revokeFixture{func(_ context.Context, _ string, p any) ([]byte, error) {
		cancel()
		return ack(p.(revocationRequest)), nil
	}})
	if selected, e := d.DeliverNext(cancelled); !selected || !errors.Is(e, ErrUnavailable) {
		t.Fatal("cancelled transaction reported committed", e)
	}
	state, e := s.GetRevocation(ctx, "browser-fixture", rev.OperationID)
	if e != nil || state.Status != "pending" {
		t.Fatal("cancelled caller triggered detached update", e)
	}
}

func TestConnectionRevocationReceiptBoundaries(t *testing.T) {
	in := revocationRequest{"019aabb0-0000-7000-8000-000000000001", "019aabb0-0000-7000-8000-000000000002", "019aabb0-0000-7000-8000-000000000003", 2}
	if e := validateRevocationReceipt(ack(in), in); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{`null`, `{}`, string(ack(in)) + `{}`, strings.Repeat(" ", 16<<10) + string(ack(in)), strings.Replace(string(ack(in)), `"revoked"`, `null`, 1)} {
		if e := validateRevocationReceipt([]byte(raw), in); !errors.Is(e, ErrUnavailable) {
			t.Fatal("ambiguous receipt accepted")
		}
	}
	if _, e := NewRevocationDispatcher(nil, revokeFixture{}); !errors.Is(e, ErrInvalid) {
		t.Fatal("unconfigured dispatcher accepted")
	}
}
