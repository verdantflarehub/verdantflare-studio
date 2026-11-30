package desktopconnection

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

type verificationAuthorityFixture struct {
	mu       sync.Mutex
	snapshot VerificationSnapshot
	err      error
	hook     func()
}

func (f *verificationAuthorityFixture) Snapshot(context.Context, string, BrowserIdentity, Connection) (VerificationSnapshot, error) {
	f.mu.Lock()
	hook, snapshot, err := f.hook, f.snapshot, f.err
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return snapshot, err
}

type localEvidenceFixture struct {
	mu    sync.Mutex
	calls int
	hook  func()
	wrong bool
	err   error
}

func (f *localEvidenceFixture) ReadLocal(_ context.Context, _ string, _ BrowserIdentity, _ Connection, _ Verification, r ObservationRequest) (LocalEvidenceConfirmation, error) {
	f.mu.Lock()
	f.calls++
	hook, wrong, err := f.hook, f.wrong, f.err
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	out := LocalEvidenceConfirmation{r.EvidenceRef, r.EvidenceSHA256, "fixture-local-v1"}
	if wrong {
		out.EvidenceRef.VersionID = id()
	}
	return out, err
}

func verificationFixture(t *testing.T) (*VerificationStore, *verificationAuthorityFixture, *localEvidenceFixture, *browserFixture, Connection) {
	t.Helper()
	s, browser, _, _, request := newFixture(t)
	c, e := s.Create(t.Context(), "browser-fixture", id(), request)
	if e != nil {
		t.Fatal(e)
	}
	a := &verificationAuthorityFixture{snapshot: VerificationSnapshot{strings.Repeat("a", 64), strings.Repeat("b", 64)}}
	r := &localEvidenceFixture{}
	v, e := NewVerificationStore(s, a, r)
	if e != nil {
		t.Fatal(e)
	}
	return v, a, r, browser, c
}
func observationFixture() ObservationRequest {
	return ObservationRequest{id(), "connected", EvidenceRef{id(), id(), id()}, strings.Repeat("c", 64)}
}

func TestVerificationConcurrentStartAndLocalEvidenceNeverPromotes(t *testing.T) {
	s, _, _, _, c := verificationFixture(t)
	ctx := t.Context()
	key := id()
	const n = 8
	results := make(chan Verification, n)
	failures := make(chan error, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := s.Start(ctx, "browser-fixture", key, c.ConnectionID, 1, strings.Repeat("d", 64))
			if e != nil {
				failures <- e
			} else {
				results <- v
			}
		}()
	}
	wg.Wait()
	close(failures)
	close(results)
	for e := range failures {
		t.Fatal("concurrent start", e)
	}
	var v Verification
	for got := range results {
		if v.VerificationID != "" && v.VerificationID != got.VerificationID {
			t.Fatal("idempotent start created more than one batch")
		}
		v = got
	}
	if v.Status != "pending" || len(v.RequiredChecks) != 4 || v.ExpiresAt.Sub(v.CreatedAt).Minutes() != 10 {
		t.Fatal("batch invented success or changed fixed expiry")
	}
	if _, e := s.Start(ctx, "browser-fixture", key, c.ConnectionID, 1, strings.Repeat("e", 64)); !errors.Is(e, ErrIdempotency) {
		t.Fatal("same key different config accepted", e)
	}
	r := observationFixture()
	observations := make(chan Observation, n)
	failures = make(chan error, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o, batch, e := s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, r)
			if e != nil {
				failures <- e
			} else if batch.Status != "collecting" || o.Source != "local_reported" {
				failures <- errors.New("local evidence promoted trust")
			} else {
				observations <- o
			}
		}()
	}
	wg.Wait()
	close(failures)
	close(observations)
	for e := range failures {
		t.Fatal("concurrent observation", e)
	}
	var first Observation
	for o := range observations {
		if first.ObservationID != "" && first != o {
			t.Fatal("duplicate observation changed original result")
		}
		first = o
	}
	r.EvidenceSHA256 = strings.Repeat("f", 64)
	if _, _, e := s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, r); !errors.Is(e, ErrIdempotency) {
		t.Fatal("same observation ID changed evidence", e)
	}
	var batches, evidence, events int
	if e := s.store.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM studio.desktop_verifications),(SELECT count(*) FROM studio.desktop_observations),(SELECT count(*) FROM studio.studio_events WHERE action LIKE 'desktop-verification.%')`).Scan(&batches, &evidence, &events); e != nil || batches != 1 || evidence != 1 || events != 2 {
		t.Fatal("duplicate or missing durable facts/audits", e)
	}
	got, e := s.store.Get(ctx, "browser-fixture", c.ConnectionID)
	if e != nil || got.Revision != 1 || got.ConfigSHA256 != nil {
		t.Fatal("client config digest became trusted connection state", e)
	}
}

func TestVerificationIdentityIsolationAndFreshEpoch(t *testing.T) {
	s, authority, reader, browser, c := verificationFixture(t)
	ctx := t.Context()
	v, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	original := browser.identity
	for _, mutate := range []func(*BrowserIdentity){func(p *BrowserIdentity) { p.SubjectID = id() }, func(p *BrowserIdentity) { p.OrganizationID = id() }, func(p *BrowserIdentity) { p.StationID = id() }} {
		browser.identity = original
		mutate(&browser.identity)
		if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); e == nil {
			t.Fatal("cross-identity evidence accepted")
		}
	}
	browser.identity = original
	if reader.calls != 0 {
		t.Fatal("cross-identity request triggered material read")
	}
	otherRequest := CreateRequest{IntentID: id(), DeviceID: "other-device", HostProductID: c.HostProductID, ScopeID: c.ScopeID, EnvironmentRef: c.EnvironmentRef, ReleaseID: c.ReleaseID, ManifestSHA256: c.ManifestSHA256, Label: c.Label}
	other, e := s.store.Create(ctx, "browser-fixture", id(), otherRequest)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", other.ConnectionID, v.VerificationID, observationFixture()); !errors.Is(e, ErrNotFound) || reader.calls != 0 {
		t.Fatal("batch crossed device/connection or read material", e)
	}
	otherStore, e := New(s.store.pool, s.store.station, s.store.origin, "other-environment", browser, s.store.intents)
	if e != nil {
		t.Fatal(e)
	}
	otherVerifier, _ := NewVerificationStore(otherStore, authority, reader)
	if _, _, e = otherVerifier.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); !errors.Is(e, ErrNotFound) || reader.calls != 0 {
		t.Fatal("batch crossed environment or read material", e)
	}
	authority.snapshot.IdentitySHA256 = strings.Repeat("e", 64)
	got, e := s.Get(ctx, "browser-fixture", c.ConnectionID, v.VerificationID)
	if e != nil || got.Status != "invalidated" || got.InvalidatedAt == nil {
		t.Fatal("mapping epoch change did not invalidate", e)
	}
	authority.snapshot.IdentitySHA256 = strings.Repeat("a", 64)
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); !errors.Is(e, ErrVerificationStale) || reader.calls != 0 {
		t.Fatal("old identity restored invalidated batch", e)
	}
	newBatch, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	authority.snapshot.CapabilitiesSHA256 = strings.Repeat("f", 64)
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, newBatch.VerificationID, observationFixture()); !errors.Is(e, ErrVerificationStale) || reader.calls != 0 {
		t.Fatal("capability change escaped current verification", e)
	}
	browser.err = ErrUnavailable
	if _, e = s.Get(ctx, "browser-fixture", c.ConnectionID, newBatch.VerificationID); !errors.Is(e, ErrUnavailable) {
		t.Fatal("browser authority failure reused successful state", e)
	}
}

func TestVerificationConnectionChangesInvalidateAtomically(t *testing.T) {
	s, _, _, _, c := verificationFixture(t)
	ctx := t.Context()
	v, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	label := "Changed"
	if _, e = s.store.Update(ctx, "browser-fixture", id(), c.ConnectionID, 1, UpdateRequest{Label: &label}); e != nil {
		t.Fatal(e)
	}
	var status string
	if e = s.store.pool.QueryRow(ctx, `SELECT status FROM studio.desktop_verifications WHERE verification_id=$1`, v.VerificationID).Scan(&status); e != nil || status != "invalidated" {
		t.Fatal("PATCH did not atomically invalidate old revision", e)
	}
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); !errors.Is(e, ErrVerificationStale) {
		t.Fatal("old revision accepted evidence", e)
	}
	if _, e = s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64)); !errors.Is(e, ErrRevision) {
		t.Fatal("stale revision created batch", e)
	}
	newBatch, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 2, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.store.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 2); e != nil {
		t.Fatal(e)
	}
	if e = s.store.pool.QueryRow(ctx, `SELECT status FROM studio.desktop_verifications WHERE verification_id=$1`, newBatch.VerificationID).Scan(&status); e != nil || status != "invalidated" {
		t.Fatal("DELETE left an active verification", e)
	}
	if _, e = s.Get(ctx, "browser-fixture", c.ConnectionID, newBatch.VerificationID); !errors.Is(e, ErrNotFound) {
		t.Fatal("deleted connection returned current verification", e)
	}
}

func TestVerificationEvidenceIORechecksAndReleasesPool(t *testing.T) {
	s, authority, reader, _, c := verificationFixture(t)
	ctx := t.Context()
	cfg := s.store.pool.Config()
	cfg.MaxConns = 1
	single, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(single.Close)
	copyStore := *s.store
	copyStore.pool = single
	s.store = &copyStore
	authority.hook = func() {
		var one int
		if e := single.QueryRow(ctx, "SELECT 1").Scan(&one); e != nil || one != 1 {
			t.Error("authority held a pool connection", e)
		}
	}
	v, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	reader.hook = func() {
		label := "Concurrent change"
		if _, e := s.store.Update(ctx, "browser-fixture", id(), c.ConnectionID, 1, UpdateRequest{Label: &label}); e != nil {
			t.Error("material read held pool or connection lock", e)
		}
	}
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); !errors.Is(e, ErrRevision) {
		t.Fatal("evidence crossed an in-flight config change", e)
	}
	var count int
	if e = single.QueryRow(ctx, "SELECT count(*) FROM studio.desktop_observations").Scan(&count); e != nil || count != 0 {
		t.Fatal("stale material read persisted evidence", e)
	}
}

func TestVerificationAuditRollbackAndImmutableFacts(t *testing.T) {
	s, _, reader, _, c := verificationFixture(t)
	ctx := t.Context()
	if _, e := s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events ADD CONSTRAINT fixture_no_verification CHECK (action NOT LIKE 'desktop-verification.%') NOT VALID`); e != nil {
		t.Fatal(e)
	}
	key := id()
	if _, e := s.Start(ctx, "browser-fixture", key, c.ConnectionID, 1, strings.Repeat("d", 64)); !errors.Is(e, ErrUnavailable) {
		t.Fatal("failed audit returned batch", e)
	}
	var count int
	if e := s.store.pool.QueryRow(ctx, "SELECT count(*) FROM studio.desktop_verifications").Scan(&count); e != nil || count != 0 {
		t.Fatal("audit failure left batch", e)
	}
	if _, e := s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events DROP CONSTRAINT fixture_no_verification`); e != nil {
		t.Fatal(e)
	}
	v, e := s.Start(ctx, "browser-fixture", key, c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	r := observationFixture()
	reader.wrong = true
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, r); !errors.Is(e, ErrUnavailable) {
		t.Fatal("reader changed fixed version", e)
	}
	reader.wrong = false
	if _, e = s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events ADD CONSTRAINT fixture_no_evidence CHECK (action <> 'desktop-verification.local-reported') NOT VALID`); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, r); !errors.Is(e, ErrUnavailable) {
		t.Fatal("failed evidence audit accepted", e)
	}
	if e = s.store.pool.QueryRow(ctx, "SELECT count(*) FROM studio.desktop_observations").Scan(&count); e != nil || count != 0 {
		t.Fatal("failed evidence audit left observation", e)
	}
	got, e := s.Get(ctx, "browser-fixture", c.ConnectionID, v.VerificationID)
	if e != nil || got.Status != "pending" {
		t.Fatal("failed evidence audit changed batch", e)
	}
	if _, e = s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events DROP CONSTRAINT fixture_no_evidence`); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, r); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{
		`UPDATE studio.desktop_verifications SET expires_at=expires_at+interval '1 second'`,
		`UPDATE studio.desktop_verifications SET identity_sha256=repeat('f',64)`,
		`DELETE FROM studio.desktop_verifications`,
		`TRUNCATE studio.desktop_verifications CASCADE`,
		`UPDATE studio.desktop_observations SET source='host_verified'`,
		`DELETE FROM studio.desktop_observations`,
		`TRUNCATE studio.desktop_observations`,
	} {
		if _, e = s.store.pool.Exec(ctx, q); e == nil {
			t.Fatal("database allowed evidence rewrite or erasure")
		}
	}
}

func TestVerificationMissingAdaptersAndObservationLimit(t *testing.T) {
	s, _, reader, _, c := verificationFixture(t)
	ctx := t.Context()
	disabled, _ := NewVerificationStore(s.store, nil, nil)
	if _, e := disabled.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64)); !errors.Is(e, ErrUnavailable) {
		t.Fatal("missing authority synthesized success", e)
	}
	v, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	copy := *s
	copy.reader = nil
	if _, _, e = copy.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); !errors.Is(e, ErrUnavailable) {
		t.Fatal("missing reader accepted evidence", e)
	}
	// Fixture rows fill the bounded history without running 64 external reads.
	if _, e = s.store.pool.Exec(ctx, `INSERT INTO studio.desktop_observations(verification_id,observation_id,kind,evidence_ref,evidence_sha256,request_sha256,source,adapter_version)
 SELECT $1,gen_random_uuid(),'connected',jsonb_build_object('store_id',$2::text,'artifact_id',$3::text,'version_id',$4::text),repeat('a',64),repeat('b',64),'local_reported','fixture-v1' FROM generate_series(1,64)`, v.VerificationID, id(), id(), id()); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); !errors.Is(e, ErrObservationLimit) || reader.calls != 0 {
		t.Fatal("observation bound exceeded or read material unnecessarily", e)
	}
}

func TestVerificationExpiredBatchCannotContinue(t *testing.T) {
	s, authority, reader, _, c := verificationFixture(t)
	ctx := t.Context()
	oldID := id()
	// Seed a genuinely old immutable batch; production never edits its clock.
	if _, e := s.store.pool.Exec(ctx, `WITH t AS (SELECT clock_timestamp()-interval '11 minutes' n)
 INSERT INTO studio.desktop_verifications(verification_id,connection_id,connection_revision,authorization_epoch,context_sha256,identity_sha256,capabilities_sha256,config_sha256,created_at,expires_at)
 SELECT $1,$2,1,1,$3,$4,$5,repeat('d',64),n,n+interval '10 minutes' FROM t`, oldID, c.ConnectionID, verificationContext(c), authority.snapshot.IdentitySHA256, authority.snapshot.CapabilitiesSHA256); e != nil {
		t.Fatal(e)
	}
	if _, _, e := s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, oldID, observationFixture()); !errors.Is(e, ErrVerificationStale) || reader.calls != 0 {
		t.Fatal("expired batch read or stored evidence", e)
	}
	v, e := s.Get(ctx, "browser-fixture", c.ConnectionID, oldID)
	if e != nil || v.Status != "expired" {
		t.Fatal("expiration was not persisted", e)
	}
	if _, e = s.store.pool.Exec(ctx, `UPDATE studio.desktop_verifications SET status='pending' WHERE verification_id=$1`, oldID); e == nil {
		t.Fatal("expired batch revived")
	}
}

func TestVerificationAuthorityChangeDuringEvidenceAndInvalidationAuditRollback(t *testing.T) {
	s, authority, reader, browser, c := verificationFixture(t)
	ctx := t.Context()
	v, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	reader.hook = func() {
		authority.mu.Lock()
		authority.snapshot.CapabilitiesSHA256 = strings.Repeat("e", 64)
		authority.mu.Unlock()
	}
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); !errors.Is(e, ErrVerificationStale) {
		t.Fatal("evidence used capabilities from before the material read", e)
	}
	var count int
	if e = s.store.pool.QueryRow(ctx, "SELECT count(*) FROM studio.desktop_observations").Scan(&count); e != nil || count != 0 {
		t.Fatal("capability change left an observation", e)
	}
	v, e = s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events ADD CONSTRAINT fixture_no_invalid CHECK (action <> 'desktop-verification.invalidated') NOT VALID`); e != nil {
		t.Fatal(e)
	}
	authority.snapshot.IdentitySHA256 = strings.Repeat("f", 64)
	if _, e = s.Get(ctx, "browser-fixture", c.ConnectionID, v.VerificationID); !errors.Is(e, ErrUnavailable) {
		t.Fatal("failed invalidation audit reported a completed transition", e)
	}
	var status string
	if e = s.store.pool.QueryRow(ctx, "SELECT status FROM studio.desktop_verifications WHERE verification_id=$1", v.VerificationID).Scan(&status); e != nil || status != "pending" {
		t.Fatal("invalidation and audit were not atomic", e)
	}
	if _, e = s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events DROP CONSTRAINT fixture_no_invalid`); e != nil {
		t.Fatal(e)
	}
	if got, e := s.Get(ctx, "browser-fixture", c.ConnectionID, v.VerificationID); e != nil || got.Status != "invalidated" {
		t.Fatal("recovery failed to persist invalidation", e)
	}
	browser.err = ErrUnauthorized
	if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("revoked browser reused the batch", e)
	}
}
