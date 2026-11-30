package desktopoauth

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

type verificationCapabilityFixture struct {
	calls int
	err   error
	hook  func()
	video bool
}

func (f *verificationCapabilityFixture) CurrentVerificationCapabilities(ctx context.Context, domains []string) (string, error) {
	f.calls++
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 2*time.Second {
		return "", errors.New("missing deadline")
	}
	expected := 2
	if f.video {
		expected = 3
	}
	if len(domains) != expected || domains[0] != "artifact" || domains[1] != "project" || (f.video && domains[2] != "video") {
		return "", errors.New("controlled required domains changed")
	}
	domains[0] = "mutated-by-fixture"
	if f.hook != nil {
		f.hook()
	}
	return strings.Repeat("c", 64), f.err
}

type verificationCallerFixture struct {
	calls  int
	p      desktopconnection.BrowserIdentity
	c      desktopconnection.Connection
	digest string
	code   string
	err    error
	mutate func(map[string]any)
}

func (*verificationCallerFixture) Receiver() string { return "core" }
func (f *verificationCallerFixture) Call(ctx context.Context, path string, value any) ([]byte, error) {
	f.calls++
	if path != verificationContextRoute {
		return nil, errors.New("wrong controlled route")
	}
	if f.err != nil {
		return nil, f.err
	}
	raw, _ := json.Marshal(value)
	var input struct {
		RequestID string            `json:"request_id"`
		StationID string            `json:"station_id"`
		Input     map[string]string `json:"input"`
	}
	if json.Unmarshal(raw, &input) != nil || !browserID(input.RequestID) || input.StationID != f.p.StationID || len(input.Input) != 2 || input.Input["browser_secret"] != browserTestSecret() || input.Input["connection_id"] != f.c.ConnectionID {
		return nil, errors.New("unbound input")
	}
	now := time.Now().UTC()
	code := f.code
	if code == "" {
		code = "ok"
	}
	var body any = map[string]any{"connection_id": f.c.ConnectionID, "organization_id": f.p.OrganizationID, "subject_id": f.p.SubjectID, "mapping_id": "019f4511-2011-7000-8000-000000000001", "mapping_epoch": 1, "user_revocation_version": 0, "connection_revision": f.c.Revision, "authorization_epoch": f.c.AuthorizationEpoch, "identity_sha256": f.digest, "checked_at": now.Format(time.RFC3339Nano), "valid_until": now.Add(2 * time.Second).Format(time.RFC3339Nano)}
	if code != "ok" {
		body = map[string]any{}
	}
	out := map[string]any{"request_id": input.RequestID, "station_id": input.StationID, "code": code, "body": body}
	if f.mutate != nil {
		f.mutate(out)
	}
	return json.Marshal(out)
}

func newVerificationAuthorityFixture(t *testing.T) (*VerificationAuthority, *verificationCallerFixture, *verificationCapabilityFixture) {
	t.Helper()
	p := desktopconnection.BrowserIdentity{StationID: browserTestID(), OrganizationID: browserTestID(), SubjectID: browserTestID(), Kind: "business_browser"}
	c := desktopconnection.Connection{StationID: p.StationID, ConnectionID: browserTestID(), OrganizationID: p.OrganizationID, OwnerUserID: p.SubjectID, HostProductID: "workbuddy", ScopeID: "workbuddy-b01-v1", Revision: 1, AuthorizationEpoch: 1}
	core := &verificationCallerFixture{p: p, c: c, digest: strings.Repeat("a", 64)}
	registry := &verificationCapabilityFixture{}
	a, e := NewVerificationAuthority(p.StationID, core, registry, []string{"project", "artifact"})
	if e != nil {
		t.Fatal(e)
	}
	return a, core, registry
}

func TestVerificationAuthorityFreshIdentityAndCapabilities(t *testing.T) {
	a, core, registry := newVerificationAuthorityFixture(t)
	for range 2 {
		out, e := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c)
		if e != nil || out.IdentitySHA256 != core.digest || out.CapabilitiesSHA256 != strings.Repeat("c", 64) {
			t.Fatal("real source consumer failed", e)
		}
	}
	if core.calls != 4 || registry.calls != 2 {
		t.Fatal("a prior success was reused")
	}
	registry.err = errors.New("fixture source unavailable")
	if _, e := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); !errors.Is(e, desktopconnection.ErrUnavailable) || core.calls != 5 {
		t.Fatal("registry failure fell back or retried", e)
	}
}

func TestVerificationAuthorityRejectsClosedIdentityAndTimes(t *testing.T) {
	for _, mutate := range []func(map[string]any){
		func(v map[string]any) { v["extra"] = true },
		func(v map[string]any) { v["request_id"] = browserTestID() },
		func(v map[string]any) { v["station_id"] = browserTestID() },
		func(v map[string]any) { v["body"].(map[string]any)["source"] = "host_verified" },
		func(v map[string]any) { v["body"].(map[string]any)["subject_id"] = browserTestID() },
		func(v map[string]any) { v["body"].(map[string]any)["connection_revision"] = 2 },
		func(v map[string]any) { v["body"].(map[string]any)["mapping_epoch"] = 0 },
		func(v map[string]any) { v["body"].(map[string]any)["identity_sha256"] = strings.Repeat("A", 64) },
		func(v map[string]any) {
			v["body"].(map[string]any)["valid_until"] = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
		},
		func(v map[string]any) {
			v["body"].(map[string]any)["checked_at"] = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
		},
		func(v map[string]any) {
			v["body"].(map[string]any)["valid_until"] = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
		},
		func(v map[string]any) {
			b := v["body"].(map[string]any)
			b["checked_at"] = strings.TrimSuffix(b["checked_at"].(string), "Z") + "+00:00"
		},
	} {
		a, core, registry := newVerificationAuthorityFixture(t)
		core.mutate = mutate
		if _, e := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); !errors.Is(e, desktopconnection.ErrUnavailable) || core.calls != 1 || registry.calls != 0 {
			t.Fatal("forged identity reached capability source", e)
		}
	}
}

func TestVerificationAuthorityChangeDuringCapabilityReadAndDeniedIdentity(t *testing.T) {
	a, core, registry := newVerificationAuthorityFixture(t)
	registry.hook = func() { core.digest = strings.Repeat("d", 64) }
	if _, e := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); !errors.Is(e, desktopconnection.ErrUnavailable) || core.calls != 2 || registry.calls != 1 {
		t.Fatal("mixed identity/credential snapshots accepted", e)
	}
	core.code = "denied"
	if _, e := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); !errors.Is(e, desktopconnection.ErrUnauthorized) || core.calls != 3 || registry.calls != 1 {
		t.Fatal("denied identity used cached success", e)
	}
	core.mutate = func(v map[string]any) { v["body"] = map[string]string{"partial": "forbidden"} }
	if _, e := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); !errors.Is(e, desktopconnection.ErrUnavailable) {
		t.Fatal("denied reply leaked partial facts", e)
	}
}

func TestVerificationAuthorityBoundaryRejectsIncompleteConfiguration(t *testing.T) {
	a, core, registry := newVerificationAuthorityFixture(t)
	for _, domains := range [][]string{nil, {"project", "project"}, {"https://other.invalid"}} {
		if _, e := NewVerificationAuthority(core.p.StationID, core, registry, domains); e == nil {
			t.Fatal("uncontrolled domain selection accepted")
		}
	}
	if _, e := NewVerificationAuthority(core.p.StationID, nil, registry, []string{"project"}); e == nil {
		t.Fatal("missing Core enabled authority")
	}
	bad := core.p
	bad.Kind = "administrator"
	if _, e := a.Snapshot(t.Context(), browserTestSecret(), bad, core.c); !errors.Is(e, desktopconnection.ErrUnauthorized) || core.calls != 0 || registry.calls != 0 {
		t.Fatal("administrator substituted for business browser", e)
	}
}
