package desktopconnection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func assertMaterialChecks(t *testing.T, p MaterialProjection, status string, count int) {
	t.Helper()
	if len(p.Checks) != 4 {
		t.Fatal("missing checks")
	}
	n := 0
	for i, kind := range []string{"installed", "loaded", "connected", "capabilities_ready"} {
		c := p.Checks[i]
		if c.Kind != kind || c.Status != status || c.Observations == nil {
			t.Fatal("wrong check kind, status or array")
		}
		n += len(c.Observations)
		for _, o := range c.Observations {
			if o.Source != "local_reported" || o.Kind != kind {
				t.Fatal("material source or grouping changed")
			}
		}
	}
	if n != count || p.ConfigSHA256 != nil {
		t.Fatal("unexpected material count or client config promoted")
	}
}

func TestMaterialProjectionBoundary(t *testing.T) {
	c := Connection{ConnectionID: id()}
	p, e := materialProjection(c, nil, nil)
	if e != nil || p.Verification != nil {
		t.Fatal("empty projection invented batch", e)
	}
	assertMaterialChecks(t, p, "pending", 0)
	v := Verification{ConnectionID: c.ConnectionID, Status: "collecting"}
	o := Observation{ObservationRequest: observationFixture(), Source: "local_reported", AdapterVersion: "fixture-v1", ReceivedAt: time.Now().UTC()}
	for _, mutate := range []func(*Observation){
		func(o *Observation) { o.Source = "host_verified" },
		func(o *Observation) { o.Kind = "unknown" },
		func(o *Observation) { o.EvidenceSHA256 = "bad" },
		func(o *Observation) { o.AdapterVersion = "../bad/version" },
		func(o *Observation) { o.ReceivedAt = time.Time{} },
	} {
		bad := o
		mutate(&bad)
		if _, e = materialProjection(c, &v, []Observation{bad}); !errors.Is(e, ErrUnavailable) {
			t.Fatal("corrupt or promoted material accepted", e)
		}
	}
	if _, e = materialProjection(c, &v, make([]Observation, 65)); !errors.Is(e, ErrUnavailable) {
		t.Fatal("oversized history accepted", e)
	}
	if _, e = materialProjection(c, nil, []Observation{o}); !errors.Is(e, ErrUnavailable) {
		t.Fatal("orphan materials accepted", e)
	}
	v.Status = "evaluated"
	if _, e = materialProjection(c, &v, nil); !errors.Is(e, ErrUnavailable) {
		t.Fatal("unimplemented verdict accepted", e)
	}
}

func TestMaterialProjectionJSONHidesInternalBindings(t *testing.T) {
	c := Connection{ConnectionID: id()}
	v := Verification{ConnectionID: c.ConnectionID, Status: "pending", ContextSHA256: "private-context-marker", IdentitySHA256: "private-identity-marker", ConfigSHA256: strings.Repeat("c", 64)}
	p, e := materialProjection(c, &v, nil)
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(p)
	if e != nil || strings.Contains(string(b), "private-") || strings.Contains(string(b), `"pass"`) || strings.Contains(string(b), `"host_verified"`) {
		t.Fatal("projection leaked internal bindings or invented verdict", e)
	}
	var out map[string]json.RawMessage
	if json.Unmarshal(b, &out) != nil || string(out["config_sha256"]) != "null" || len(out["verification"]) == 0 {
		t.Fatal("candidate digest overwrote trusted connection config")
	}
}

func TestMaterialProjectionBeforeOAuthAndCurrentBrowser(t *testing.T) {
	s, authority, _, browser, c := verificationFixture(t)
	authority.err = ErrUnavailable
	copy := *s
	copy.authority = nil
	for _, verifier := range []*VerificationStore{s, &copy} {
		p, e := verifier.Projection(t.Context(), "browser-fixture", c.ConnectionID)
		if e != nil || p.Verification != nil || p.ConnectionID != c.ConnectionID {
			t.Fatal("pre-OAuth connection required nonexistent credential", e)
		}
		assertMaterialChecks(t, p, "pending", 0)
	}
	browser.err = ErrUnauthorized
	if _, e := copy.Projection(t.Context(), "browser-fixture", c.ConnectionID); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("missing batch bypassed real browser authentication", e)
	}
}

func TestMaterialProjectionLatestBatchAndReportedOnly(t *testing.T) {
	s, _, _, _, c := verificationFixture(t)
	ctx := t.Context()
	v, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	for _, kind := range []string{"installed", "loaded", "connected", "capabilities_ready"} {
		r := observationFixture()
		r.Kind = kind
		if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, r); e != nil {
			t.Fatal(e)
		}
	}
	p, e := s.Projection(ctx, "browser-fixture", c.ConnectionID)
	if e != nil || p.Verification == nil || p.Verification.VerificationID != v.VerificationID || p.Verification.Status != "collecting" {
		t.Fatal("missing actual latest batch", e)
	}
	assertMaterialChecks(t, p, "reported_unverified", 4)
	second, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("e", 64))
	if e != nil {
		t.Fatal(e)
	}
	p, e = s.Projection(ctx, "browser-fixture", c.ConnectionID)
	if e != nil || p.Verification.VerificationID != second.VerificationID {
		t.Fatal("did not use newest batch", e)
	}
	assertMaterialChecks(t, p, "pending", 0)
	var n int
	if e = s.store.pool.QueryRow(ctx, `SELECT count(*) FROM studio.desktop_observations WHERE verification_id=$1`, v.VerificationID).Scan(&n); e != nil || n != 4 {
		t.Fatal("new batch erased previous history", e)
	}
}

func TestMaterialProjectionExpiryAndAuditRollback(t *testing.T) {
	s, a, _, _, c := verificationFixture(t)
	ctx := t.Context()
	oldID := id()
	if _, e := s.store.pool.Exec(ctx, `WITH t AS (SELECT clock_timestamp()-interval '11 minutes' n)
 INSERT INTO studio.desktop_verifications(verification_id,connection_id,connection_revision,authorization_epoch,context_sha256,identity_sha256,capabilities_sha256,config_sha256,created_at,expires_at)
 SELECT $1,$2,1,1,$3,$4,$5,repeat('d',64),n,n+interval '10 minutes' FROM t`, oldID, c.ConnectionID, verificationContext(c), a.snapshot.IdentitySHA256, a.snapshot.CapabilitiesSHA256); e != nil {
		t.Fatal(e)
	}
	if _, e := s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events ADD CONSTRAINT fixture_no_projection_expire CHECK (action <> 'desktop-verification.expired') NOT VALID`); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Projection(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrUnavailable) {
		t.Fatal("failed audit became successful expiry", e)
	}
	var status string
	if e := s.store.pool.QueryRow(ctx, `SELECT status FROM studio.desktop_verifications WHERE verification_id=$1`, oldID).Scan(&status); e != nil || status != "pending" {
		t.Fatal("failed audit left expiry", e)
	}
	if _, e := s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events DROP CONSTRAINT fixture_no_projection_expire`); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		p, e := s.Projection(ctx, "browser-fixture", c.ConnectionID)
		if e != nil || p.Verification.Status != "expired" {
			t.Fatal("expiry not persisted", e)
		}
		assertMaterialChecks(t, p, "expired", 0)
	}
	var n int
	if e := s.store.pool.QueryRow(ctx, `SELECT count(*) FROM studio.studio_events WHERE action='desktop-verification.expired'`).Scan(&n); e != nil || n != 1 {
		t.Fatal("read retried expiry audit", e)
	}
}

func TestMaterialProjectionCurrentEpochsAndConnectionInvalidation(t *testing.T) {
	for _, change := range []string{"identity", "capabilities", "connection"} {
		t.Run(change, func(t *testing.T) {
			s, a, _, _, c := verificationFixture(t)
			ctx := t.Context()
			v, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
			if e != nil {
				t.Fatal(e)
			}
			if _, _, e = s.AddLocalEvidence(ctx, "browser-fixture", c.ConnectionID, v.VerificationID, observationFixture()); e != nil {
				t.Fatal(e)
			}
			switch change {
			case "identity":
				a.snapshot.IdentitySHA256 = strings.Repeat("e", 64)
			case "capabilities":
				a.snapshot.CapabilitiesSHA256 = strings.Repeat("f", 64)
			case "connection":
				label := "Changed"
				if _, e = s.store.Update(ctx, "browser-fixture", id(), c.ConnectionID, 1, UpdateRequest{Label: &label}); e != nil {
					t.Fatal(e)
				}
			}
			p, e := s.Projection(ctx, "browser-fixture", c.ConnectionID)
			if e != nil || p.Verification.Status != "invalidated" {
				t.Fatal("old materials remained active", e)
			}
			assertMaterialChecks(t, p, "invalidated", 1)
			a.err = ErrUnavailable
			if _, e = s.Projection(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrUnavailable) {
				t.Fatal("cached state bypassed current authority", e)
			}
		})
	}
}

func TestMaterialProjectionIsolationAndDeletedTarget(t *testing.T) {
	s, _, _, b, c := verificationFixture(t)
	ctx := t.Context()
	original := b.identity
	for _, mutate := range []func(){func() { b.identity.SubjectID = id() }, func() { b.identity.OrganizationID = id() }} {
		mutate()
		if _, e := s.Projection(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrNotFound) {
			t.Fatal("cross-owner projection visible", e)
		}
		b.identity = original
	}
	for _, mutate := range []func(*Store){func(s *Store) { s.station = id() }, func(s *Store) { s.environment = "other" }} {
		otherStore := *s.store
		mutate(&otherStore)
		other := *s
		other.store = &otherStore
		if _, e := other.Projection(ctx, "browser-fixture", c.ConnectionID); e == nil {
			t.Fatal("cross-station/environment projection visible")
		}
	}
	if _, e := s.store.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 1); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Projection(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrNotFound) {
		t.Fatal("deleted connection visible", e)
	}
}

func TestMaterialProjectionAuthorityOutsideSinglePoolAndConcurrentChange(t *testing.T) {
	s, a, _, _, c := verificationFixture(t)
	ctx := t.Context()
	if _, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64)); e != nil {
		t.Fatal(e)
	}
	cfg := s.store.pool.Config()
	cfg.MaxConns = 1
	one, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer one.Close()
	copyStore := *s.store
	copyStore.pool = one
	copy := *s
	copy.store = &copyStore
	a.hook = func() {
		var n int
		if e := one.QueryRow(ctx, "SELECT 1").Scan(&n); e != nil || n != 1 {
			t.Fatal("authority called with pool lease retained", e)
		}
	}
	if _, e = copy.Projection(ctx, "browser-fixture", c.ConnectionID); e != nil {
		t.Fatal("single-pool projection failed", e)
	}
	a.hook = func() {
		label := "Concurrent"
		if _, e := s.store.Update(ctx, "browser-fixture", id(), c.ConnectionID, 1, UpdateRequest{Label: &label}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = copy.Projection(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrRevision) {
		t.Fatal("authority-time connection change was accepted", e)
	}
}

func TestMaterialProjectionFirstBatchRaceAndDeterministicLatest(t *testing.T) {
	s, a, _, _, c := verificationFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, e := s.store.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(context.Background())
	if _, e = s.connection(ctx, tx, BrowserIdentity{StationID: c.StationID, OrganizationID: c.OrganizationID, SubjectID: c.OwnerUserID}, c.ConnectionID, true); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := s.Projection(ctx, "browser-fixture", c.ConnectionID); done <- e }()
	// Observe the real blocked connection lock, not a timing assumption.
	for {
		var n int
		e = s.store.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'SELECT %studio.desktop_connections%FOR UPDATE'`).Scan(&n)
		if e != nil {
			t.Fatal(e)
		}
		if n > 0 {
			break
		}
		select {
		case e := <-done:
			t.Fatal("projection did not wait for connection lock", e)
		case <-ctx.Done():
			t.Fatal("projection lock not observed")
		case <-time.After(5 * time.Millisecond):
		}
	}
	const lower = "019b0000-0000-7000-8000-000000000001"
	const higher = "019b0000-0000-7000-8000-000000000002"
	if _, e = tx.Exec(ctx, `WITH t AS (SELECT clock_timestamp() n)
 INSERT INTO studio.desktop_verifications(verification_id,connection_id,connection_revision,authorization_epoch,context_sha256,identity_sha256,capabilities_sha256,config_sha256,created_at,expires_at)
 SELECT x.id::uuid,$1,1,1,$2,$3,$4,repeat('d',64),n,n+interval '10 minutes' FROM t CROSS JOIN unnest(ARRAY[$5::text,$6::text]) x(id)`, c.ConnectionID, verificationContext(c), a.snapshot.IdentitySHA256, a.snapshot.CapabilitiesSHA256, lower, higher); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	if e = <-done; !errors.Is(e, ErrUnavailable) {
		t.Fatal("concurrent first batch projected without authority snapshot", e)
	}
	p, e := s.Projection(ctx, "browser-fixture", c.ConnectionID)
	if e != nil || p.Verification == nil || p.Verification.VerificationID != higher {
		t.Fatal("equal-time batch selection was not deterministic", e)
	}
	assertMaterialChecks(t, p, "pending", 0)
}

func TestMaterialProjectionObservationBoundAndOrdering(t *testing.T) {
	s, _, _, _, c := verificationFixture(t)
	ctx := t.Context()
	v, e := s.Start(ctx, "browser-fixture", id(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	add := func(i int) {
		t.Helper()
		if _, e := s.store.pool.Exec(ctx, `INSERT INTO studio.desktop_observations(verification_id,observation_id,kind,evidence_ref,evidence_sha256,request_sha256,source,adapter_version,received_at)
 VALUES($1,$2,'installed',jsonb_build_object('store_id',$3::text,'artifact_id',$4::text,'version_id',$5::text),repeat('a',64),repeat('b',64),'local_reported','fixture-v1','2026-11-01T00:00:00Z')`, v.VerificationID, fmt.Sprintf("019b0000-0000-7000-8000-%012x", i), id(), id(), id()); e != nil {
			t.Fatal(e)
		}
	}
	for i := 63; i >= 0; i-- {
		add(i)
	}
	p, e := s.Projection(ctx, "browser-fixture", c.ConnectionID)
	if e != nil || len(p.Checks[0].Observations) != 64 || p.Checks[0].Status != "reported_unverified" {
		t.Fatal("exact bound rejected", e)
	}
	for i, o := range p.Checks[0].Observations {
		if o.ObservationID != fmt.Sprintf("019b0000-0000-7000-8000-%012x", i) {
			t.Fatal("equal-time materials not ordered deterministically")
		}
	}
	for _, check := range p.Checks[1:] {
		if check.Status != "pending" || len(check.Observations) != 0 {
			t.Fatal("one kind material promoted another check")
		}
	}
	add(64)
	if _, e = s.Projection(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrUnavailable) {
		t.Fatal("overflow silently truncated history", e)
	}
}
