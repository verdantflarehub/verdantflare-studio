package desktopoauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"time"
)

func (s *BrowserFlowService) claim(ctx context.Context, ref BrowserReference, state, handoff string) (string, error) {
	if !browserSecret(state) || !browserOpaque(handoff, 256) {
		return "", ErrBrowserDenied
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return "", ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	f, e := s.fact(ctx, tx, ref, true)
	if e != nil {
		return "", e
	}
	now, e := flowNow(ctx, tx)
	if e != nil {
		return "", e
	}
	sh, hh := sha256.Sum256([]byte(state)), sha256.Sum256([]byte(handoff))
	if !f.live(now) || subtle.ConstantTimeCompare(sh[:], f.stateHash) != 1 {
		return "", ErrBrowserDenied
	}
	if f.status == "cookie_pending" || f.status == "completed" {
		return "", ErrBrowserIntentConsumed
	}
	if f.status != "registered" && f.status != "exchanging" {
		return "", ErrBrowserDenied
	}
	// Once the recovery window opens, no new exchange can race a conditional
	// remote cleanup. Before that window the prior 2s call is covered by 65s.
	if f.status == "exchanging" && f.recoverAfter != nil && !f.recoverAfter.After(now) {
		return "", ErrBrowserFlowRecoveryRequired
	}
	if len(f.handoff) != 0 && subtle.ConstantTimeCompare(hh[:], f.handoff) != 1 {
		return "", ErrBrowserDenied
	}
	if f.leaseEnd != nil && f.leaseEnd.After(now) {
		return "", ErrBrowserFlowBusy
	}
	lease, e := flowID()
	if e != nil {
		return "", e
	}
	if _, e = tx.Exec(ctx, `UPDATE studio.business_browser_flows SET status='exchanging',revision=revision+1,
 handoff_hash=$2,lease_id=$3,lease_expires_at=$4,attempted_at=$5,recover_after=$6 WHERE intent_id=$1`,
		f.intent, hh[:], lease, now.Add(4*time.Second), now, now.Add(65*time.Second)); e != nil {
		return "", ErrUnavailable
	}
	if e = flowEvent(ctx, tx, f.intent, "exchanging", f.revision+1); e != nil {
		return "", e
	}
	if tx.Commit(ctx) != nil {
		return "", ErrUnavailable
	}
	return lease, nil
}

// Complete accepts the original callback only after persistent state/binding
// verification. Uncertain Core responses leave the same leased intent intact;
// there is no background retry, secret storage or replacement exchange ID.
func (s *BrowserFlowService) Complete(ctx context.Context, ref BrowserReference, state, handoff string) (BrowserDelivery, error) {
	var empty BrowserDelivery
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	lease, e := s.claim(ctx, ref, state, handoff)
	if e != nil {
		return empty, e
	}
	out, e := s.core.Complete(ctx, BrowserComplete{ref, handoff})
	if e != nil {
		return empty, e
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	f, e := s.fact(ctx, tx, ref, true)
	if e != nil {
		return empty, e
	}
	now, e := flowNow(ctx, tx)
	if e != nil {
		return empty, e
	}
	if !f.live(now) || f.status != "exchanging" || f.lease == nil || *f.lease != lease || f.leaseEnd == nil || !f.leaseEnd.After(now) {
		return empty, ErrBrowserDenied
	}
	if _, e = tx.Exec(ctx, `UPDATE studio.business_browser_flows SET status='cookie_pending',revision=revision+1,
 lease_id=NULL,lease_expires_at=NULL,session_id=$2,session_expires_at=$3 WHERE intent_id=$1`, f.intent, out.SessionID, out.ExpiresAt); e != nil {
		return empty, ErrUnavailable
	}
	if e = flowEvent(ctx, tx, f.intent, "cookie_pending", f.revision+1); e != nil {
		return empty, e
	}
	if tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	return out, nil // Only this response contains the first-delivery secret.
}

// Confirm requires actual possession of the delivered browser secret. A
// session ID supplied by a page or looked up internally never authenticates.
func (s *BrowserFlowService) Confirm(ctx context.Context, ref BrowserReference, secret string) (BrowserFlowInfo, error) {
	var empty BrowserFlowInfo
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	before, e := s.fact(ctx, s.pool, ref, false)
	if e != nil {
		return empty, e
	}
	if !before.live(time.Now()) || (before.status != "cookie_pending" && before.status != "completed") || before.session == nil {
		return empty, ErrBrowserDenied
	}
	p, e := s.core.resolveBrowserIdentity(ctx, secret)
	if e != nil {
		return empty, e
	}
	if p.SessionID != *before.session || p.OrganizationID != before.org || before.sessionEnd == nil || !p.ExpiresAt.Equal(*before.sessionEnd) {
		return empty, ErrBrowserDenied
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	f, e := s.fact(ctx, tx, ref, true)
	if e != nil {
		return empty, e
	}
	now, e := flowNow(ctx, tx)
	if e != nil {
		return empty, e
	}
	if !f.live(now) || !p.ExpiresAt.After(now) || f.session == nil || *f.session != p.SessionID || (f.status != "cookie_pending" && f.status != "completed") {
		return empty, ErrBrowserDenied
	}
	if f.status == "cookie_pending" {
		if _, e = tx.Exec(ctx, `UPDATE studio.business_browser_flows SET status='completed',revision=revision+1,
 request_ref=NULL,request_expires_at=NULL WHERE intent_id=$1`, f.intent); e != nil {
			return empty, ErrUnavailable
		}
		f.revision++
		f.status = "completed"
		if e = flowEvent(ctx, tx, f.intent, "completed", f.revision); e != nil {
			return empty, e
		}
	}
	if tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	return f.info(), nil
}
