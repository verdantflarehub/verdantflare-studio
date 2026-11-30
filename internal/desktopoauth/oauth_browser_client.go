package desktopoauth

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// NativeAuthorization is untrusted protocol input, never identity or consent.
// Core still checks the registered client and the current real connection.
type NativeAuthorization struct {
	Query, ConnectionID, RedirectURI, State string
}

func oauthPrintable(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	for _, c := range []byte(s) {
		if c < 32 || c > 126 {
			return false
		}
	}
	return true
}

func nativeLoopback(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != "/oauth/callback" || u.User != nil || u.Opaque != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	n, e := strconv.Atoi(u.Port())
	return e == nil && n > 0 && n <= 65535 && strconv.Itoa(n) == u.Port() && raw == "http://127.0.0.1:"+u.Port()+"/oauth/callback"
}

func parseNativeAuthorization(origin, raw string) (NativeAuthorization, error) {
	var empty NativeAuthorization
	if _, e := NewBrowserBoundary(origin); e != nil || len(raw) == 0 || len(raw) > maxBody {
		return empty, ErrInvalid
	}
	q, e := url.ParseQuery(raw)
	if e != nil || len(q) != 8 {
		return empty, ErrInvalid
	}
	for _, k := range []string{"client_id", "redirect_uri", "response_type", "state", "code_challenge", "code_challenge_method", "resource", "scope"} {
		if len(q[k]) != 1 {
			return empty, ErrInvalid
		}
	}
	id := strings.TrimPrefix(q.Get("resource"), origin+"/mcp/desktop/")
	if !browserID(id) || q.Get("resource") != origin+"/mcp/desktop/"+id || !browserSecret(q.Get("client_id")) || !nativeLoopback(q.Get("redirect_uri")) || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || !browserSecret(q.Get("code_challenge")) || q.Get("scope") != "vf:mcp" || !oauthPrintable(q.Get("state"), 1, 1024) {
		return empty, ErrInvalid
	}
	return NativeAuthorization{q.Encode(), id, q.Get("redirect_uri"), q.Get("state")}, nil
}

type OAuthConfirmation struct {
	RequestID         string    `json:"authorization_request_id"`
	ExpiresAt         time.Time `json:"expires_at"`
	CSRFProof         string    `json:"csrf_proof"`
	SubjectLabel      string    `json:"verified_subject_label"`
	OrganizationLabel string    `json:"verified_organization_label"`
	TargetLabel       string    `json:"verified_target_label"`
	ClientName        string    `json:"unverified_client_name"`
	Scope             string    `json:"scope"`
}

type OAuthBrowserClient struct {
	station, origin string
	core            ServiceCaller
}

func NewOAuthBrowserClient(station, origin string, core ServiceCaller) (*OAuthBrowserClient, error) {
	if _, e := NewBrowserBoundary(origin); e != nil || !browserID(station) || core == nil || core.Receiver() != "core" {
		return nil, ErrInvalid
	}
	return &OAuthBrowserClient{station, origin, core}, nil
}

func oauthSourceValid(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == s
}

// Enforce the envelope independently of the TLS transport, including nulls.
// No supplied description, HTML, headers or unknown fields reach the page.
func oauthBrowserEnvelope(raw []byte, success int) (json.RawMessage, *string, error) {
	if _, e := strictjson.ReadValue(bytes.NewReader(raw), maxBody); e != nil {
		return nil, nil, ErrUnavailable
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || len(m) != 3 || m["status"] == nil || m["body"] == nil || m["redirect_uri"] == nil {
		return nil, nil, ErrUnavailable
	}
	var status int
	if json.Unmarshal(m["status"], &status) != nil {
		return nil, nil, ErrUnavailable
	}
	if status == success {
		if success == 200 && string(bytes.TrimSpace(m["redirect_uri"])) == "null" {
			return m["body"], nil, nil
		}
		var redirect string
		if success == 302 && string(bytes.TrimSpace(m["body"])) == "null" && json.Unmarshal(m["redirect_uri"], &redirect) == nil && redirect != "" {
			return nil, &redirect, nil
		}
		return nil, nil, ErrUnavailable
	}
	var p protocolError
	if string(bytes.TrimSpace(m["redirect_uri"])) != "null" || strictjson.Decode(bytes.NewReader(m["body"]), maxBody, &p) != nil {
		return nil, nil, ErrUnavailable
	}
	if (status == 400 && p.Code == "invalid_request") || (status == 403 && p.Code == "access_denied") {
		return nil, nil, ErrBrowserDenied
	}
	if status == 429 && p.Code == "temporarily_unavailable" {
		return nil, nil, ErrBrowserRateLimited
	}
	return nil, nil, ErrUnavailable
}

// Authorize does not retry. Each confirmation retrieval has a fresh Core ID;
// response loss is resolved by a NEW model, never by restoring a CSRF secret.
func (c *OAuthBrowserClient) Authorize(ctx context.Context, query, browserRef, source string) (OAuthConfirmation, error) {
	var empty OAuthConfirmation
	a, e := parseNativeAuthorization(c.origin, query)
	if e != nil || !browserSecret(browserRef) || !oauthSourceValid(source) {
		return empty, ErrInvalid
	}
	id, e := flowID()
	if e != nil {
		return empty, e
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, e := c.core.Call(ctx, "/internal/identity/desktop-oauth/v1/authorize", struct {
		RequestID  string `json:"request_id"`
		StationID  string `json:"station_id"`
		Query      string `json:"query"`
		BrowserRef string `json:"browser_session_ref"`
		Source     string `json:"source_rate_key"`
	}{id, c.station, a.Query, browserRef, source})
	if e != nil {
		return empty, e
	}
	body, _, e := oauthBrowserEnvelope(raw, 200)
	if e != nil {
		return empty, e
	}
	var out OAuthConfirmation
	if strictjson.Decode(bytes.NewReader(body), maxBody, &out) != nil || out.RequestID != id || !browserSecret(out.CSRFProof) || out.Scope != "vf:mcp" || !browserLabel(out.SubjectLabel) || !browserLabel(out.OrganizationLabel) || !browserLabel(out.TargetLabel) || !oauthPrintable(out.ClientName, 0, 128) || out.ExpiresAt.Location() != time.UTC || !out.ExpiresAt.After(time.Now()) || out.ExpiresAt.After(time.Now().Add(5*time.Minute)) {
		return empty, ErrUnavailable
	}
	return out, nil
}

// Decide is called only after the durable coordinator records a single attempt.
// A timeout or a lost callback must never cause an automatic second attempt.
func (c *OAuthBrowserClient) Decide(ctx context.Context, a NativeAuthorization, authorizationID, browserRef, decision, proof, source string) (string, error) {
	parsed, e := parseNativeAuthorization(c.origin, a.Query)
	if e != nil || parsed != a || !browserID(authorizationID) || !browserSecret(browserRef) || !browserSecret(proof) || !oauthSourceValid(source) || (decision != "allow" && decision != "deny") {
		return "", ErrInvalid
	}
	id, e := flowID()
	if e != nil {
		return "", e
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, e := c.core.Call(ctx, "/internal/identity/desktop-oauth/v1/decision", struct {
		RequestID       string `json:"request_id"`
		AuthorizationID string `json:"authorization_request_id"`
		BrowserRef      string `json:"browser_session_ref"`
		Decision        string `json:"decision"`
		CSRF            string `json:"csrf_proof"`
		Source          string `json:"source_rate_key"`
	}{id, authorizationID, browserRef, decision, proof, source})
	if e != nil {
		return "", e
	}
	_, redirect, e := oauthBrowserEnvelope(raw, 302)
	if e != nil {
		return "", e
	}
	u, e := url.Parse(*redirect)
	if e != nil || strings.ContainsAny(*redirect, "#\\\r\n") || u.Fragment != "" || u.Opaque != "" || u.User != nil || u.RawPath != "" || !strings.HasPrefix(*redirect, a.RedirectURI+"?") || strings.SplitN(*redirect, "?", 2)[0] != a.RedirectURI {
		return "", ErrUnavailable
	}
	q, e := url.ParseQuery(u.RawQuery)
	key := "code"
	if decision == "deny" {
		key = "error"
	}
	if e != nil || len(q) != 2 || len(q["state"]) != 1 || q.Get("state") != a.State || len(q[key]) != 1 || (decision == "allow" && !browserSecret(q.Get(key))) || (decision == "deny" && q.Get(key) != "access_denied") {
		return "", ErrUnavailable
	}
	return *redirect, nil
}
