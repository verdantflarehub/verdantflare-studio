package desktopconnection

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestConnectionListPaginationIsolationAndCurrentIdentity(t *testing.T) {
	s, b, intents, pool, r := newFixture(t)
	ctx := t.Context()
	var connections []Connection
	for i := 0; i < 5; i++ {
		r.DeviceID = id()
		c, e := s.Create(ctx, "browser-fixture", id(), r)
		if e != nil {
			t.Fatal(e)
		}
		connections = append(connections, c)
	}
	if _, e := s.Delete(ctx, "browser-fixture", id(), connections[1].ConnectionID, 1); e != nil {
		t.Fatal(e)
	}
	other, e := New(pool, s.station, s.origin, "other", b, intents)
	if e != nil {
		t.Fatal(e)
	}
	r.EnvironmentRef = "other"
	r.DeviceID = id()
	if _, e = other.Create(ctx, "browser-fixture", id(), r); e != nil {
		t.Fatal(e)
	}
	seen := map[string]bool{}
	cursor := ""
	firstCursor := ""
	for {
		page, e := s.List(ctx, "browser-fixture", cursor, 2)
		if e != nil {
			t.Fatal(e)
		}
		if len(page.Items) > 2 {
			t.Fatal("page bound ignored")
		}
		for _, c := range page.Items {
			if seen[c.ConnectionID] || c.DeletedAt != nil || c.EnvironmentRef != s.environment || c.OwnerUserID != b.identity.SubjectID {
				t.Fatal("pagination leaked, duplicated or returned deleted connection")
			}
			seen[c.ConnectionID] = true
		}
		if firstCursor == "" {
			firstCursor = page.NextCursor
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	if len(seen) != 4 || firstCursor == "" {
		t.Fatal("missing active owner records")
	}
	if _, e = s.List(ctx, "browser-fixture", firstCursor, 101); !errors.Is(e, ErrInvalid) {
		t.Fatal("unbounded page accepted")
	}
	if _, e = other.List(ctx, "browser-fixture", firstCursor, 2); !errors.Is(e, ErrInvalid) {
		t.Fatal("cross-environment cursor accepted")
	}
	original := b.identity
	for _, mutate := range []func(){func() { b.identity.SubjectID = id() }, func() { b.identity.OrganizationID = id() }} {
		mutate()
		if _, e = s.List(ctx, "browser-fixture", firstCursor, 2); !errors.Is(e, ErrInvalid) {
			t.Fatal("foreign cursor accepted")
		}
		page, e := s.List(ctx, "browser-fixture", "", 0)
		if e != nil || len(page.Items) != 0 {
			t.Fatal("foreign identity saw owner rows")
		}
		b.identity = original
	}
	b.err = ErrUnauthorized
	if _, e = s.List(ctx, "browser-fixture", firstCursor, 2); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("idempotent read skipped live identity")
	}
}

func textPointer(v string) *string { return &v }

func TestConnectionConditionalPatchAndDeletedRevocationVisibility(t *testing.T) {
	s, b, intents, pool, r := newFixture(t)
	ctx := t.Context()
	c, e := s.Create(ctx, "browser-fixture", id(), r)
	if e != nil {
		t.Fatal(e)
	}
	key := id()
	change := UpdateRequest{Label: textPointer("Renamed")}
	updated, e := s.Update(ctx, "browser-fixture", key, c.ConnectionID, 1, change)
	if e != nil || updated.Revision != 2 || updated.AuthorizationEpoch != 1 || updated.Label != "Renamed" {
		t.Fatal("label patch changed immutable context", e)
	}
	again, e := s.Update(ctx, "browser-fixture", key, c.ConnectionID, 1, change)
	if e != nil || again.Revision != 2 {
		t.Fatal("patch replay changed revision", e)
	}
	if _, e = s.Update(ctx, "browser-fixture", key, c.ConnectionID, 1, UpdateRequest{Label: textPointer("Different")}); !errors.Is(e, ErrIdempotency) {
		t.Fatal("same key changed body")
	}
	if _, e = s.Update(ctx, "browser-fixture", id(), c.ConnectionID, 1, change); !errors.Is(e, ErrRevision) {
		t.Fatal("stale patch overwrote connection")
	}
	if _, e = s.Update(ctx, "browser-fixture", id(), c.ConnectionID, 2, UpdateRequest{IntentID: textPointer(id())}); !errors.Is(e, ErrInvalid) {
		t.Fatal("partial release tuple accepted")
	}
	intents.err = ErrForbidden
	if _, e = s.Update(ctx, "browser-fixture", key, c.ConnectionID, 1, change); !errors.Is(e, ErrForbidden) {
		t.Fatal("idempotent replay bypassed withdrawn intent")
	}
	intents.err = nil
	// Existing configuration digest is a storage fixture, not an installation
	// result. A release change must stop displaying it as the new configuration.
	if _, e = pool.Exec(ctx, "UPDATE studio.desktop_connections SET config_sha256=$2,revision=revision+1 WHERE connection_id=$1", c.ConnectionID, strings.Repeat("c", 64)); e != nil {
		t.Fatal(e)
	}
	version := UpdateRequest{IntentID: textPointer(id()), ReleaseID: textPointer("release-2"), ManifestSHA256: textPointer(strings.Repeat("e", 64))}
	updated, e = s.Update(ctx, "browser-fixture", id(), c.ConnectionID, 3, version)
	if e != nil || updated.Revision != 4 || updated.ConfigSHA256 != nil || updated.ReleaseID != "release-2" || updated.AuthorizationEpoch != 1 || updated.DeviceID != c.DeviceID {
		t.Fatal("release patch did not invalidate old configuration", e)
	}
	b.identity.Kind = "administrator"
	if _, e = s.Update(ctx, "browser-fixture", id(), c.ConnectionID, 4, change); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("admin identity used as business browser")
	}
	b.identity.Kind = "business_browser"
	rev, e := s.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 4)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Get(ctx, "browser-fixture", c.ConnectionID); !errors.Is(e, ErrNotFound) {
		t.Fatal("deleted connection visible")
	}
	state, e := s.GetRevocation(ctx, "browser-fixture", rev.OperationID)
	if e != nil || state.OperationID != rev.OperationID || state.Status != "pending" || state.CheckedAt != nil {
		t.Fatal("deleted connection lost revocation recovery", e)
	}
	if _, e = s.Update(ctx, "browser-fixture", key, c.ConnectionID, 1, change); !errors.Is(e, ErrNotFound) {
		t.Fatal("old patch replay revived deleted connection")
	}
	for _, mutate := range []func(){func() { b.identity.SubjectID = id() }, func() { b.identity.OrganizationID = id() }} {
		original := b.identity
		mutate()
		if _, e = s.GetRevocation(ctx, "browser-fixture", rev.OperationID); !errors.Is(e, ErrNotFound) {
			t.Fatal("foreign revocation leaked")
		}
		b.identity = original
	}
}

func TestConnectionConcurrentConditionalPatches(t *testing.T) {
	s, _, _, pool, r := newFixture(t)
	ctx := t.Context()
	c, e := s.Create(ctx, "browser-fixture", id(), r)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, label := range []string{"First", "Second"} {
		wg.Add(1)
		go func(label string) {
			defer wg.Done()
			_, e := s.Update(ctx, "browser-fixture", id(), c.ConnectionID, 1, UpdateRequest{Label: &label})
			results <- e
		}(label)
	}
	wg.Wait()
	close(results)
	passed, conflicts := 0, 0
	for e := range results {
		if e == nil {
			passed++
		} else if errors.Is(e, ErrRevision) {
			conflicts++
		} else {
			t.Fatal(e)
		}
	}
	if passed != 1 || conflicts != 1 {
		t.Fatal("lost conditional write")
	}
	var revision, events int
	if e = pool.QueryRow(ctx, "SELECT revision FROM studio.desktop_connections WHERE connection_id=$1", c.ConnectionID).Scan(&revision); e != nil || revision != 2 {
		t.Fatal("revision advanced twice", e)
	}
	if e = pool.QueryRow(ctx, "SELECT count(*) FROM studio.studio_events WHERE action='desktop-connection.patch'").Scan(&events); e != nil || events != 1 {
		t.Fatal("patch audit duplicated", e)
	}
}

func TestConnectionMaintenanceInputBoundaries(t *testing.T) {
	s := &Store{station: "019aabb0-0000-7000-8000-000000000001", environment: "dev"}
	p := BrowserIdentity{s.station, "019aabb0-0000-7000-8000-000000000002", "019aabb0-0000-7000-8000-000000000003", "business_browser"}
	last := "019aabb0-0000-7000-8000-000000000004"
	cursor := s.encodeCursor(last, p)
	if got, e := s.decodeCursor(cursor, p); e != nil || got != last {
		t.Fatal("cursor round trip failed")
	}
	for _, raw := range []string{"bad!", cursor + "=", strings.Repeat("a", 513)} {
		if _, e := s.decodeCursor(raw, p); !errors.Is(e, ErrInvalid) {
			t.Fatal("malformed cursor accepted")
		}
	}
	c := Connection{DeviceID: "device", HostProductID: "workbuddy", ScopeID: "scope", EnvironmentRef: "dev", IntentID: last, ReleaseID: "release", ManifestSHA256: strings.Repeat("a", 64)}
	for _, r := range []UpdateRequest{{}, {IntentID: &last}, {Label: textPointer("bad\nlabel")}, {ReleaseID: textPointer("r2"), ManifestSHA256: textPointer(strings.Repeat("a", 64))}} {
		if _, ok := mergeUpdate(c, r); ok {
			t.Fatal("invalid patch shape accepted")
		}
	}
	if _, ok := mergeUpdate(c, UpdateRequest{Label: textPointer("")}); !ok {
		t.Fatal("empty neutral label refused")
	}
}
