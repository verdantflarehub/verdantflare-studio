package desktopconnection

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type browserEvidenceFixture struct {
	mu    sync.Mutex
	p     BrowserEvidenceIdentity
	err   error
	calls int
}

func (b *browserEvidenceFixture) ResolveBrowser(ctx context.Context, secret string) (BrowserIdentity, error) {
	p, e := b.ResolveEvidenceBrowser(ctx, secret)
	return p.BrowserIdentity, e
}
func (b *browserEvidenceFixture) ResolveEvidenceBrowser(_ context.Context, secret string) (BrowserEvidenceIdentity, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	if secret != "browser-fixture" {
		return BrowserEvidenceIdentity{}, ErrUnauthorized
	}
	return b.p, b.err
}

func newBrowserEvidenceFixture(t *testing.T) (*UploadRegistry, *browserEvidenceFixture, *uploadAuthorityFixture, Connection, project.ContentRef) {
	t.Helper()
	r, p, authority, auth := newUploadFixture(t)
	b := &browserEvidenceFixture{p: BrowserEvidenceIdentity{
		BrowserIdentity: BrowserIdentity{p.StationID, p.OrganizationID, p.SubjectID, "business_browser"},
		SessionID:       id(), MappingID: p.MappingID, MappingEpoch: p.MappingEpoch, ExpiresAt: time.Now().Add(time.Hour).UTC(),
	}}
	r.consumer.store.browser = b
	c, e := r.consumer.store.Get(t.Context(), "browser-fixture", p.ConnectionID)
	if e != nil {
		t.Fatal(e)
	}
	i := uploadIntentFixture()
	i.RequestSHA256 = strings.Repeat("b", 64)
	u, e := r.Begin(t.Context(), auth(), i)
	if e != nil {
		t.Fatal(e)
	}
	ref := uploadRefFixture()
	u, e = r.BindPrepared(t.Context(), auth(), u.RegistrationID, u.Revision, id(), ref)
	if e != nil {
		t.Fatal(e)
	}
	u, e = r.StartUploading(t.Context(), auth(), u.RegistrationID, u.Revision)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Complete(t.Context(), auth(), u.RegistrationID, u.Revision); e != nil {
		t.Fatal(e)
	}
	return r, b, authority, c, ref
}

func TestBrowserEvidenceUnmintedBoundary(t *testing.T) {
	r := &UploadRegistry{}
	for _, a := range []*BrowserEvidenceRead{nil, {}, {owner: r, principal: project.Principal{OrganizationID: id(), SubjectID: id(), RequestID: id()}, validUntil: time.Now().Add(time.Second)}} {
		if _, e := r.CheckBrowserEvidence(t.Context(), a); !errors.Is(e, ErrUnauthorized) {
			t.Fatal("unminted authorization accepted", e)
		}
		if a.SameRequestBinding(&BrowserEvidenceRead{}) || a.MatchesConnection(Connection{}) {
			t.Fatal("zero binding accepted")
		}
	}
	var empty *UploadRegistry
	if empty.ConnectionStore() != nil {
		t.Fatal("nil registry owns a store")
	}
}

func TestBrowserEvidenceOriginalRequestLeaseAndBinding(t *testing.T) {
	r, b, _, c, ref := newBrowserEvidenceFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rid := id()
	resolve := func(ctx context.Context, rid string) *BrowserEvidenceRead {
		a, e := r.ResolveBrowserEvidence(ctx, "browser-fixture", b.p.BrowserIdentity, c.ConnectionID, ref, rid)
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	a := resolve(ctx, rid)
	if _, e := r.CheckBrowserEvidence(ctx, a); e != nil || !a.MatchesConnection(c) || a.Principal().RequestID != rid {
		t.Fatal("returned lease already cancelled or wrong", e)
	}
	if !a.SameRequestBinding(resolve(ctx, rid)) {
		t.Fatal("same request changed binding")
	}
	if a.SameRequestBinding(resolve(ctx, id())) {
		t.Fatal("request ID rebound")
	}
	other, stop := context.WithCancel(ctx)
	defer stop()
	if a.SameRequestBinding(resolve(other, rid)) {
		t.Fatal("request lifetime rebound")
	}
	b.mu.Lock()
	b.p.ExpiresAt = b.p.ExpiresAt.Add(time.Second)
	b.mu.Unlock()
	if a.SameRequestBinding(resolve(ctx, rid)) {
		t.Fatal("session expiry extended")
	}
	b.mu.Lock()
	b.p.ExpiresAt = b.p.ExpiresAt.Add(-2 * time.Second)
	b.mu.Unlock()
	if !a.SameRequestBinding(resolve(ctx, rid)) {
		t.Fatal("shorter session refused")
	}
	bad := c
	bad.Revision++
	if a.MatchesConnection(bad) {
		t.Fatal("stale verification allowed")
	}
	a.validUntil = time.Now().Add(-time.Second)
	if _, e := r.CheckBrowserEvidence(ctx, a); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("expired lease accepted", e)
	}
	a = resolve(ctx, rid)
	cancel()
	if _, e := r.CheckBrowserEvidence(t.Context(), a); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("original cancellation ignored", e)
	}
}

func TestBrowserEvidenceRejectsUnownedMappingsAndUnknownRefsBeforeProject(t *testing.T) {
	r, b, authority, c, ref := newBrowserEvidenceFixture(t)
	original := b.p
	for name, mutate := range map[string]func(*BrowserEvidenceIdentity){
		"subject": func(p *BrowserEvidenceIdentity) { p.SubjectID = id() }, "organization": func(p *BrowserEvidenceIdentity) { p.OrganizationID = id() },
		"station": func(p *BrowserEvidenceIdentity) { p.StationID = id() }, "kind": func(p *BrowserEvidenceIdentity) { p.Kind = "business_mcp" },
		"mapping": func(p *BrowserEvidenceIdentity) { p.MappingID = id() }, "mapping-epoch": func(p *BrowserEvidenceIdentity) { p.MappingEpoch++ },
		"expired": func(p *BrowserEvidenceIdentity) { p.ExpiresAt = time.Now().Add(-time.Second) }, "session": func(p *BrowserEvidenceIdentity) { p.SessionID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			b.mu.Lock()
			b.p = original
			mutate(&b.p)
			b.mu.Unlock()
			authority.mu.Lock()
			before := authority.calls
			authority.mu.Unlock()
			if a, e := r.ResolveBrowserEvidence(t.Context(), "browser-fixture", original.BrowserIdentity, c.ConnectionID, ref, id()); e == nil || a != nil {
				t.Fatal("changed identity accepted")
			}
			authority.mu.Lock()
			after := authority.calls
			authority.mu.Unlock()
			if before != after {
				t.Fatal("unowned ref reached Project")
			}
		})
	}
	b.mu.Lock()
	b.p = original
	b.mu.Unlock()
	unknown := ref
	unknown.ArtifactID = id()
	for _, input := range []struct {
		connection string
		ref        project.ContentRef
	}{{id(), ref}, {c.ConnectionID, unknown}} {
		if a, e := r.ResolveBrowserEvidence(t.Context(), "browser-fixture", original.BrowserIdentity, input.connection, input.ref, id()); e == nil || a != nil {
			t.Fatal("unowned registration accepted")
		}
	}
}

func TestBrowserEvidenceFreshProjectRevocationAndSinglePool(t *testing.T) {
	r, b, authority, c, ref := newBrowserEvidenceFixture(t)
	ctx := t.Context()
	cfg := r.consumer.store.pool.Config()
	cfg.MaxConns = 1
	single, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(single.Close)
	r.consumer.store.pool = single
	authority.after = func() {
		var one int
		if e := single.QueryRow(ctx, "SELECT 1").Scan(&one); e != nil || one != 1 {
			t.Error("external authorization retained pool", e)
		}
	}
	if _, e = r.ResolveBrowserEvidence(ctx, "browser-fixture", b.p.BrowserIdentity, c.ConnectionID, ref, id()); e != nil {
		t.Fatal(e)
	}
	authority.err = project.ErrForbidden
	if _, e = r.ResolveBrowserEvidence(ctx, "browser-fixture", b.p.BrowserIdentity, c.ConnectionID, ref, id()); !errors.Is(e, ErrForbidden) {
		t.Fatal("Project revocation ignored", e)
	}
	authority.err = nil
	authority.after = func() { b.mu.Lock(); b.p.UserRevocationVersion++; b.mu.Unlock() }
	if _, e = r.ResolveBrowserEvidence(ctx, "browser-fixture", b.p.BrowserIdentity, c.ConnectionID, ref, id()); !errors.Is(e, ErrForbidden) {
		t.Fatal("in-flight identity change accepted", e)
	}
	authority.after = func() {
		label := "Changed during I/O"
		if _, e := r.consumer.store.Update(ctx, "browser-fixture", id(), c.ConnectionID, c.Revision, UpdateRequest{Label: &label}); e != nil {
			t.Error(e)
		}
	}
	if _, e = r.ResolveBrowserEvidence(ctx, "browser-fixture", b.p.BrowserIdentity, c.ConnectionID, ref, id()); !errors.Is(e, ErrForbidden) {
		t.Fatal("in-flight connection change accepted", e)
	}
}

func TestBrowserEvidenceIncompleteLegacyAndOversizeRegistration(t *testing.T) {
	r, b, authority, c, _ := newBrowserEvidenceFixture(t)
	ctx := t.Context()
	auth := func() *CredentialAuthorization {
		a, e := r.consumer.Resolve(ctx, "credential-fixture", c.ConnectionID, id())
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	for _, state := range []string{"prepared", "uploading", "legacy-completed", "oversize-completed", "empty-completed"} {
		t.Run(state, func(t *testing.T) {
			i := uploadIntentFixture()
			i.RequestSHA256 = strings.Repeat("b", 64)
			if state == "legacy-completed" {
				i.RequestSHA256 = ""
			}
			if state == "oversize-completed" {
				i.Size = 64<<10 + 1
			}
			if state == "empty-completed" {
				i.Size = 0
			}
			u, e := r.Begin(ctx, auth(), i)
			if e != nil {
				t.Fatal(e)
			}
			ref := uploadRefFixture()
			u, e = r.BindPrepared(ctx, auth(), u.RegistrationID, u.Revision, id(), ref)
			if e != nil {
				t.Fatal(e)
			}
			if state != "prepared" {
				u, e = r.StartUploading(ctx, auth(), u.RegistrationID, u.Revision)
				if e != nil {
					t.Fatal(e)
				}
			}
			if strings.HasSuffix(state, "completed") {
				if _, e = r.Complete(ctx, auth(), u.RegistrationID, u.Revision); e != nil {
					t.Fatal(e)
				}
			}
			authority.mu.Lock()
			before := authority.calls
			authority.mu.Unlock()
			if a, e := r.ResolveBrowserEvidence(ctx, "browser-fixture", b.p.BrowserIdentity, c.ConnectionID, ref, id()); e == nil || a != nil {
				t.Fatal("ineligible registration accepted")
			}
			authority.mu.Lock()
			after := authority.calls
			authority.mu.Unlock()
			if after != before {
				t.Fatal("ineligible registration reached Project")
			}
		})
	}
}
