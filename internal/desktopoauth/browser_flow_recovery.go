package desktopoauth

import (
	"context"
	"errors"
	"time"
)

func (s *BrowserFlowService) Recover(ctx context.Context, ref BrowserReference) (BrowserFlowInfo, error) {
	var empty BrowserFlowInfo
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	f, e := s.fact(ctx, s.pool, ref, false)
	if e != nil {
		return empty, e
	}
	if f.status == "restart_required" {
		return f.info(), nil
	}
	if f.status == "completed" {
		return empty, ErrBrowserIntentConsumed
	}
	if !f.live(time.Now()) || (f.status != "exchanging" && f.status != "cookie_pending") || f.recoverAfter == nil {
		return empty, ErrBrowserDenied
	}
	if f.recoverAfter.After(time.Now()) || (f.leaseEnd != nil && f.leaseEnd.After(time.Now())) {
		return empty, ErrBrowserFlowBusy
	}
	// No local connection is held while Core conditionally revokes pending
	// delivery. Core's active-session refusal is authoritative under races.
	if e = s.core.Recover(ctx, ref); e != nil {
		return empty, e
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	current, e := s.fact(ctx, tx, ref, true)
	if e != nil {
		return empty, e
	}
	if current.status == "restart_required" {
		return current.info(), nil
	}
	if current.status == "completed" {
		return empty, ErrBrowserIntentConsumed
	}
	if current.revision != f.revision || (current.status != "exchanging" && current.status != "cookie_pending") {
		return empty, ErrBrowserDenied
	}
	if _, e = tx.Exec(ctx, `UPDATE studio.business_browser_flows SET status='restart_required',revision=revision+1,
 request_ref=NULL,request_expires_at=NULL,lease_id=NULL,lease_expires_at=NULL WHERE intent_id=$1`, f.intent); e != nil {
		return empty, ErrUnavailable
	}
	if e = flowEvent(ctx, tx, f.intent, "restart_required", current.revision+1); e != nil {
		return empty, e
	}
	if tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	current.status = "restart_required"
	current.revision++
	return current.info(), nil
}

// Cancel commits local refusal before provider I/O. Unknown remote cleanup is
// returned as an error; retrying the same cancelled record may finish cleanup,
// but can never revive the flow or turn cancellation into active-session exit.
func (s *BrowserFlowService) Cancel(ctx context.Context, ref BrowserReference) (BrowserFlowInfo, error) {
	var empty BrowserFlowInfo
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	f, e := s.fact(ctx, tx, ref, true)
	if e != nil {
		return empty, e
	}
	if f.status == "completed" || f.status == "restart_required" {
		return empty, ErrBrowserIntentConsumed
	}
	var attempted bool
	if tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM studio.business_browser_flow_registrations WHERE intent_id=$1 AND station_id=$2)`, f.intent, s.station).Scan(&attempted) != nil {
		return empty, ErrUnavailable
	}
	if f.status != "cancelled" && f.status != "expired" {
		now, e := flowNow(ctx, tx)
		if e != nil {
			return empty, e
		}
		status := "cancelled"
		if !f.expires.After(now) {
			status = "expired"
		}
		if _, e = tx.Exec(ctx, `UPDATE studio.business_browser_flows SET status=$2,revision=revision+1,
 request_ref=NULL,request_expires_at=NULL,lease_id=NULL,lease_expires_at=NULL WHERE intent_id=$1`, f.intent, status); e != nil {
			return empty, ErrUnavailable
		}
		f.revision++
		f.status = status
		if e = flowEvent(ctx, tx, f.intent, status, f.revision); e != nil {
			return empty, e
		}
	}
	if tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	if !attempted {
		return f.info(), nil
	}
	e = s.core.Cancel(ctx, ref)
	if errors.Is(e, ErrBrowserIntentConsumed) {
		e = s.core.Recover(ctx, ref)
	}
	if e != nil {
		return f.info(), e
	}
	return f.info(), nil
}
