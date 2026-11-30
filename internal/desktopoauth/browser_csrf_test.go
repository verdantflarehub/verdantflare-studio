package desktopoauth

import (
	"crypto/sha256"
	"errors"
	"sync"
	"testing"
	"time"
)

func issueCSRFFixture(t *testing.T, f flowFixture) BrowserCSRFIssue {
	t.Helper()
	i, e := f.service.IssueCSRF(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	return i
}

func TestBrowserCSRFStoresOnlyIndependentDigestsAndRechecks(t *testing.T) {
	f := newFlowFixture(t, true)
	i := issueCSRFFixture(t, f)
	var bh, ph []byte
	var created, expires time.Time
	if e := f.pool.QueryRow(t.Context(), `SELECT browser_hash,proof_hash,created_at,expires_at FROM studio.business_browser_csrf WHERE csrf_id=$1`, i.ID).Scan(&bh, &ph, &created, &expires); e != nil {
		t.Fatal(e)
	}
	wantB, wantP := sha256.Sum256([]byte(i.Binding)), sha256.Sum256([]byte(i.Proof))
	if string(bh) != string(wantB[:]) || string(ph) != string(wantP[:]) || string(bh) == string(ph) || !expires.Equal(i.ExpiresAt) || expires.Sub(created) != 5*time.Minute {
		t.Fatal("independent digest or fixed expiry mismatch")
	}
	if _, e := f.service.CheckCSRF(t.Context(), i.BrowserCSRFProof); e != nil {
		t.Fatal(e)
	}
	for _, mutate := range []func(*BrowserCSRFProof){
		func(p *BrowserCSRFProof) { p.ID = browserTestID() },
		func(p *BrowserCSRFProof) { p.Binding = browserTestSecret() },
		func(p *BrowserCSRFProof) { p.Proof = browserTestSecret() },
		func(p *BrowserCSRFProof) { p.Binding, p.Proof = p.Proof, p.Binding },
		func(p *BrowserCSRFProof) { p.Binding = p.Proof },
	} {
		bad := i.BrowserCSRFProof
		mutate(&bad)
		if _, e := f.service.CheckCSRF(t.Context(), bad); !errors.Is(e, ErrBrowserDenied) {
			t.Fatal("forged proof accepted")
		}
	}
	other := *f.service
	other.station = browserTestID()
	if _, e := other.CheckCSRF(t.Context(), i.BrowserCSRFProof); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("cross Station accepted")
	}
	if _, e := f.service.PrepareWithCSRF(t.Context(), i.BrowserCSRFProof, f.start); e != nil {
		t.Fatal(e)
	}
	// Consumed bootstrap may protect start/cancel, never create a second flow.
	if _, e := f.service.CheckCSRF(t.Context(), i.BrowserCSRFProof); e != nil {
		t.Fatal(e)
	}
	if _, e := f.service.PrepareWithCSRF(t.Context(), i.BrowserCSRFProof, f.start); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("replayed preparation accepted")
	}
	f.peer.mu.Lock()
	defer f.peer.mu.Unlock()
	if len(f.peer.calls) != 0 {
		t.Fatal("preparation touched Core")
	}
}

func TestBrowserCSRFConcurrentPreparationIsAtomicAndNeverCallsCore(t *testing.T) {
	f := newFlowFixture(t, false)
	i := issueCSRFFixture(t, f)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for n := 0; n < 8; n++ {
		start := f.start
		start.IntentID = browserTestID()
		wg.Add(1)
		go func(in BrowserFlowStart) {
			defer wg.Done()
			_, e := f.service.PrepareWithCSRF(t.Context(), i.BrowserCSRFProof, in)
			errs <- e
		}(start)
	}
	wg.Wait()
	close(errs)
	passed := 0
	for e := range errs {
		if e == nil {
			passed++
		} else if !errors.Is(e, ErrBrowserDenied) {
			t.Fatal(e)
		}
	}
	if passed != 1 {
		t.Fatal("bootstrap was not consumed exactly once")
	}
	var flows, events int
	if e := f.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM studio.business_browser_flows),(SELECT count(*) FROM studio.business_browser_flow_events)`).Scan(&flows, &events); e != nil || flows != 1 || events != 1 {
		t.Fatal("orphan flow or audit after concurrency", e)
	}
	f.peer.mu.Lock()
	defer f.peer.mu.Unlock()
	if len(f.peer.calls) != 0 {
		t.Fatal("lost prepare response created upstream orphan")
	}
}

func TestBrowserCSRFAuditFailureRollsBackPreparationAndConsumption(t *testing.T) {
	f := newFlowFixture(t, true)
	i := issueCSRFFixture(t, f)
	_, e := f.pool.Exec(t.Context(), `CREATE FUNCTION studio.fail_csrf_flow_audit() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'injected audit failure'; END;$$;
 CREATE TRIGGER fail_csrf_flow_audit BEFORE INSERT ON studio.business_browser_flow_events FOR EACH ROW EXECUTE FUNCTION studio.fail_csrf_flow_audit()`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.PrepareWithCSRF(t.Context(), i.BrowserCSRFProof, f.start); !errors.Is(e, ErrUnavailable) {
		t.Fatal("injected audit failure not propagated")
	}
	var consumed bool
	var flows int
	if e = f.pool.QueryRow(t.Context(), `SELECT consumed_by IS NOT NULL,(SELECT count(*) FROM studio.business_browser_flows) FROM studio.business_browser_csrf WHERE csrf_id=$1`, i.ID).Scan(&consumed, &flows); e != nil || consumed || flows != 0 {
		t.Fatal("failed transaction retained claim or flow", e)
	}
	if _, e = f.pool.Exec(t.Context(), `DROP TRIGGER fail_csrf_flow_audit ON studio.business_browser_flow_events`); e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.PrepareWithCSRF(t.Context(), i.BrowserCSRFProof, f.start); e != nil {
		t.Fatal("original bootstrap could not resume after rollback", e)
	}
}

func TestBrowserCSRFDatabaseBindingGuards(t *testing.T) {
	f := newFlowFixture(t, false)
	i := issueCSRFFixture(t, f)
	for _, q := range []string{
		`UPDATE studio.business_browser_csrf SET station_id='` + browserTestID() + `' WHERE csrf_id=$1`,
		`UPDATE studio.business_browser_csrf SET expires_at=expires_at+interval '1 second' WHERE csrf_id=$1`,
		`UPDATE studio.business_browser_csrf SET proof_hash=browser_hash WHERE csrf_id=$1`,
		`DELETE FROM studio.business_browser_csrf WHERE csrf_id=$1`,
	} {
		if _, e := f.pool.Exec(t.Context(), q, i.ID); e == nil {
			t.Fatal("mutable CSRF binding")
		}
	}
	if _, e := f.pool.Exec(t.Context(), `TRUNCATE studio.business_browser_csrf`); e == nil {
		t.Fatal("CSRF evidence truncated")
	}
	if _, e := f.service.PrepareWithCSRF(t.Context(), i.BrowserCSRFProof, f.start); e != nil {
		t.Fatal(e)
	}
	if _, e := f.pool.Exec(t.Context(), `UPDATE studio.business_browser_csrf SET consumed_by=NULL,consumed_at=NULL WHERE csrf_id=$1`, i.ID); e == nil {
		t.Fatal("consumed bootstrap revived")
	}
	other := issueCSRFFixture(t, f)
	// Existing target from another Station cannot be attached, even via SQL.
	wrong := f.start
	wrong.IntentID = browserTestID()
	copyService := *f.service
	copyService.station = browserTestID()
	if _, e := copyService.Prepare(t.Context(), wrong); e != nil {
		t.Fatal(e)
	}
	if _, e := f.pool.Exec(t.Context(), `UPDATE studio.business_browser_csrf SET consumed_by=$2,consumed_at=clock_timestamp() WHERE csrf_id=$1`, other.ID, wrong.IntentID); e == nil {
		t.Fatal("cross Station flow binding accepted")
	}
}

func TestBrowserCSRFFinalClaimFailureRollsBackFlowAndAudit(t *testing.T) {
	f := newFlowFixture(t, true)
	i := issueCSRFFixture(t, f)
	_, e := f.pool.Exec(t.Context(), `CREATE FUNCTION studio.fail_csrf_claim() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'injected final claim failure'; END;$$;
 CREATE TRIGGER fail_csrf_claim BEFORE UPDATE ON studio.business_browser_csrf FOR EACH ROW EXECUTE FUNCTION studio.fail_csrf_claim()`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.PrepareWithCSRF(t.Context(), i.BrowserCSRFProof, f.start); !errors.Is(e, ErrUnavailable) {
		t.Fatal("final claim failure not returned")
	}
	var flows, events int
	var consumed bool
	if e = f.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM studio.business_browser_flows),(SELECT count(*) FROM studio.business_browser_flow_events),consumed_by IS NOT NULL FROM studio.business_browser_csrf WHERE csrf_id=$1`, i.ID).Scan(&flows, &events, &consumed); e != nil || flows != 0 || events != 0 || consumed {
		t.Fatal("final claim failure left partial flow or audit", e)
	}
	if _, e = f.pool.Exec(t.Context(), `DROP TRIGGER fail_csrf_claim ON studio.business_browser_csrf`); e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.PrepareWithCSRF(t.Context(), i.BrowserCSRFProof, f.start); e != nil {
		t.Fatal(e)
	}
}

func TestBrowserCSRFExpiryRejectsFreshLookupAndPreparation(t *testing.T) {
	f := newFlowFixture(t, false)
	// Explicit near-expiry record represents an old browser bootstrap. No
	// production clock or constraint is changed to exercise expiration.
	id := browserTestID()
	binding, proof, e := NewBrowserFlowSecrets()
	if e != nil {
		t.Fatal(e)
	}
	bh, ph := sha256.Sum256([]byte(binding)), sha256.Sum256([]byte(proof))
	_, e = f.pool.Exec(t.Context(), `WITH stamp AS (SELECT clock_timestamp() AS now)
 INSERT INTO studio.business_browser_csrf(csrf_id,station_id,browser_hash,proof_hash,created_at,expires_at)
 SELECT $1,$2,$3,$4,now-interval '4 minutes',now+interval '20 milliseconds' FROM stamp`, id, f.service.station, bh[:], ph[:])
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.pool.Exec(t.Context(), `SELECT pg_sleep(0.03)`); e != nil {
		t.Fatal(e)
	}
	p := BrowserCSRFProof{id, binding, proof}
	if _, e = f.service.CheckCSRF(t.Context(), p); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("expired bootstrap verified")
	}
	if _, e = f.service.PrepareWithCSRF(t.Context(), p, f.start); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("expired bootstrap prepared flow")
	}
}
