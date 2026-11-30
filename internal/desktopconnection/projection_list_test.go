package desktopconnection

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func projectionSibling(t *testing.T, s *VerificationStore, c Connection) Connection {
	t.Helper()
	r := CreateRequest{c.IntentID, "device-" + id(), c.HostProductID, c.ScopeID, c.EnvironmentRef, c.ReleaseID, c.ManifestSHA256, "Sibling"}
	next, e := s.store.Create(t.Context(), "browser-fixture", id(), r)
	if e != nil {
		t.Fatal(e)
	}
	return next
}

func projectionBatch(t *testing.T, s *VerificationStore, c Connection) Verification {
	t.Helper()
	v, e := s.Start(t.Context(), "browser-fixture", id(), c.ConnectionID, c.Revision, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	return v
}

type listBrowserChangeFixture struct {
	original BrowserIdentity
	calls    int
	err      error
}

func (b *listBrowserChangeFixture) ResolveBrowser(context.Context, string) (BrowserIdentity, error) {
	b.calls++
	if b.calls == 1 {
		return b.original, nil
	}
	next := b.original
	next.SubjectID = id()
	return next, b.err
}

func TestMaterialListRechecksBrowserWithoutBatches(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprint(empty), func(t *testing.T) {
			s, _, _, b, c := verificationFixture(t)
			if empty {
				if _, e := s.store.Delete(t.Context(), "browser-fixture", id(), c.ConnectionID, 1); e != nil {
					t.Fatal(e)
				}
			}
			for _, failure := range []error{nil, ErrUnauthorized, ErrUnavailable} {
				browser := &listBrowserChangeFixture{original: b.identity, err: failure}
				copyStore := *s.store
				copyStore.browser = browser
				copy := *s
				copy.store = &copyStore
				page, e := copy.ListProjections(t.Context(), "browser-fixture", "", 20)
				want := ErrUnauthorized
				if errors.Is(failure, ErrUnavailable) {
					want = ErrUnavailable
				}
				if !errors.Is(e, want) || browser.calls != 2 || page.Items != nil || page.NextCursor != "" {
					t.Fatal("empty/pre-OAuth page retained prior identity", e)
				}
			}
		})
	}
}

func TestMaterialListBeforeOAuthPagingAndIsolation(t *testing.T) {
	s, a, _, b, first := verificationFixture(t)
	for range 2 {
		projectionSibling(t, s, first)
	}
	a.err = ErrUnavailable
	page, e := s.ListProjections(t.Context(), "browser-fixture", "", 2)
	if e != nil || len(page.Items) != 2 || page.NextCursor == "" {
		t.Fatal("pre-OAuth pagination failed", e)
	}
	for _, item := range page.Items {
		if item.Verification != nil {
			t.Fatal("invented verification")
		}
		assertMaterialChecks(t, item, "pending", 0)
	}
	second, e := s.ListProjections(t.Context(), "browser-fixture", page.NextCursor, 2)
	if e != nil || len(second.Items) != 1 || second.NextCursor != "" || second.Items[0].ConnectionID <= page.Items[1].ConnectionID {
		t.Fatal("cursor lost or duplicated an item", e)
	}
	original := b.identity
	for _, change := range []func(){func() { b.identity.SubjectID = id() }, func() { b.identity.OrganizationID = id() }} {
		change()
		if p, e := s.ListProjections(t.Context(), "browser-fixture", "", 2); e != nil || p.Items == nil || len(p.Items) != 0 || p.NextCursor != "" {
			t.Fatal("other identity inherited page", e)
		}
		if _, e := s.ListProjections(t.Context(), "browser-fixture", page.NextCursor, 2); !errors.Is(e, ErrInvalid) {
			t.Fatal("other identity inherited cursor", e)
		}
		b.identity = original
	}
	copyStore := *s.store
	copyStore.environment = "other"
	copy := *s
	copy.store = &copyStore
	if p, e := copy.ListProjections(t.Context(), "browser-fixture", "", 20); e != nil || len(p.Items) != 0 {
		t.Fatal("other environment inherited page", e)
	}
	if _, e := copy.ListProjections(t.Context(), "browser-fixture", page.NextCursor, 2); !errors.Is(e, ErrInvalid) {
		t.Fatal("other environment inherited cursor", e)
	}
	b.err = ErrUnauthorized
	if _, e := s.ListProjections(t.Context(), "browser-fixture", "", 2); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("no batches bypassed real identity", e)
	}
}

func TestMaterialListMixedLatestAndReportedOnly(t *testing.T) {
	s, _, _, _, c := verificationFixture(t)
	second := projectionSibling(t, s, c)
	third := projectionSibling(t, s, c)
	old := projectionBatch(t, s, second)
	if _, _, e := s.AddLocalEvidence(t.Context(), "browser-fixture", second.ConnectionID, old.VerificationID, observationFixture()); e != nil {
		t.Fatal(e)
	}
	latest := projectionBatch(t, s, second)
	v := projectionBatch(t, s, third)
	for _, kind := range []string{"installed", "loaded", "connected", "capabilities_ready"} {
		r := observationFixture()
		r.Kind = kind
		if _, _, e := s.AddLocalEvidence(t.Context(), "browser-fixture", third.ConnectionID, v.VerificationID, r); e != nil {
			t.Fatal(e)
		}
	}
	page, e := s.ListProjections(t.Context(), "browser-fixture", "", 20)
	if e != nil || len(page.Items) != 3 {
		t.Fatal("mixed page failed", e)
	}
	assertMaterialChecks(t, page.Items[0], "pending", 0)
	if page.Items[1].Verification == nil || page.Items[1].Verification.VerificationID != latest.VerificationID {
		t.Fatal("list selected old batch")
	}
	assertMaterialChecks(t, page.Items[1], "pending", 0)
	assertMaterialChecks(t, page.Items[2], "reported_unverified", 4)
}

func TestMaterialListMaximumAndInputBounds(t *testing.T) {
	s, _, _, _, c := verificationFixture(t)
	for range 100 {
		projectionSibling(t, s, c)
	}
	page, e := s.ListProjections(t.Context(), "browser-fixture", "", 100)
	if e != nil || len(page.Items) != 100 || page.NextCursor == "" {
		t.Fatal("maximum page failed", e)
	}
	last, e := s.ListProjections(t.Context(), "browser-fixture", page.NextCursor, 100)
	if e != nil || len(last.Items) != 1 || last.NextCursor != "" {
		t.Fatal("lookahead was lost", e)
	}
	for _, limit := range []int{-1, 101} {
		if _, e := s.ListProjections(t.Context(), "browser-fixture", "", limit); !errors.Is(e, ErrInvalid) {
			t.Fatal("invalid limit accepted", e)
		}
	}
	for _, cursor := range []string{"invalid", strings.Repeat("a", 513)} {
		if _, e := s.ListProjections(t.Context(), "browser-fixture", cursor, 20); !errors.Is(e, ErrInvalid) {
			t.Fatal("invalid cursor accepted", e)
		}
	}
}

func TestMaterialListAuditFailureRollsBackEntirePage(t *testing.T) {
	s, a, _, _, c := verificationFixture(t)
	second := projectionSibling(t, s, c)
	firstBatch := projectionBatch(t, s, c)
	secondBatch := projectionBatch(t, s, second)
	a.snapshot.CapabilitiesSHA256 = strings.Repeat("e", 64)
	ctx := t.Context()
	if _, e := s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events ADD CONSTRAINT fixture_fail_second_item CHECK (action <> 'desktop-verification.invalidated' OR resource_id <> '`+second.ConnectionID+`') NOT VALID`); e != nil {
		t.Fatal(e)
	}
	page, e := s.ListProjections(ctx, "browser-fixture", "", 20)
	if !errors.Is(e, ErrUnavailable) || page.Items != nil || page.NextCursor != "" {
		t.Fatal("failed last audit returned partial page", e)
	}
	for _, v := range []Verification{firstBatch, secondBatch} {
		var status string
		if e := s.store.pool.QueryRow(ctx, `SELECT status FROM studio.desktop_verifications WHERE verification_id=$1`, v.VerificationID).Scan(&status); e != nil || status != "pending" {
			t.Fatal("earlier item was independently committed", e)
		}
	}
	var count int
	if e := s.store.pool.QueryRow(ctx, `SELECT count(*) FROM studio.studio_events WHERE action='desktop-verification.invalidated'`).Scan(&count); e != nil || count != 0 {
		t.Fatal("failed page retained partial audit", e)
	}
	if _, e := s.store.pool.Exec(ctx, `ALTER TABLE studio.studio_events DROP CONSTRAINT fixture_fail_second_item`); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		page, e = s.ListProjections(ctx, "browser-fixture", "", 20)
		if e != nil || len(page.Items) != 2 {
			t.Fatal("page could not recover", e)
		}
		for _, item := range page.Items {
			assertMaterialChecks(t, item, "invalidated", 0)
		}
	}
	if e := s.store.pool.QueryRow(ctx, `SELECT count(*) FROM studio.studio_events WHERE action='desktop-verification.invalidated'`).Scan(&count); e != nil || count != 2 {
		t.Fatal("retry duplicated invalidation audits", e)
	}
}

func TestMaterialListAuthorityOutsideSinglePoolAndConcurrentChanges(t *testing.T) {
	for _, change := range []string{"none", "revision", "delete", "owner", "browser", "failure", "denied", "bad-snapshot", "cancel"} {
		t.Run(change, func(t *testing.T) {
			s, a, _, b, c := verificationFixture(t)
			second := projectionSibling(t, s, c)
			projectionBatch(t, s, second)
			cfg := s.store.pool.Config()
			cfg.MaxConns = 1
			one, e := pgxpool.NewWithConfig(t.Context(), cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer one.Close()
			copyStore := *s.store
			copyStore.pool = one
			copy := *s
			copy.store = &copyStore
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.hook = func() {
				var n int
				if e := one.QueryRow(ctx, "SELECT 1").Scan(&n); e != nil || n != 1 {
					t.Fatal("authority retained list rows, lease or lock", e)
				}
				switch change {
				case "revision":
					label := "Concurrent"
					_, e = s.store.Update(ctx, "browser-fixture", id(), c.ConnectionID, 1, UpdateRequest{Label: &label})
				case "delete":
					_, e = s.store.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 1)
				case "owner":
					_, e = one.Exec(ctx, `UPDATE studio.desktop_connections SET subject_id=$2 WHERE connection_id=$1`, c.ConnectionID, id())
					if e == nil {
						t.Fatal("immutable connection ownership changed")
					}
					e = nil // The production trigger rejects this change itself.
				case "browser":
					b.identity.SubjectID = id()
				case "cancel":
					cancel()
				}
				if e != nil {
					t.Fatal("concurrent fixture mutation failed", e)
				}
			}
			switch change {
			case "failure":
				a.err = ErrUnavailable
			case "denied":
				a.err = ErrForbidden
			case "bad-snapshot":
				a.snapshot.IdentitySHA256 = "bad"
			}
			page, e := copy.ListProjections(ctx, "browser-fixture", "", 20)
			if change == "none" || change == "owner" {
				if e != nil || len(page.Items) != 2 {
					t.Fatal("single-pool page failed", e)
				}
				if page.Items[0].OwnerUserID != c.OwnerUserID {
					t.Fatal("page lost immutable owner")
				}
				return
			}
			want := ErrUnavailable
			switch change {
			case "revision":
				want = ErrRevision
			case "delete":
				want = ErrNotFound
			case "browser", "denied":
				want = ErrUnauthorized
			}
			if !errors.Is(e, want) || page.Items != nil || page.NextCursor != "" {
				t.Fatal("concurrent or unavailable page not wholly rejected", e)
			}
		})
	}
}

func TestMaterialListFirstBatchRaceRollsBackEarlierItem(t *testing.T) {
	s, a, _, _, c := verificationFixture(t)
	second := projectionSibling(t, s, c)
	firstBatch := projectionBatch(t, s, c)
	a.snapshot.CapabilitiesSHA256 = strings.Repeat("e", 64)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, e := s.store.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(context.Background())
	if _, e = tx.Exec(ctx, `SELECT 1 FROM studio.desktop_connections WHERE connection_id=$1 FOR UPDATE`, second.ConnectionID); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := s.ListProjections(ctx, "browser-fixture", "", 20); done <- e }()
	for {
		var count int
		if e := s.store.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'SELECT %studio.desktop_connections%FOR UPDATE'`).Scan(&count); e != nil {
			t.Fatal(e)
		}
		if count > 0 {
			break
		}
		select {
		case e := <-done:
			t.Fatal("list did not wait for connection lock", e)
		case <-ctx.Done():
			t.Fatal("list connection lock not observed")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if _, e = tx.Exec(ctx, `WITH t AS (SELECT clock_timestamp() n)
 INSERT INTO studio.desktop_verifications(verification_id,connection_id,connection_revision,authorization_epoch,context_sha256,identity_sha256,capabilities_sha256,config_sha256,created_at,expires_at)
 SELECT $1,$2,1,1,$3,$4,$5,repeat('d',64),n,n+interval '10 minutes' FROM t`, id(), second.ConnectionID, verificationContext(second), a.snapshot.IdentitySHA256, a.snapshot.CapabilitiesSHA256); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	if e = <-done; !errors.Is(e, ErrUnavailable) {
		t.Fatal("first batch race omitted new material authority", e)
	}
	var status string
	if e = s.store.pool.QueryRow(ctx, `SELECT status FROM studio.desktop_verifications WHERE verification_id=$1`, firstBatch.VerificationID).Scan(&status); e != nil || status != "pending" {
		t.Fatal("later race committed earlier invalidation", e)
	}
	if page, e := s.ListProjections(ctx, "browser-fixture", "", 20); e != nil || len(page.Items) != 2 || page.Items[0].Verification.Status != "invalidated" || page.Items[1].Verification == nil {
		t.Fatal("race did not recover on fresh read", e)
	}
}

func TestMaterialListCorruptLastItemRollsBackEarlierItem(t *testing.T) {
	s, a, _, _, c := verificationFixture(t)
	second := projectionSibling(t, s, c)
	first := projectionBatch(t, s, c)
	v := projectionBatch(t, s, second)
	ctx := t.Context()
	for i := range 65 {
		if _, e := s.store.pool.Exec(ctx, `INSERT INTO studio.desktop_observations(verification_id,observation_id,kind,evidence_ref,evidence_sha256,request_sha256,source,adapter_version)
 VALUES($1,$2,'installed',jsonb_build_object('store_id',$3::text,'artifact_id',$4::text,'version_id',$5::text),repeat('a',64),repeat('b',64),'local_reported','fixture-v1')`, v.VerificationID, fmt.Sprintf("019b0000-0000-7000-8000-%012x", i), id(), id(), id()); e != nil {
			t.Fatal(e)
		}
	}
	a.snapshot.CapabilitiesSHA256 = strings.Repeat("f", 64)
	if p, e := s.ListProjections(ctx, "browser-fixture", "", 20); !errors.Is(e, ErrUnavailable) || p.Items != nil {
		t.Fatal("overflow became partial or truncated list", e)
	}
	var status string
	if e := s.store.pool.QueryRow(ctx, `SELECT status FROM studio.desktop_verifications WHERE verification_id=$1`, first.VerificationID).Scan(&status); e != nil || status != "pending" {
		t.Fatal("corrupt page committed earlier item", e)
	}
}
