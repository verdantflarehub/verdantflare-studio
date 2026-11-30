package desktopconnection

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

type credentialCallerFixture struct {
	call func(context.Context, string, any) ([]byte, error)
}

func (c credentialCallerFixture) Receiver() string { return "core" }
func (c credentialCallerFixture) Call(ctx context.Context, route string, in any) ([]byte, error) {
	return c.call(ctx, route, in)
}
func credentialResponseFixture(c Connection) credentialPrincipal {
	return credentialPrincipal{CredentialID: id(), Kind: "business_mcp", StationID: c.StationID, OrganizationID: c.OrganizationID, SubjectID: c.OwnerUserID, ConnectionID: c.ConnectionID, DeviceID: c.DeviceID, HostProductID: c.HostProductID, Resource: "https://studio.example.invalid/mcp/desktop/" + c.ConnectionID, ScopeID: c.ScopeID, ConnectionRevision: c.Revision, AuthorizationEpoch: c.AuthorizationEpoch, MappingID: id(), MappingEpoch: 1, ExpiresAt: time.Now().Add(time.Hour).UTC()}
}
func newCredentialStore(t *testing.T) (*Store, Connection) {
	t.Helper()
	s, _, _, _, r := newFixture(t)
	r.ScopeID = "workbuddy-b01-v1"
	c, e := s.Create(t.Context(), "browser-fixture", id(), r)
	if e != nil {
		t.Fatal(e)
	}
	return s, c
}

func TestCredentialConsumerRevalidatesEveryRequestAndNeverGrantsAdmin(t *testing.T) {
	s, c := newCredentialStore(t)
	p := credentialResponseFixture(c)
	calls := 0
	consumer, e := NewCredentialConsumer(s, credentialCallerFixture{func(_ context.Context, route string, in any) ([]byte, error) {
		calls++
		request, ok := in.(credentialRequest)
		if !ok || route != introspectCredentialRoute || request.Token != "native-token-fixture" || request.StationID != s.station || request.ConnectionID != c.ConnectionID || request.Resource != p.Resource || request.ScopeID != c.ScopeID {
			t.Fatal("wrong source or audience")
		}
		return json.Marshal(p)
	}})
	if e != nil {
		t.Fatal(e)
	}
	for range 2 {
		requestID := id()
		a, e := consumer.Resolve(t.Context(), "native-token-fixture", c.ConnectionID, requestID)
		if e != nil {
			t.Fatal(e)
		}
		if a.Principal().SubjectID != c.OwnerUserID || a.Principal().OrganizationID != c.OrganizationID || a.Principal().RequestID != requestID {
			t.Fatal("wrong business principal")
		}
		if e = consumer.Recheck(t.Context(), a, requestID); e != nil {
			t.Fatal(e)
		}
		if e = consumer.Recheck(t.Context(), a, id()); !errors.Is(e, ErrUnauthorized) {
			t.Fatal("request identity reused", e)
		}
	}
	if calls != 2 {
		t.Fatal("positive identity cache used", calls)
	}
}

func TestCredentialConsumerSameRequestRefreshBoundaries(t *testing.T) {
	s, c := newCredentialStore(t)
	p := credentialResponseFixture(c)
	caller := credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { return json.Marshal(p) }}
	consumer, e := NewCredentialConsumer(s, caller)
	if e != nil {
		t.Fatal(e)
	}
	requestID := id()
	resolve := func(ctx context.Context, rid string) *CredentialAuthorization {
		a, e := consumer.Resolve(ctx, "token-fixture", c.ConnectionID, rid)
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	a := resolve(t.Context(), requestID)
	b := resolve(t.Context(), requestID)
	if !a.SameRequestBinding(b) {
		t.Fatal("same real binding rejected")
	}
	a.validUntil = time.Now().Add(-time.Second)
	if !a.SameRequestBinding(b) || !errors.Is(consumer.Recheck(t.Context(), a, requestID), ErrUnauthorized) || consumer.Recheck(t.Context(), b, requestID) != nil {
		t.Fatal("comparison extended old dispatch lease")
	}
	p.MappingEpoch++
	if a.SameRequestBinding(resolve(t.Context(), requestID)) {
		t.Fatal("mapping epoch rebound")
	}
	p.MappingEpoch--
	old := p.MappingID
	p.MappingID = id()
	if a.SameRequestBinding(resolve(t.Context(), requestID)) {
		t.Fatal("mapping ID rebound")
	}
	p.MappingID = old
	if a.SameRequestBinding(resolve(t.Context(), id())) {
		t.Fatal("different request accepted")
	}
	child, cancel := context.WithCancel(t.Context())
	defer cancel()
	if a.SameRequestBinding(resolve(child, requestID)) {
		t.Fatal("different request lifetime accepted")
	}
	other, _ := NewCredentialConsumer(s, caller)
	fromOther, e := other.Resolve(t.Context(), "token-fixture", c.ConnectionID, requestID)
	if e != nil {
		t.Fatal(e)
	}
	if a.SameRequestBinding(fromOther) {
		t.Fatal("different consumer accepted")
	}
	if a.SameRequestBinding(nil) || (*CredentialAuthorization)(nil).SameRequestBinding(a) || (&CredentialAuthorization{}).SameRequestBinding(&CredentialAuthorization{}) {
		t.Fatal("unminted authorization compared as trusted")
	}
}

func TestCredentialConsumerRejectsMalformedAndMisboundCoreResponses(t *testing.T) {
	mutations := []struct {
		name   string
		change func(*credentialPrincipal)
	}{
		{"kind", func(p *credentialPrincipal) { p.Kind = "session" }},
		{"station", func(p *credentialPrincipal) { p.StationID = id() }},
		{"organization", func(p *credentialPrincipal) { p.OrganizationID = id() }},
		{"subject", func(p *credentialPrincipal) { p.SubjectID = id() }},
		{"connection", func(p *credentialPrincipal) { p.ConnectionID = id() }},
		{"device", func(p *credentialPrincipal) { p.DeviceID = "other" }},
		{"host", func(p *credentialPrincipal) { p.HostProductID = "codex" }},
		{"resource", func(p *credentialPrincipal) { p.Resource = "https://other.example.invalid/mcp" }},
		{"scope", func(p *credentialPrincipal) { p.ScopeID = "admin" }},
		{"revision", func(p *credentialPrincipal) { p.ConnectionRevision++ }},
		{"epoch", func(p *credentialPrincipal) { p.AuthorizationEpoch++ }},
		{"mapping-id", func(p *credentialPrincipal) { p.MappingID = "invalid" }},
		{"mapping-epoch", func(p *credentialPrincipal) { p.MappingEpoch = 0 }},
		{"credential-id", func(p *credentialPrincipal) { p.CredentialID = "invalid" }},
		{"expired", func(p *credentialPrincipal) { p.ExpiresAt = time.Now().Add(-time.Second).UTC() }},
		{"unbounded-expiry", func(p *credentialPrincipal) { p.ExpiresAt = time.Now().Add(9 * time.Hour).UTC() }},
	}
	s, c := newCredentialStore(t)
	for _, test := range mutations {
		t.Run(test.name, func(t *testing.T) {
			p := credentialResponseFixture(c)
			test.change(&p)
			consumer, _ := NewCredentialConsumer(s, credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { return json.Marshal(p) }})
			if a, e := consumer.Resolve(t.Context(), "token-fixture", c.ConnectionID, id()); e == nil || a != nil {
				t.Fatal("misbound response accepted")
			}
		})
	}
	valid, _ := json.Marshal(credentialResponseFixture(c))
	for _, raw := range []string{`null`, `{}`, `{"kind":"business_mcp","kind":"business_mcp"}`, string(valid) + `{}`, strings.TrimSuffix(string(valid), "}") + `,"access_token":"secret-fixture"}`, strings.Repeat("x", 17<<10), strings.Replace(string(valid), `Z"`, `+00:00"`, 1)} {
		consumer, _ := NewCredentialConsumer(s, credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { return []byte(raw), nil }})
		if a, e := consumer.Resolve(t.Context(), "token-fixture", c.ConnectionID, id()); e == nil || a != nil {
			t.Fatal("malformed Core response accepted")
		}
	}
}

func TestCredentialConsumerRejectsLocalDeleteAndChangedDispatchBinding(t *testing.T) {
	s, c := newCredentialStore(t)
	p := credentialResponseFixture(c)
	consumer, _ := NewCredentialConsumer(s, credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { return json.Marshal(p) }})
	requestID := id()
	ctx, cancel := context.WithCancel(t.Context())
	a, e := consumer.Resolve(ctx, "token-fixture", c.ConnectionID, requestID)
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	if e = consumer.Recheck(t.Context(), a, requestID); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("ended request accepted", e)
	}
	a, e = consumer.Resolve(t.Context(), "token-fixture", c.ConnectionID, requestID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Delete(t.Context(), "browser-fixture", id(), c.ConnectionID, c.Revision); e != nil {
		t.Fatal(e)
	}
	if e = consumer.Recheck(t.Context(), a, requestID); e == nil {
		t.Fatal("deleted connection dispatched")
	}
	if a, e = consumer.Resolve(t.Context(), "token-fixture", c.ConnectionID, id()); e == nil || a != nil {
		t.Fatal("deleted connection reauthorized")
	}
	// A deletion between the first local read and the Core reply is also denied.
	s2, c2 := newCredentialStore(t)
	p2 := credentialResponseFixture(c2)
	consumer2, _ := NewCredentialConsumer(s2, credentialCallerFixture{func(context.Context, string, any) ([]byte, error) {
		if _, e := s2.Delete(t.Context(), "browser-fixture", id(), c2.ConnectionID, c2.Revision); e != nil {
			t.Fatal(e)
		}
		return json.Marshal(p2)
	}})
	if a, e = consumer2.Resolve(t.Context(), "token-fixture", c2.ConnectionID, id()); e == nil || a != nil {
		t.Fatal("stale Core response overrode committed deletion")
	}
}

func TestCredentialConsumerDependencyFailureAndRateNeverFallback(t *testing.T) {
	s, c := newCredentialStore(t)
	for _, test := range []struct{ err, want error }{{serviceidentity.ErrDenied, ErrUnauthorized}, {serviceidentity.ErrUnavailable, ErrUnavailable}, {serviceidentity.ErrRateLimited, ErrCredentialRateLimited}} {
		consumer, _ := NewCredentialConsumer(s, credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { return nil, test.err }})
		for range 2 {
			if a, e := consumer.Resolve(t.Context(), "token-fixture", c.ConnectionID, id()); a != nil || !errors.Is(e, test.want) {
				t.Fatal("dependency failure fell back", e)
			}
		}
	}
}
