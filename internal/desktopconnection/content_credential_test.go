package desktopconnection

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

func TestContentCredentialConsumerBoundary(t *testing.T) {
	for _, c := range []*CredentialConsumer{nil, {}} {
		if _, err := c.ContentCredentialKind(t.Context(), "opaque"); !errors.Is(err, ErrUnauthorized) {
			t.Fatal(err)
		}
	}
	c := &CredentialConsumer{store: &Store{station: id()}, core: credentialCallerFixture{func(context.Context, string, any) ([]byte, error) {
		t.Fatal("invalid token dispatched")
		return nil, nil
	}}}
	for _, token := range []string{"", "bad token", "a\nb", strings.Repeat("x", 4097)} {
		if _, err := c.ContentCredentialKind(t.Context(), token); !errors.Is(err, ErrUnauthorized) {
			t.Fatal(err)
		}
	}
}

func TestContentCredentialConsumerFreshClosedReply(t *testing.T) {
	station := id()
	calls := 0
	c := &CredentialConsumer{store: &Store{station: station}, core: credentialCallerFixture{func(_ context.Context, route string, in any) ([]byte, error) {
		calls++
		r, ok := in.(credentialLocation)
		if !ok || r.Token != "opaque-fixture" || r.StationID != station || route != contentCredentialResolveRoute {
			t.Fatal("uncontrolled type query")
		}
		kind := "management"
		if calls > 1 {
			kind = "business_mcp"
		}
		return json.Marshal(map[string]string{"station_id": station, "kind": kind})
	}}}
	first, e := c.ContentCredentialKind(t.Context(), "opaque-fixture")
	second, e2 := c.ContentCredentialKind(t.Context(), "opaque-fixture")
	if e != nil || e2 != nil || first != "management" || second != "business_mcp" || calls != 2 {
		t.Fatal("type cached or misread", e, e2)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if kind, e := c.ContentCredentialKind(ctx, "opaque-fixture"); e == nil || kind != "" {
		t.Fatal("cancellation ignored")
	}
}

func TestContentCredentialConsumerFailureNoFallback(t *testing.T) {
	station := id()
	for _, raw := range []string{
		`{}`, `null`, `[]`, `{"station_id":"` + station + `","kind":"session"}`,
		`{"station_id":"` + id() + `","kind":"management"}`,
		`{"station_id":"` + station + `","kind":"management","subject_id":"forged"}`,
		`{"station_id":"` + station + `","kind":"management","kind":"business_mcp"}`,
		`{"station_id":"` + station + `","Kind":"management"}`,
		`{"station_id":"` + station + `","kind":null}`,
		`{"station_id":"` + station + `","kind":"management"} {}`,
		strings.Repeat("x", 1025),
	} {
		calls := 0
		c := &CredentialConsumer{store: &Store{station: station}, core: credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { calls++; return []byte(raw), nil }}}
		if kind, e := c.ContentCredentialKind(t.Context(), "opaque-fixture"); e == nil || kind != "" || calls != 1 {
			t.Fatal("malformed type accepted or retried")
		}
	}
	for _, e := range []error{serviceidentity.ErrDenied, serviceidentity.ErrUnavailable, serviceidentity.ErrRateLimited} {
		calls := 0
		c := &CredentialConsumer{store: &Store{station: station}, core: credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { calls++; return nil, e }}}
		want := ErrUnavailable
		if errors.Is(e, serviceidentity.ErrDenied) {
			want = ErrUnauthorized
		}
		if errors.Is(e, serviceidentity.ErrRateLimited) {
			want = ErrCredentialRateLimited
		}
		if kind, err := c.ContentCredentialKind(t.Context(), "opaque-fixture"); !errors.Is(err, want) || kind != "" || calls != 1 {
			t.Fatal("failure downgraded or retried", err)
		}
	}
}
