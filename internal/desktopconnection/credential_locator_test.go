package desktopconnection

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

func TestCredentialLocatorConsumerBoundary(t *testing.T) {
	for _, consumer := range []*CredentialConsumer{nil, {}} {
		if _, err := consumer.ResolveTransfer(t.Context(), "token", id()); !errors.Is(err, ErrUnauthorized) {
			t.Fatal(err)
		}
	}
	c := &CredentialConsumer{store: &Store{}, core: credentialCallerFixture{func(context.Context, string, any) ([]byte, error) {
		t.Fatal("invalid input dispatched")
		return nil, nil
	}}}
	for _, token := range []string{"", "bad token", strings.Repeat("x", 4097), "a\nb"} {
		if _, err := c.ResolveTransfer(t.Context(), token, id()); !errors.Is(err, ErrUnauthorized) {
			t.Fatal(err)
		}
	}
	if _, err := c.ResolveTransfer(t.Context(), "token", "client-request-id"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Authorization") },
		func(r *http.Request) { r.Header.Add("Authorization", "Bearer another") },
		func(r *http.Request) { r.Header.Set("Authorization", "bearer token") },
		func(r *http.Request) { r.Header.Set("Cookie", "business=fixture") },
		func(r *http.Request) { r.Header.Set("X-User-Id", id()) },
		func(r *http.Request) { r.Header.Set("X-Organization-Id", id()) },
		func(r *http.Request) { r.Header.Set("X-Connection-Id", id()) },
	} {
		r := httptest.NewRequest("GET", "https://studio.example.invalid/v2/artifacts/fixture/content", nil)
		r.Header.Set("Authorization", "Bearer native-fixture")
		mutate(r)
		if _, err := c.ResolveContentRequest(t.Context(), r, id()); !errors.Is(err, ErrUnauthorized) {
			t.Fatal("ambiguous identity reached locator", err)
		}
	}
}

func TestCredentialLocatorConsumerResolvesOriginalBindingEveryTime(t *testing.T) {
	s, connection := newCredentialStore(t)
	p := credentialResponseFixture(connection)
	calls := []string{}
	c, _ := NewCredentialConsumer(s, credentialCallerFixture{func(_ context.Context, route string, in any) ([]byte, error) {
		calls = append(calls, route)
		switch route {
		case locateCredentialRoute:
			r, ok := in.(credentialLocation)
			if !ok || r.Token != "native-fixture" || r.StationID != s.station {
				t.Fatal("uncontrolled locate request")
			}
		case introspectCredentialRoute:
			r, ok := in.(credentialRequest)
			if !ok || r.ConnectionID != connection.ConnectionID || r.Resource != p.Resource || r.Token != "native-fixture" {
				t.Fatal("original connection not rechecked")
			}
			shorter := p
			shorter.ExpiresAt = p.ExpiresAt.Add(-time.Minute)
			return json.Marshal(shorter)
		default:
			t.Fatal("unexpected route")
		}
		return json.Marshal(p)
	}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rid := id()
	r := httptest.NewRequest("PUT", "https://studio.example.invalid/v2/artifacts/uploads/fixture/content", strings.NewReader("untouched upload"))
	r.Header.Set("Authorization", "Bearer native-fixture")
	a, err := c.ResolveContentRequest(ctx, r, rid)
	if err != nil || a.Principal().SubjectID != connection.OwnerUserID || a.Principal().RequestID != rid {
		t.Fatal("unusable principal", err)
	}
	data, _ := io.ReadAll(r.Body)
	if string(data) != "untouched upload" {
		t.Fatal("identity consumed upload bytes")
	}
	b, err := c.ResolveTransfer(ctx, "native-fixture", rid)
	if err != nil || !a.SameRequestBinding(b) || c.Recheck(ctx, b, rid) != nil {
		t.Fatal("same outer request lifetime lost", err)
	}
	if strings.Join(calls, ",") != strings.Join([]string{locateCredentialRoute, introspectCredentialRoute, locateCredentialRoute, introspectCredentialRoute}, ",") {
		t.Fatal("lookup or introspection cached")
	}
	cancel()
	if c.Recheck(ctx, b, rid) == nil {
		t.Fatal("cancelled request remains usable")
	}
}

func TestCredentialLocatorConsumerRejectsDriftAndMalformedReplies(t *testing.T) {
	cases := []struct {
		name  string
		alter func(map[string]any)
	}{
		{"credential", func(p map[string]any) { p["credential_id"] = id() }},
		{"mapping", func(p map[string]any) { p["mapping_id"] = id() }},
		{"epoch", func(p map[string]any) { p["mapping_epoch"] = 2 }},
		{"subject", func(p map[string]any) { p["subject_id"] = id() }},
		{"org", func(p map[string]any) { p["organization_id"] = id() }},
		{"connection", func(p map[string]any) { p["connection_id"] = id() }},
		{"scope", func(p map[string]any) { p["scope_id"] = "admin" }},
		{"expiry-extended", func(p map[string]any) { p["expires_at"] = time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339Nano) }},
		{"extra", func(p map[string]any) { p["token"] = "forged" }},
		{"expired", func(p map[string]any) { p["expires_at"] = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano) }},
	}
	for _, tc := range cases {
		for _, stage := range []string{"locate", "introspect"} {
			t.Run(tc.name+"/"+stage, func(t *testing.T) {
				s, connection := newCredentialStore(t)
				p := credentialResponseFixture(connection)
				c, _ := NewCredentialConsumer(s, credentialCallerFixture{func(_ context.Context, route string, _ any) ([]byte, error) {
					raw, _ := json.Marshal(p)
					if (stage == "locate" && route == locateCredentialRoute) || (stage == "introspect" && route == introspectCredentialRoute) {
						var m map[string]any
						_ = json.Unmarshal(raw, &m)
						tc.alter(m)
						if stage == "locate" && tc.name == "expiry-extended" {
							m["expires_at"] = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
						}
						return json.Marshal(m)
					}
					return raw, nil
				}})
				if a, err := c.ResolveTransfer(t.Context(), "native-fixture", id()); err == nil || a != nil {
					t.Fatal("drift accepted")
				}
			})
		}
	}
}

func TestCredentialLocatorConsumerDependencyAndLocalChanges(t *testing.T) {
	for _, err := range []error{serviceidentity.ErrDenied, serviceidentity.ErrRateLimited, serviceidentity.ErrUnavailable} {
		s, _ := newCredentialStore(t)
		c, _ := NewCredentialConsumer(s, credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { return nil, err }})
		_, got := c.ResolveTransfer(t.Context(), "native-fixture", id())
		want := ErrUnavailable
		if errors.Is(err, serviceidentity.ErrDenied) {
			want = ErrUnauthorized
		}
		if errors.Is(err, serviceidentity.ErrRateLimited) {
			want = ErrCredentialRateLimited
		}
		if !errors.Is(got, want) {
			t.Fatal("dependency silently downgraded", got)
		}
	}
	s, connection := newCredentialStore(t)
	p := credentialResponseFixture(connection)
	c, _ := NewCredentialConsumer(s, credentialCallerFixture{func(_ context.Context, route string, _ any) ([]byte, error) {
		if route == introspectCredentialRoute {
			if _, err := s.pool.Exec(t.Context(), `UPDATE studio.desktop_connections SET revision=revision+1 WHERE connection_id=$1`, connection.ConnectionID); err != nil {
				t.Fatal(err)
			}
		}
		return json.Marshal(p)
	}})
	if a, err := c.ResolveTransfer(t.Context(), "native-fixture", id()); err == nil || a != nil {
		t.Fatal("local concurrent change accepted")
	}
}
