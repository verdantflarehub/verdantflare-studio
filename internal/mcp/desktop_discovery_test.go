package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestDiscoveringDesktopBoundaryCancellation(t *testing.T) {
	if _, err := NewDiscoveringDesktop(nil, nil, nil, DesktopPolicy{}, DesktopImagePolicy{}); !errors.Is(err, project.ErrInvalid) {
		t.Fatal("missing construction dependencies", err)
	}
	d := &DiscoveringDesktop{gate: make(chan struct{}, 1)}
	d.gate <- struct{}{} // Another construction holds the gate.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := d.ready(ctx); done <- err }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, project.ErrDependency) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled caller waited for the compilation gate")
	}
	if len(d.gate) != 1 || d.compiled != nil {
		t.Fatal("cancelled request changed existing construction")
	}
	if _, err := d.ready(nil); !errors.Is(err, project.ErrDependency) {
		t.Fatal("nil context")
	}
	if _, err := desktopRequestIdentity(nil, nil, nil, nil); !errors.Is(err, project.ErrForbidden) {
		t.Fatal("nil identity boundary")
	}
}

// Exercise the compilation gate under -race without a socket or database.
// Zero identity adapters below are never queried or treated as authorization.
func TestDiscoveringDesktopBoundaryConcurrentCompilation(t *testing.T) {
	desktopSplitCredentials(t)
	g := &Gateway{httpClient: &http.Client{}, services: desktopRegistrations(t)}
	base := desktopBuild(t, g, &desktopconnection.CredentialConsumer{}, &desktopconnection.UploadRegistry{})
	d := &DiscoveringDesktop{gateway: g, consumer: base.consumer, artifact: base.artifact, policy: base.policy, image: base.image.policy, gate: make(chan struct{}, 1)}
	const workers = 12
	results := make(chan *Desktop, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			compiled, err := d.ready(t.Context())
			if err != nil {
				t.Error(err)
			}
			results <- compiled
		}()
	}
	wg.Wait()
	close(results)
	for compiled := range results {
		if compiled == nil || compiled != d.compiled {
			t.Fatal("concurrent callers received different compiled schemas")
		}
	}
	complete := g.services
	replaceDiscoveringDirectory(g, map[string]ServiceRegistration{})
	if _, err := d.ready(t.Context()); !errors.Is(err, project.ErrDependency) {
		t.Fatal("cache masked removed directory", err)
	}
	replaceDiscoveringDirectory(g, complete)
	if compiled, err := d.ready(t.Context()); err != nil || compiled != d.compiled {
		t.Fatal("exact directory recovery", err)
	}
}

func discoveringFixture(t *testing.T, f *desktopImageFixture, handler http.HandlerFunc) (*DiscoveringDesktop, *Gateway, *Desktop) {
	t.Helper()
	base, g := desktopPeer(t, f, handler)
	d, err := NewDiscoveringDesktop(g, f.consumer, base.artifact, base.policy, base.image.policy)
	if err != nil {
		t.Fatal(err)
	}
	return d, g, base
}

func replaceDiscoveringDirectory(g *Gateway, registrations map[string]ServiceRegistration) {
	g.mu.Lock()
	g.services = registrations
	g.mu.Unlock()
}

// PostgreSQL is real; identity, release and downstream HTTPS are explicit
// protocol fixtures. This is runtime composition, never desktop acceptance.
func TestDiscoveringDesktopTLSColdStartAndRecovery(t *testing.T) {
	f := newDesktopImageFixture(t)
	var calls atomic.Int32
	d, g, _ := discoveringFixture(t, f, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-User-Id") != f.identity.SubjectID || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("s", 32) {
			t.Error("ordinary identity or service credential lost")
		}
		w.WriteHeader(403)
		imageReply(w, r, json.RawMessage(`{"content":[{"type":"text","text":"denied"}],"structuredContent":{"code":"PERMISSION_DENIED","extension":9007199254740993},"isError":true}`))
	})
	complete := g.services
	replaceDiscoveringDirectory(g, map[string]ServiceRegistration{})
	a, err := d.Resolve(t.Context(), "synthetic-external-token", f.connection.ConnectionID, f.requestID)
	if err != nil || a == nil || d.CredentialConsumer() != f.consumer || d.StationID() != f.connection.StationID || d.PublicOrigin() != f.store.PublicOrigin() {
		t.Fatal("identity must work independently of directory readiness", err)
	}
	if _, err := d.Check(t.Context(), f.resolve, a); !errors.Is(err, project.ErrDependency) {
		t.Fatal("cold check accepted", err)
	}
	if _, err := d.Tools(t.Context(), f.resolve); !errors.Is(err, project.ErrDependency) {
		t.Fatal("cold tools accepted", err)
	}
	if value, status, err := d.Call(t.Context(), f.resolve, "project.list", []byte(`{}`)); value != nil || status != 503 || !errors.Is(err, project.ErrDependency) {
		t.Fatal("cold dispatch", status, err)
	}
	if d.compiled != nil || calls.Load() != 0 {
		t.Fatal("failed compilation was cached or dispatched")
	}
	replaceDiscoveringDirectory(g, complete)
	tools, err := d.Tools(t.Context(), f.resolve)
	if err != nil || !exactLegacyDesktopDirectory(tools) || d.compiled == nil {
		t.Fatal("discovery did not recover", len(tools), err)
	}
	for _, tool := range tools {
		tool.InputSchema["client_mutation"] = true
	}
	if _, err := d.Check(t.Context(), f.resolve, a); err != nil {
		t.Fatal("caller changed cached schemas", err)
	}
	for _, name := range []string{"project.create", "world.delete", "artifact.delete", "image.hidden"} {
		if _, _, err := d.Call(t.Context(), f.resolve, name, []byte(`{}`)); !errors.Is(err, project.ErrForbidden) {
			t.Fatal("hidden tool admitted", name, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("hidden tool reached downstream")
	}
	value, status, err := d.Call(t.Context(), f.resolve, "project.list", []byte(`{}`))
	raw, _ := json.Marshal(value)
	if err != nil || status != 403 || !strings.Contains(string(raw), "9007199254740993") || !strings.Contains(string(raw), `"isError":true`) || calls.Load() != 1 {
		t.Fatal("original business error or single-dispatch semantics lost", status, err)
	}
}

func TestDiscoveringDesktopTLSFixedPolicyAndDrift(t *testing.T) {
	f := newDesktopImageFixture(t)
	d, g, base := discoveringFixture(t, f, func(http.ResponseWriter, *http.Request) { t.Error("directory tests must not dispatch") })
	complete := g.services
	wrong := desktopRegistrations(t)
	r := wrong["world"]
	r.Version = "0.2.0"
	wrong["world"] = r
	replaceDiscoveringDirectory(g, wrong)
	if _, err := d.Tools(t.Context(), f.resolve); !errors.Is(err, project.ErrDependency) || d.compiled != nil {
		t.Fatal("learned unapproved version", err)
	}
	wrong = desktopRegistrations(t)
	for i := range wrong["image"].Tools {
		if wrong["image"].Tools[i].Name == "image.create" {
			wrong["image"].Tools[i].Description += " changed"
		}
	}
	replaceDiscoveringDirectory(g, wrong)
	if _, err := d.Tools(t.Context(), f.resolve); !errors.Is(err, project.ErrDependency) || d.compiled != nil {
		t.Fatal("learned unapproved schema", err)
	}
	replaceDiscoveringDirectory(g, complete)
	if _, err := d.Tools(t.Context(), f.resolve); err != nil {
		t.Fatal("approved directory did not recover", err)
	}
	compiled := d.compiled
	for _, absent := range []string{"project", "world", "artifact", "image"} {
		partial := make(map[string]ServiceRegistration)
		for domain, registration := range complete {
			if domain != absent {
				partial[domain] = registration
			}
		}
		replaceDiscoveringDirectory(g, partial)
		if _, err := d.Tools(t.Context(), f.resolve); !errors.Is(err, project.ErrDependency) {
			t.Fatal("cached success masked missing directory", absent, err)
		}
	}
	replaceDiscoveringDirectory(g, wrong)
	if _, err := d.Tools(t.Context(), f.resolve); !errors.Is(err, project.ErrDependency) {
		t.Fatal("cached success masked schema drift", err)
	}
	replaceDiscoveringDirectory(g, complete)
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", "")
	if _, err := d.Tools(t.Context(), f.resolve); !errors.Is(err, project.ErrDependency) {
		t.Fatal("cached success masked missing credential", err)
	}
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	if _, err := d.Tools(t.Context(), f.resolve); err != nil || d.compiled != compiled {
		t.Fatal("approved configuration did not recover existing schema", err)
	}
	for _, p := range []DesktopPolicy{{}, {Project: base.policy.Project, World: base.policy.World, Artifact: DesktopDomainPolicy{Version: "0.1.0", ToolsSHA256: "bad"}}} {
		if _, err := NewDiscoveringDesktop(g, f.consumer, base.artifact, p, base.image.policy); !errors.Is(err, project.ErrInvalid) {
			t.Fatal("invalid controlled pins accepted", err)
		}
	}
	foreign := newDesktopImageFixture(t)
	if _, err := NewDiscoveringDesktop(g, foreign.consumer, base.artifact, base.policy, base.image.policy); !errors.Is(err, project.ErrInvalid) {
		t.Fatal("cross-consumer Artifact binding accepted", err)
	}
}

func TestDiscoveringDesktopTLSIdentityBeforeDirectoryAndBinding(t *testing.T) {
	f := newDesktopImageFixture(t)
	d, g, _ := discoveringFixture(t, f, func(http.ResponseWriter, *http.Request) { t.Error("denied identity dispatched") })
	complete := g.services
	replaceDiscoveringDirectory(g, map[string]ServiceRegistration{})
	for _, op := range []func(DesktopArtifactIdentity) error{
		func(resolve DesktopArtifactIdentity) error { _, err := d.Check(t.Context(), resolve, nil); return err },
		func(resolve DesktopArtifactIdentity) error { _, err := d.Tools(t.Context(), resolve); return err },
		func(resolve DesktopArtifactIdentity) error {
			_, _, err := d.Call(t.Context(), resolve, "project.list", []byte(`{}`))
			return err
		},
	} {
		if err := op(nil); !errors.Is(err, project.ErrForbidden) {
			t.Fatal("directory masked missing identity", err)
		}
		f.core.mu.Lock()
		f.core.denied = true
		f.core.mu.Unlock()
		err := op(f.resolve)
		f.core.mu.Lock()
		f.core.denied = false
		f.core.mu.Unlock()
		if err == nil || errors.Is(err, project.ErrDependency) {
			t.Fatal("directory masked revoked identity", err)
		}
	}
	replaceDiscoveringDirectory(g, complete)
	original, err := f.resolve(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	other := func(ctx context.Context) (*desktopconnection.CredentialAuthorization, error) {
		return f.consumer.Resolve(ctx, "synthetic-external-token", f.connection.ConnectionID, desktopArtifactID())
	}
	if _, err := d.Check(t.Context(), other, original); !errors.Is(err, project.ErrForbidden) || d.compiled != nil {
		t.Fatal("first request binding ignored", err)
	}
	count := 0
	changing := func(ctx context.Context) (*desktopconnection.CredentialAuthorization, error) {
		count++
		if count == 1 {
			return f.resolve(ctx)
		}
		return other(ctx)
	}
	if _, err := d.Tools(t.Context(), changing); !errors.Is(err, project.ErrForbidden) {
		t.Fatal("resolver changed request during compilation", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.Tools(ctx, f.resolve); !errors.Is(err, project.ErrForbidden) {
		t.Fatal("cancelled request", err)
	}
}

func TestDiscoveringDesktopTLSConcurrentFirstUse(t *testing.T) {
	f := newDesktopImageFixture(t)
	d, _, _ := discoveringFixture(t, f, func(http.ResponseWriter, *http.Request) { t.Error("tools must not dispatch") })
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tools, err := d.Tools(t.Context(), f.resolve)
			if err == nil && !exactLegacyDesktopDirectory(tools) {
				err = errors.New("incomplete exact directory")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if d.compiled == nil || len(d.gate) != 0 {
		t.Fatal("compilation did not settle")
	}
}
