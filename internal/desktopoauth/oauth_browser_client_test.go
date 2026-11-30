package desktopoauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

func oauthQueryFixture() string {
	return url.Values{
		"client_id": {base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{11}, 32))}, "redirect_uri": {"http://127.0.0.1:32123/oauth/callback"},
		"state": {"state with spaces + & ?"}, "response_type": {"code"}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{12}, 32))}, "scope": {"vf:mcp"},
		"resource": {"https://studio.example.invalid/mcp/desktop/" + browserTestID()},
	}.Encode()
}

func oauthModelFixture(id string) OAuthConfirmation {
	return OAuthConfirmation{id, time.Now().UTC().Add(4 * time.Minute), browserTestSecret(), "Fixture member", "Fixture organization", "Fixture connection", "", "vf:mcp"}
}

func TestOAuthBrowserClientPreservesProtocolAndExactDecision(t *testing.T) {
	query := oauthQueryFixture()
	a, e := parseNativeAuthorization("https://studio.example.invalid", query)
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	authID := ""
	c, e := NewOAuthBrowserClient(testStation, "https://studio.example.invalid", coreFixture{"core", func(ctx context.Context, path string, value any) ([]byte, error) {
		calls++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 2*time.Second {
			t.Fatal("missing bounded Core deadline")
		}
		b, _ := json.Marshal(value)
		var v map[string]string
		if json.Unmarshal(b, &v) != nil || !browserID(v["request_id"]) || v["browser_session_ref"] != browserTestSecret() || v["source_rate_key"] != strings.Repeat("a", 64) {
			t.Fatal("invalid service envelope")
		}
		if path == "/internal/identity/desktop-oauth/v1/authorize" {
			if len(v) != 5 || v["station_id"] != testStation || v["query"] != query {
				t.Fatal("original query changed")
			}
			authID = v["request_id"]
			return envelope(200, oauthModelFixture(authID), nil), nil
		}
		if path != "/internal/identity/desktop-oauth/v1/decision" || len(v) != 6 || v["authorization_request_id"] != authID || v["csrf_proof"] != browserTestSecret() {
			t.Fatal("decision envelope changed")
		}
		q := url.Values{"state": {a.State}}
		if v["decision"] == "allow" {
			q.Set("code", browserTestSecret())
		} else {
			q.Set("error", "access_denied")
		}
		location := a.RedirectURI + "?" + q.Encode()
		return envelope(302, nil, &location), nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	model, e := c.Authorize(t.Context(), query, browserTestSecret(), strings.Repeat("a", 64))
	if e != nil || model.RequestID != authID || model.ClientName != "" {
		t.Fatal("valid empty unverified client name refused", e)
	}
	for _, decision := range []string{"allow", "deny"} {
		if _, e = c.Decide(t.Context(), a, authID, browserTestSecret(), decision, model.CSRFProof, strings.Repeat("a", 64)); e != nil {
			t.Fatal(e)
		}
	}
	if calls != 3 {
		t.Fatal("unexpected retry")
	}
}

func TestOAuthBrowserProtocolRejectsQueryAndLoopbackAmbiguity(t *testing.T) {
	query := oauthQueryFixture()
	for _, pair := range [][2]string{
		{"client_id", "not-a-registered-shape"}, {"resource", "https://spoof.example.invalid/mcp/desktop/" + browserTestID()},
		{"redirect_uri", "http://localhost:32123/oauth/callback"}, {"redirect_uri", "http://127.0.0.1:032123/oauth/callback"},
		{"redirect_uri", "http://127.0.0.1:32123/oauth/callback#"}, {"redirect_uri", "http://127.0.0.1:32123/oauth/callback?"},
		{"redirect_uri", "http://127.0.0.1:32123/oauth/%63allback"}, {"state", "bad\nstate"}, {"state", ""},
		{"scope", "admin"}, {"code_challenge_method", "plain"}, {"extra", "value"},
	} {
		q, _ := url.ParseQuery(query)
		q.Set(pair[0], pair[1])
		if _, e := parseNativeAuthorization("https://studio.example.invalid", q.Encode()); e == nil {
			t.Fatal("unsafe native query accepted", pair[0])
		}
	}
	for _, raw := range []string{query + "&state=duplicate", query + ";unexpected", query + "&extra=%ZZ", "", strings.Repeat("x", maxBody+1)} {
		if _, e := parseNativeAuthorization("https://studio.example.invalid", raw); e == nil {
			t.Fatal("ambiguous native query accepted")
		}
	}
}

func TestOAuthBrowserClientRejectsForgedModelsAndClosedEnvelope(t *testing.T) {
	for _, mutate := range []func(*OAuthConfirmation){
		func(m *OAuthConfirmation) { m.RequestID = browserTestID() },
		func(m *OAuthConfirmation) { m.ExpiresAt = time.Now().UTC().Add(6 * time.Minute) },
		func(m *OAuthConfirmation) { m.ExpiresAt = time.Now().UTC().Add(-time.Second) },
		func(m *OAuthConfirmation) { m.Scope = "admin" },
		func(m *OAuthConfirmation) { m.SubjectLabel = "" },
		func(m *OAuthConfirmation) { m.OrganizationLabel = "bad\nlabel" },
		func(m *OAuthConfirmation) { m.TargetLabel = "" },
		func(m *OAuthConfirmation) { m.CSRFProof = "not-random" },
		func(m *OAuthConfirmation) { m.ClientName = "bad\nname" },
	} {
		c, _ := NewOAuthBrowserClient(testStation, "https://studio.example.invalid", coreFixture{"core", func(_ context.Context, _ string, v any) ([]byte, error) {
			b, _ := json.Marshal(v)
			var in map[string]string
			_ = json.Unmarshal(b, &in)
			m := oauthModelFixture(in["request_id"])
			mutate(&m)
			return envelope(200, m, nil), nil
		}})
		m, e := c.Authorize(t.Context(), oauthQueryFixture(), browserTestSecret(), strings.Repeat("a", 64))
		if !errors.Is(e, ErrUnavailable) || m.RequestID != "" {
			t.Fatal("forged confirmation escaped")
		}
	}
	for _, raw := range []string{
		`null`, `{"status":200,"body":{},"redirect_uri":null,"extra":true}`,
		`{"status":200,"status":200,"body":{},"redirect_uri":null}`,
		`{"status":200,"body":{},"redirect_uri":"https://spoof.example.invalid"}`,
		`{"status":302,"body":{},"redirect_uri":"http://127.0.0.1:1/oauth/callback"}`,
		`{"status":403,"body":{"error":"access_denied","error_description":"secret","extra":true},"redirect_uri":null}`,
	} {
		if _, _, e := oauthBrowserEnvelope([]byte(raw), 200); !errors.Is(e, ErrUnavailable) {
			t.Fatal("open envelope accepted")
		}
	}
}

func TestOAuthBrowserClientRejectsCallbackSubstitutionAndNeverRetries(t *testing.T) {
	a, _ := parseNativeAuthorization("https://studio.example.invalid", oauthQueryFixture())
	good := a.RedirectURI + "?" + url.Values{"code": {browserTestSecret()}, "state": {a.State}}.Encode()
	for _, location := range []string{
		strings.Replace(good, ":32123/", ":32124/", 1), strings.Replace(good, "127.0.0.1", "localhost", 1),
		good + "#", good + "#fragment", good + "&extra=x", good + "&state=duplicate",
		a.RedirectURI + "?" + url.Values{"code": {browserTestSecret()}, "state": {"other"}}.Encode(),
		a.RedirectURI + "?" + url.Values{"error": {"access_denied"}, "state": {a.State}}.Encode(),
	} {
		c, _ := NewOAuthBrowserClient(testStation, "https://studio.example.invalid", coreFixture{"core", func(context.Context, string, any) ([]byte, error) {
			return envelope(302, nil, &location), nil
		}})
		if out, e := c.Decide(t.Context(), a, browserTestID(), browserTestSecret(), "allow", browserTestSecret(), strings.Repeat("a", 64)); !errors.Is(e, ErrUnavailable) || out != "" {
			t.Fatal("substituted callback accepted")
		}
	}
	calls := 0
	c, _ := NewOAuthBrowserClient(testStation, "https://studio.example.invalid", coreFixture{"core", func(context.Context, string, any) ([]byte, error) {
		calls++
		return nil, context.DeadlineExceeded
	}})
	if out, e := c.Decide(t.Context(), a, browserTestID(), browserTestSecret(), "allow", browserTestSecret(), strings.Repeat("a", 64)); e == nil || out != "" || calls != 1 {
		t.Fatal("lost decision retried")
	}
	for _, source := range []string{"", strings.Repeat("A", 64), strings.Repeat("a", 63)} {
		_, _ = c.Authorize(t.Context(), a.Query, browserTestSecret(), source)
	}
	if calls != 1 {
		t.Fatal("invalid input reached Core")
	}
	// A duplicate JSON key must be refused even when its final value is valid.
	raw := envelope(200, oauthModelFixture(browserTestID()), nil)
	raw = bytes.Replace(raw, []byte(`"status":200`), []byte(`"status":200,"status":200`), 1)
	if _, _, e := oauthBrowserEnvelope(raw, 200); e == nil {
		t.Fatal("duplicate response field accepted")
	}
}
