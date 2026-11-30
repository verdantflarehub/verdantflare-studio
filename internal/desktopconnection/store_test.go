package desktopconnection

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
)

type browserFixture struct {
	mu       sync.Mutex
	identity BrowserIdentity
	err      error
	calls    int
}

func (b *browserFixture) ResolveBrowser(context.Context, string) (BrowserIdentity, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	return b.identity, b.err
}

type intentFixture struct {
	mu    sync.Mutex
	err   error
	calls int
}

func (b *intentFixture) CheckIntent(context.Context, BrowserIdentity, CreateRequest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	return b.err
}
func id() string { return uuid.Must(uuid.NewV7()).String() }
func newFixture(t *testing.T) (*Store, *browserFixture, *intentFixture, *pgxpool.Pool, CreateRequest) {
	t.Helper()
	pool := testdb.New(t)
	if e := migrations.Apply(t.Context(), pool); e != nil {
		t.Fatal(e)
	}
	browser := &browserFixture{identity: BrowserIdentity{id(), id(), id(), "business_browser"}}
	intent := &intentFixture{}
	s, e := New(pool, browser.identity.StationID, "https://studio.example.invalid", "dev", browser, intent)
	if e != nil {
		t.Fatal(e)
	}
	r := CreateRequest{id(), strings.Repeat("a", 32), "workbuddy", strings.Repeat("b", 32), "dev", "release-1", strings.Repeat("d", 64), "Desktop"}
	return s, browser, intent, pool, r
}

func TestConnectionConfigAndInputBoundaries(t *testing.T) {
	for _, origin := range []string{"http://studio.example.invalid", "https://127.0.0.1", "https://2130706433", "https://0x7f000001", "https://studio.example.invalid:443", "https://studio.example.invalid/", "https://user@studio.example.invalid", "https://studio.example.invalid?", "https://Studio.example.invalid", "https://studio.example.invalid\\@other.invalid", "https://studio.example.invalid:"} {
		if validOrigin(origin) {
			t.Fatal("uncontrolled origin accepted")
		}
	}
	if !validOrigin("https://studio.example.invalid") || !validOrigin("https://studio.example.invalid:8443") {
		t.Fatal("controlled HTTPS origin refused")
	}
	r := CreateRequest{id(), "a", "workbuddy", "b", "dev", "r1", strings.Repeat("d", 64), "Desktop"}
	if !validCreate(r) {
		t.Fatal("valid target refused")
	}
	for _, mutate := range []func(*CreateRequest){func(r *CreateRequest) { r.DeviceID = "/private/device" }, func(r *CreateRequest) { r.ScopeID = "../scope" }, func(r *CreateRequest) { r.ManifestSHA256 = strings.Repeat("A", 64) }, func(r *CreateRequest) { r.Label = "line\nsecret" }, func(r *CreateRequest) { r.HostProductID = "unknown" }} {
		bad := r
		mutate(&bad)
		if validCreate(bad) {
			t.Fatal("invalid target accepted")
		}
	}
}

func TestConnectionCreationIsolationIdempotencyAndCurrentAuthority(t *testing.T) {
	s, b, intents, pool, r := newFixture(t)
	ctx := t.Context()
	key := id()
	c, e := s.Create(ctx, "browser-fixture", key, r)
	if e != nil {
		t.Fatal(e)
	}
	if c.Revision != 1 || c.AuthorizationEpoch != 1 || c.ConfigSHA256 != nil || c.DeletedAt != nil || c.ConnectionID == r.IntentID {
		t.Fatal("creation forged installed state or reused client ID")
	}
	again, e := s.Create(ctx, "browser-fixture", key, r)
	if e != nil || again.ConnectionID != c.ConnectionID || again.Revision != 1 {
		t.Fatal("create replay diverged", e)
	}
	r.Label = "Other"
	if _, e = s.Create(ctx, "browser-fixture", key, r); !errors.Is(e, ErrIdempotency) {
		t.Fatal("same key different request accepted", e)
	}
	r.Label = "Desktop"
	if _, e = s.Create(ctx, "browser-fixture", id(), r); !errors.Is(e, ErrExists) {
		t.Fatal("duplicate active target accepted", e)
	}
	if got, e := s.Get(ctx, "browser-fixture", c.ConnectionID); e != nil || got.ConnectionID != c.ConnectionID {
		t.Fatal("owner read refused", e)
	}
	original := b.identity
	b.identity.SubjectID = id()
	if _, e = s.Get(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrNotFound) {
		t.Fatal("cross-owner read escaped", e)
	}
	if _, e = s.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 1); !errors.Is(e, ErrNotFound) {
		t.Fatal("cross-owner delete escaped", e)
	}
	b.identity = original
	b.identity.OrganizationID = id()
	if _, e = s.Get(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrNotFound) {
		t.Fatal("cross-org read escaped", e)
	}
	b.identity = original
	b.identity.Kind = "admin"
	if _, e = s.Create(ctx, "admin-fixture", key, r); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("administrator replay substituted for business identity", e)
	}
	b.identity = original
	b.err = ErrUnavailable
	if _, e = s.Create(ctx, "browser-fixture", key, r); !errors.Is(e, ErrUnavailable) {
		t.Fatal("cached success bypassed current browser authority", e)
	}
	b.err = nil
	intents.err = ErrForbidden
	if _, e = s.Create(ctx, "browser-fixture", key, r); !errors.Is(e, ErrForbidden) {
		t.Fatal("replay bypassed withdrawn intent", e)
	}
	intents.err = nil
	var count int
	if e = pool.QueryRow(ctx, "SELECT count(*) FROM studio.desktop_connections").Scan(&count); e != nil || count != 1 {
		t.Fatal("failed request changed connection store", e)
	}
	disabled, e := New(pool, s.station, s.origin, s.environment, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = disabled.Create(ctx, "anything", id(), r); !errors.Is(e, ErrUnavailable) {
		t.Fatal("missing real authority fell back", e)
	}
}

func TestConnectionConcurrentCreationAndDeletionOutbox(t *testing.T) {
	s, _, _, pool, r := newFixture(t)
	ctx := t.Context()
	key := id()
	const concurrency = 8
	results := make(chan Connection, concurrency)
	failures := make(chan error, concurrency)
	var wg sync.WaitGroup
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, e := s.Create(ctx, "browser-fixture", key, r)
			if e != nil {
				failures <- e
			} else {
				results <- c
			}
		}()
	}
	wg.Wait()
	close(results)
	close(failures)
	for e := range failures {
		t.Fatal("concurrent create failed", e)
	}
	var c Connection
	for v := range results {
		if c.ConnectionID != "" && c.ConnectionID != v.ConnectionID {
			t.Fatal("concurrent retry created multiple connections")
		}
		c = v
	}
	if c.ConnectionID == "" {
		t.Fatal("no concurrent result")
	}
	if _, e := s.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 2); !errors.Is(e, ErrRevision) {
		t.Fatal("stale condition overwrote connection", e)
	}
	deleteKey := id()
	out, e := s.Delete(ctx, "browser-fixture", deleteKey, c.ConnectionID, 1)
	if e != nil || out.Status != "pending" || out.Revision != 2 || out.AuthorizationEpoch != 2 {
		t.Fatal("delete did not persist pending revoke and advance epoch", e)
	}
	again, e := s.Delete(ctx, "browser-fixture", deleteKey, c.ConnectionID, 1)
	if e != nil || again != out {
		t.Fatal("delete retry created second operation", e)
	}
	if _, e = s.Delete(ctx, "browser-fixture", deleteKey, c.ConnectionID, 2); !errors.Is(e, ErrIdempotency) {
		t.Fatal("delete retry changed condition", e)
	}
	if _, e = s.Get(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrNotFound) {
		t.Fatal("deleted connection visible to ordinary read", e)
	}
	if _, e = s.Create(ctx, "browser-fixture", key, r); !errors.Is(e, ErrNotFound) {
		t.Fatal("old create replay resurrected connection", e)
	}
	current, e := s.CurrentContext(ctx, c.ConnectionID)
	if e != nil || current.Status != "deleted" || current.AuthorizationEpoch != 2 || current.Revision != 2 {
		t.Fatal("context served cached active connection", e)
	}
	var operations, events int
	if e = pool.QueryRow(ctx, "SELECT count(*) FROM studio.desktop_credential_outbox WHERE operation_id=$1 AND connection_id=$2 AND authorization_epoch=2", out.OperationID, c.ConnectionID).Scan(&operations); e != nil || operations != 1 {
		t.Fatal("delete/outbox atomic record missing", e)
	}
	if e = pool.QueryRow(ctx, "SELECT count(*) FROM studio.studio_events WHERE resource_id=$1", c.ConnectionID).Scan(&events); e != nil || events != 2 {
		t.Fatal("duplicate or missing audit", e)
	}
	for _, q := range []string{"UPDATE studio.desktop_connections SET deleted_at=NULL,revision=3 WHERE connection_id=$1", "UPDATE studio.desktop_connections SET subject_id='" + id() + "',revision=3 WHERE connection_id=$1"} {
		if _, e = pool.Exec(ctx, q, c.ConnectionID); e == nil {
			t.Fatal("database allowed immutable/revival update")
		}
	}
	fresh, e := s.Create(ctx, "browser-fixture", id(), r)
	if e != nil || fresh.ConnectionID == c.ConnectionID {
		t.Fatal("new explicit connection reused tombstone ID", e)
	}
	if _, e = s.CurrentContext(ctx, id()); !errors.Is(e, ErrForbidden) {
		t.Fatal("missing connection disclosed lookup detail", e)
	}
	other, e := New(pool, id(), s.origin, s.environment, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = other.CurrentContext(ctx, fresh.ConnectionID); !errors.Is(e, ErrForbidden) {
		t.Fatal("internal context crossed Station", e)
	}
	// Force a downstream outbox error, proving the connection update rolls back.
	if _, e = pool.Exec(ctx, "ALTER TABLE studio.desktop_credential_outbox ADD CONSTRAINT fixture_refuse CHECK (authorization_epoch<2) NOT VALID"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Delete(ctx, "browser-fixture", id(), fresh.ConnectionID, 1); !errors.Is(e, ErrUnavailable) {
		t.Fatal("failed outbox insertion reported success", e)
	}
	if got, e := s.Get(ctx, "browser-fixture", fresh.ConnectionID); e != nil || got.Revision != 1 || got.DeletedAt != nil {
		t.Fatal("failed outbox partially deleted connection", e)
	}
}
