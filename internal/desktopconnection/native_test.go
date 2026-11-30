package desktopconnection

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type nativeAuthorityFixture struct {
	target   NativeTarget
	identity NativeIdentity
	err      error
}

func (f *nativeAuthorityFixture) ResolveNativeEntry(context.Context, string) (NativeTarget, error) {
	return f.target, f.err
}
func (f *nativeAuthorityFixture) AuthorizeNative(context.Context, string, NativeTarget) (NativeIdentity, error) {
	i := f.identity
	i.CheckedAt = time.Now()
	i.ValidUntil = i.CheckedAt.Add(2 * time.Second)
	return i, f.err
}
func nativeFixture(t *testing.T) (*NativeConnections, *nativeAuthorityFixture, NativePreparation, string) {
	return nativeFixtureScope(t, WorkBuddyImageScope)
}

func nativeFixtureScope(t *testing.T, scope string) (*NativeConnections, *nativeAuthorityFixture, NativePreparation, string) {
	t.Helper()
	s, b, _, _, _ := newFixture(t)
	s.intents = nil
	a := &nativeAuthorityFixture{target: NativeTarget{StationID: s.station, OrganizationID: b.identity.OrganizationID, PublicOrigin: s.origin, EnvironmentRef: s.environment, ProviderRef: "fixture-provider", EntryRef: "workbuddy-default", ConfigSHA256: strings.Repeat("a", 64), HostProductID: "workbuddy", ScopeID: "workbuddy-b01-v1", ExpiresAt: time.Now().Add(time.Hour)}, identity: NativeIdentity{BrowserEvidenceIdentity: BrowserEvidenceIdentity{BrowserIdentity: b.identity, SessionID: id(), MappingID: id(), MappingEpoch: 1, UserRevocationVersion: 0, ExpiresAt: time.Now().Add(time.Hour)}, DirectoryRevision: "fixture-directory-1"}}
	a.target.ScopeID = scope
	n, e := NewNativeConnections(s, a)
	if e != nil {
		t.Fatal(e)
	}
	p, secret, e := n.Prepare(t.Context(), "workbuddy-default")
	if e != nil {
		t.Fatal(e)
	}
	return n, a, p, secret
}
func TestNativeCreationConcurrentReplayAndCurrentRevision(t *testing.T) {
	n, _, p, secret := nativeFixture(t)
	key := id()
	type result struct {
		c Connection
		e error
	}
	out := make(chan result, 6)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, _, e := n.Create(t.Context(), "explicit-browser-fixture", key, p.PreparationID, secret)
			out <- result{c, e}
		}()
	}
	wg.Wait()
	close(out)
	var c Connection
	for r := range out {
		if r.e != nil {
			t.Fatal(r.e)
		}
		if c.ConnectionID != "" && c.ConnectionID != r.c.ConnectionID {
			t.Fatal("duplicate native connection")
		}
		c = r.c
	}
	if c.ConnectionMode != NativeMCP || c.IntentID != "" || c.ReleaseID != "" || c.ManifestSHA256 != "" || c.NativePreparationID == nil || *c.NativePreparationID != p.PreparationID {
		t.Fatal("invented release or mode")
	}
	var count int
	if e := n.store.pool.QueryRow(t.Context(), `SELECT count(*) FROM studio.desktop_connections`).Scan(&count); e != nil || count != 1 {
		t.Fatal("non-atomic creation", e, count)
	}
	if e := n.store.pool.QueryRow(t.Context(), `SELECT count(*) FROM studio.studio_events WHERE action='desktop-connection.native-create'`).Scan(&count); e != nil || count != 1 {
		t.Fatal("non-atomic audit", e, count)
	}
	label := "My WorkBuddy"
	updated, e := n.store.Update(t.Context(), "fixture", id(), c.ConnectionID, c.Revision, UpdateRequest{Label: &label})
	if e != nil {
		t.Fatal("native label depended on release", e)
	}
	replay, hit, e := n.Create(t.Context(), "fixture", key, p.PreparationID, secret)
	if e != nil || !hit || replay.Revision != updated.Revision || replay.Label != label {
		t.Fatal("replayed stale response", e)
	}
	if _, _, e = n.Create(t.Context(), "fixture", id(), p.PreparationID, secret); !errors.Is(e, ErrIdempotency) {
		t.Fatal("consumed preparation accepted another key", e)
	}
}
func TestNativeRejectsBrowserIdentityTargetAndReleaseSubstitution(t *testing.T) {
	for _, scenario := range []string{"browser", "subject-kind", "organization", "station", "session-change", "mapping-change", "directory-change", "entry-drift", "no-identity", "authority-unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			n, a, p, secret := nativeFixture(t)
			key := id()
			if scenario == "session-change" || scenario == "mapping-change" || scenario == "directory-change" {
				if _, _, e := n.Create(t.Context(), "fixture", key, p.PreparationID, secret); e != nil {
					t.Fatal(e)
				}
			}
			switch scenario {
			case "browser":
				secret = strings.Repeat("b", 43)
			case "subject-kind":
				a.identity.Kind = "administrator"
			case "organization":
				a.identity.OrganizationID = id()
			case "station":
				a.identity.StationID = id()
			case "session-change":
				a.identity.SessionID = id()
			case "mapping-change":
				a.identity.MappingEpoch++
			case "directory-change":
				a.identity.DirectoryRevision = "new-current-revision"
			case "entry-drift":
				a.target.ConfigSHA256 = strings.Repeat("c", 64)
			case "no-identity":
				a.identity.SubjectID = ""
			case "authority-unavailable":
				a.err = ErrUnavailable
			}
			if _, _, e := n.Create(t.Context(), "fixture", key, p.PreparationID, secret); e == nil {
				t.Fatal("untrusted creation/replay accepted")
			}
		})
	}
	n, _, p, secret := nativeFixture(t)
	c, _, e := n.Create(t.Context(), "fixture", id(), p.PreparationID, secret)
	if e != nil {
		t.Fatal(e)
	}
	intent, release, manifest := id(), "fake-release", strings.Repeat("d", 64)
	if _, e = n.store.Update(t.Context(), "fixture", id(), c.ConnectionID, 1, UpdateRequest{IntentID: &intent, ReleaseID: &release, ManifestSHA256: &manifest}); !errors.Is(e, ErrInvalid) {
		t.Fatal("native release patch accepted", e)
	}
	if _, e = n.store.Create(t.Context(), "fixture", id(), CreateRequest{intent, "device", "workbuddy", "workbuddy-b01-v1", "dev", release, manifest, "Managed"}); !errors.Is(e, ErrUnavailable) {
		t.Fatal("managed accepted missing release authority", e)
	}
}
func TestNativeExpiryDeletionUniquenessAndModeGuards(t *testing.T) {
	n, a, p, secret := nativeFixture(t)
	// The fixture prepares in the past without weakening immutable runtime rows.
	if _, e := n.store.pool.Exec(t.Context(), `INSERT INTO studio.desktop_native_preparations(preparation_id,station_id,organization_id,environment_ref,provider_ref,entry_ref,entry_config_sha256,host_product_id,scope_id,device_id,browser_hash,created_at,expires_at)
 SELECT $1,$2,$3,'dev','fixture-provider','workbuddy-default',$4,'workbuddy','workbuddy-b01-v1','expired-device',$5,t-interval '6 minutes',t-interval '1 minute' FROM (SELECT clock_timestamp() AS t) stamp`, id(), a.target.StationID, a.target.OrganizationID, a.target.ConfigSHA256, nativeHash(secret)); e != nil {
		t.Fatal(e)
	}
	var expired string
	if e := n.store.pool.QueryRow(t.Context(), `SELECT preparation_id::text FROM studio.desktop_native_preparations WHERE device_id='expired-device'`).Scan(&expired); e != nil {
		t.Fatal(e)
	}
	if _, _, e := n.Create(t.Context(), "fixture", id(), expired, secret); !errors.Is(e, ErrPreparationExpired) {
		t.Fatal("expired preparation accepted", e)
	}
	key := id()
	c, _, e := n.Create(t.Context(), "fixture", key, p.PreparationID, secret)
	if e != nil {
		t.Fatal(e)
	}
	p2, s2, e := n.Prepare(t.Context(), "workbuddy-default")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = n.Create(t.Context(), "fixture", id(), p2.PreparationID, s2); !errors.Is(e, ErrExists) {
		t.Fatal("random device bypassed uniqueness", e)
	}
	for _, sql := range []string{`UPDATE studio.desktop_connections SET connection_mode='managed_install',intent_id='` + id() + `',release_id='fake',manifest_sha256=repeat('a',64),native_preparation_id=NULL,revision=revision+1 WHERE connection_id=$1`, `UPDATE studio.desktop_connections SET intent_id='` + id() + `',revision=revision+1 WHERE connection_id=$1`} {
		if _, e = n.store.pool.Exec(t.Context(), sql, c.ConnectionID); e == nil {
			t.Fatal("connection invariant bypassed")
		}
	}
	if _, e = n.store.pool.Exec(t.Context(), `UPDATE studio.desktop_native_preparations SET status='prepared',revision=revision+1 WHERE preparation_id=$1`, p.PreparationID); e == nil {
		t.Fatal("consumption resurrected")
	}
	if _, e = n.store.Delete(t.Context(), "fixture", id(), c.ConnectionID, 1); e != nil {
		t.Fatal(e)
	}
	if _, _, e = n.Create(t.Context(), "fixture", key, p.PreparationID, secret); !errors.Is(e, ErrNotFound) {
		t.Fatal("deleted connection replayed", e)
	}
}
func TestNativeLegacyPaginationAndVerificationAnchors(t *testing.T) {
	n, _, p, secret := nativeFixture(t)
	c, _, e := n.Create(t.Context(), "fixture", id(), p.PreparationID, secret)
	if e != nil {
		t.Fatal(e)
	}
	legacy, e := n.store.List(t.Context(), "fixture", "", 1)
	if e != nil || len(legacy.Items) != 0 {
		t.Fatal("native row leaked to v1", e)
	}
	union, e := n.store.ListAll(t.Context(), "fixture", "", 1)
	if e != nil || len(union.Items) != 1 {
		t.Fatal("v2 missing native", e)
	}
	digest := verificationContext(c)
	changed := c
	changed.ScopeID = "expanded-scope"
	if digest == verificationContext(changed) {
		t.Fatal("scope not anchored")
	}
	other := id()
	changed = c
	changed.NativePreparationID = &other
	if digest == verificationContext(changed) {
		t.Fatal("preparation not anchored")
	}
	changed = c
	changed.ConnectionMode = ManagedInstall
	if digest == verificationContext(changed) {
		t.Fatal("mode not anchored")
	}
}

func TestNativeFailedAuditRollsBackConsumptionAndCanRetryOriginalOperation(t *testing.T) {
	n, _, p, secret := nativeFixture(t)
	key := id()
	if _, e := n.store.pool.Exec(t.Context(), `CREATE FUNCTION studio.native_audit_failure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='desktop-connection.native-create' THEN RAISE EXCEPTION 'explicit audit failure fixture'; END IF; RETURN NEW; END $$; CREATE TRIGGER native_audit_failure BEFORE INSERT ON studio.studio_events FOR EACH ROW EXECUTE FUNCTION studio.native_audit_failure()`); e != nil {
		t.Fatal(e)
	}
	if _, _, e := n.Create(t.Context(), "fixture", key, p.PreparationID, secret); !errors.Is(e, ErrUnavailable) {
		t.Fatal("audit failure committed", e)
	}
	var count int
	var state string
	if e := n.store.pool.QueryRow(t.Context(), `SELECT count(*) FROM studio.desktop_connections`).Scan(&count); e != nil || count != 0 {
		t.Fatal("orphan connection", e)
	}
	if e := n.store.pool.QueryRow(t.Context(), `SELECT status FROM studio.desktop_native_preparations WHERE preparation_id=$1`, p.PreparationID).Scan(&state); e != nil || state != "prepared" {
		t.Fatal("failed operation consumed preparation", e)
	}
	if e := n.store.pool.QueryRow(t.Context(), `SELECT count(*) FROM studio.desktop_idempotency`).Scan(&count); e != nil || count != 0 {
		t.Fatal("failed operation left replay record", e)
	}
	if _, e := n.store.pool.Exec(t.Context(), `DROP TRIGGER native_audit_failure ON studio.studio_events`); e != nil {
		t.Fatal(e)
	}
	if _, hit, e := n.Create(t.Context(), "fixture", key, p.PreparationID, secret); e != nil || hit {
		t.Fatal("original failed operation not recoverable", e)
	}
}
func TestNativeMixedModePaginationFiltersBeforeLookahead(t *testing.T) {
	n, _, p, secret := nativeFixture(t)
	if _, _, e := n.Create(t.Context(), "fixture", id(), p.PreparationID, secret); e != nil {
		t.Fatal(e)
	}
	n.store.intents = &intentFixture{}
	for _, device := range []string{"managed-one", "managed-two"} {
		if _, e := n.store.Create(t.Context(), "fixture", id(), CreateRequest{id(), device, "workbuddy", "workbuddy-b01-v1", "dev", "fixed-release", strings.Repeat("a", 64), "Managed"}); e != nil {
			t.Fatal(e)
		}
	}
	first, e := n.store.List(t.Context(), "fixture", "", 1)
	if e != nil || len(first.Items) != 1 || first.Items[0].ConnectionMode != ManagedInstall || first.NextCursor == "" {
		t.Fatal("v1 native lookahead leaked", e)
	}
	second, e := n.store.List(t.Context(), "fixture", first.NextCursor, 1)
	if e != nil || len(second.Items) != 1 || second.Items[0].ConnectionMode != ManagedInstall || second.NextCursor != "" || first.Items[0].ConnectionID == second.Items[0].ConnectionID {
		t.Fatal("v1 missing managed page", e)
	}
	union, e := n.store.ListAll(t.Context(), "fixture", "", 1)
	if e != nil || !strings.HasPrefix(union.NextCursor, "v2.") {
		t.Fatal("v2 cursor", e)
	}
	if _, e = n.store.List(t.Context(), "fixture", union.NextCursor, 1); !errors.Is(e, ErrInvalid) {
		t.Fatal("v2 cursor reused by v1", e)
	}
	if _, e = n.store.ListAll(t.Context(), "fixture", first.NextCursor, 1); !errors.Is(e, ErrInvalid) {
		t.Fatal("v1 cursor reused by v2", e)
	}
	seen := map[string]bool{union.Items[0].ConnectionID: true}
	for union.NextCursor != "" {
		union, e = n.store.ListAll(t.Context(), "fixture", union.NextCursor, 1)
		if e != nil || len(union.Items) != 1 || seen[union.Items[0].ConnectionID] {
			t.Fatal("union page omitted/duplicated record", e)
		}
		seen[union.Items[0].ConnectionID] = true
	}
	if len(seen) != 3 {
		t.Fatal("union incomplete")
	}
}
