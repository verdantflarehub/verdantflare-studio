package desktopoauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const browserServicePrefix = "/internal/identity/business-browser/v1/"

var ErrBrowserDenied = errors.New("business browser denied")
var ErrBrowserIntentConsumed = errors.New("business browser intent consumed")

type BrowserBegin struct {
	IntentID       string    `json:"intent_id"`
	ProviderRef    string    `json:"provider_ref"`
	OrganizationID string    `json:"organization_id"`
	ContextSHA256  string    `json:"context_sha256"`
	BrowserBinding string    `json:"browser_binding"`
	ExpiresAt      time.Time `json:"expires_at"`
}
type BrowserReference struct {
	IntentID       string `json:"intent_id"`
	ContextSHA256  string `json:"context_sha256"`
	BrowserBinding string `json:"browser_binding"`
}
type BrowserComplete struct {
	BrowserReference
	HandoffRef string `json:"handoff_ref"`
}
type BrowserIntent struct {
	IntentID    string    `json:"intent_id"`
	ProviderRef string    `json:"provider_ref"`
	RequestRef  string    `json:"request_ref"`
	ExpiresAt   time.Time `json:"expires_at"`
}
type BrowserDelivery struct {
	SessionID string    `json:"session_id"`
	Secret    string    `json:"secret"`
	ExpiresAt time.Time `json:"expires_at"`
	State     string    `json:"state"`
}
type browserIdentityReply struct {
	SessionID             string    `json:"session_id"`
	StationID             string    `json:"station_id"`
	OrganizationID        string    `json:"organization_id"`
	SubjectID             string    `json:"subject_id"`
	MappingID             string    `json:"mapping_id"`
	MappingEpoch          int64     `json:"mapping_epoch"`
	UserRevocationVersion int64     `json:"user_revocation_version"`
	Kind                  string    `json:"kind"`
	ExpiresAt             time.Time `json:"expires_at"`
	SubjectLabel          string    `json:"subject_label"`
	OrganizationLabel     string    `json:"organization_label"`
}

// BrowserClient consumes only the controlled Core service. Public Cookie/state
// association belongs to a separate durable browser transaction, not this API.
// It never retries requests, caches identity or accepts caller identity headers.
type BrowserClient struct {
	station string
	core    ServiceCaller
}

var _ desktopconnection.BrowserAuthority = (*BrowserClient)(nil)

func NewBrowserClient(station string, core ServiceCaller) (*BrowserClient, error) {
	if !browserID(station) || core == nil || core.Receiver() != "core" {
		return nil, ErrInvalid
	}
	return &BrowserClient{station, core}, nil
}
func browserID(s string) bool {
	id, e := uuid.Parse(s)
	return e == nil && id.Version() == 7 && id.String() == s
}
func browserSecret(s string) bool {
	if len(s) != 43 {
		return false
	}
	b, e := base64.RawURLEncoding.DecodeString(s)
	return e == nil && len(b) == 32 && base64.RawURLEncoding.EncodeToString(b) == s
}
func browserOpaque(s string, limit int) bool {
	if len(s) == 0 || len(s) > limit {
		return false
	}
	for _, b := range []byte(s) {
		if b < 33 || b > 126 {
			return false
		}
	}
	return true
}
func browserLabel(s string) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) < 1 || utf8.RuneCountInString(s) > 128 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
func browserReferenceValid(i BrowserReference) bool {
	d, e := hex.DecodeString(i.ContextSHA256)
	return browserID(i.IntentID) && browserSecret(i.BrowserBinding) && e == nil && len(d) == 32 && hex.EncodeToString(d) == i.ContextSHA256
}

func (c *BrowserClient) call(ctx context.Context, op string, input any) ([]byte, error) {
	id, e := uuid.NewV7()
	if e != nil {
		return nil, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, e := c.core.Call(ctx, browserServicePrefix+op, struct {
		RequestID string `json:"request_id"`
		StationID string `json:"station_id"`
		Input     any    `json:"input"`
	}{id.String(), c.station, input})
	if e != nil {
		return nil, e
	}
	// Parsing is still required for injected callers; the TLS client alone
	// does not establish exact domain shape or request/Station correspondence.
	var out struct {
		RequestID string          `json:"request_id"`
		StationID string          `json:"station_id"`
		Code      string          `json:"code"`
		Body      json.RawMessage `json:"body"`
	}
	if strictjson.Decode(bytes.NewReader(raw), maxBody, &out) != nil || out.RequestID != id.String() || out.StationID != c.station {
		return nil, ErrUnavailable
	}
	if out.Code == "ok" {
		return out.Body, nil
	}
	var empty struct{}
	if strictjson.Decode(bytes.NewReader(out.Body), maxBody, &empty) != nil {
		return nil, ErrUnavailable
	}
	switch out.Code {
	case "denied":
		return nil, ErrBrowserDenied
	case "intent_consumed":
		return nil, ErrBrowserIntentConsumed
	default:
		return nil, ErrUnavailable
	}
}

func (c *BrowserClient) Begin(ctx context.Context, in BrowserBegin) (BrowserIntent, error) {
	var out BrowserIntent
	if !browserReferenceValid(BrowserReference{in.IntentID, in.ContextSHA256, in.BrowserBinding}) || !browserID(in.OrganizationID) || !browserOpaque(in.ProviderRef, 128) || !in.ExpiresAt.After(time.Now()) || in.ExpiresAt.After(time.Now().Add(5*time.Minute)) {
		return out, ErrInvalid
	}
	raw, e := c.call(ctx, "begin", in)
	if e != nil {
		return out, e
	}
	if strictjson.Decode(bytes.NewReader(raw), maxBody, &out) != nil || out.IntentID != in.IntentID || out.ProviderRef != in.ProviderRef || !browserOpaque(out.RequestRef, 256) || !out.ExpiresAt.After(time.Now()) || out.ExpiresAt.After(in.ExpiresAt) {
		return BrowserIntent{}, ErrUnavailable
	}
	return out, nil
}
func (c *BrowserClient) Complete(ctx context.Context, in BrowserComplete) (BrowserDelivery, error) {
	var out BrowserDelivery
	if !browserReferenceValid(in.BrowserReference) || !browserOpaque(in.HandoffRef, 256) {
		return out, ErrInvalid
	}
	raw, e := c.call(ctx, "complete", in)
	if e != nil {
		return out, e
	}
	if strictjson.Decode(bytes.NewReader(raw), maxBody, &out) != nil || !browserID(out.SessionID) || !browserSecret(out.Secret) || out.State != "pending_delivery" || !out.ExpiresAt.After(time.Now()) || out.ExpiresAt.After(time.Now().Add(8*time.Hour)) {
		return BrowserDelivery{}, ErrUnavailable
	}
	return out, nil
}
func (c *BrowserClient) ResolveBrowser(ctx context.Context, secret string) (desktopconnection.BrowserIdentity, error) {
	p, e := c.resolveBrowserIdentity(ctx, secret)
	if e != nil {
		return desktopconnection.BrowserIdentity{}, e
	}
	return desktopconnection.BrowserIdentity{StationID: p.StationID, OrganizationID: p.OrganizationID, SubjectID: p.SubjectID, Kind: p.Kind}, nil
}

// ResolveEvidenceBrowser exposes verified mapping facts to the Store's narrow
// completed-evidence reader; it does not create an MCP credential or cache.
func (c *BrowserClient) ResolveEvidenceBrowser(ctx context.Context, secret string) (desktopconnection.BrowserEvidenceIdentity, error) {
	p, e := c.resolveBrowserIdentity(ctx, secret)
	if e != nil {
		return desktopconnection.BrowserEvidenceIdentity{}, e
	}
	return desktopconnection.BrowserEvidenceIdentity{
		BrowserIdentity: desktopconnection.BrowserIdentity{StationID: p.StationID, OrganizationID: p.OrganizationID, SubjectID: p.SubjectID, Kind: p.Kind},
		SessionID:       p.SessionID, MappingID: p.MappingID, MappingEpoch: p.MappingEpoch,
		UserRevocationVersion: p.UserRevocationVersion, ExpiresAt: p.ExpiresAt,
	}, nil
}

// Only the persistent flow coordinator needs the verified session binding.
// This remains a fresh secret-based Core lookup, never an ID-based query.
func (c *BrowserClient) resolveBrowserIdentity(ctx context.Context, secret string) (browserIdentityReply, error) {
	var empty browserIdentityReply
	if !browserSecret(secret) {
		return empty, errors.Join(ErrBrowserDenied, desktopconnection.ErrUnauthorized)
	}
	raw, e := c.call(ctx, "resolve", struct {
		Secret string `json:"browser_secret"`
	}{secret})
	if e != nil {
		if errors.Is(e, ErrBrowserDenied) {
			return empty, errors.Join(e, desktopconnection.ErrUnauthorized)
		}
		return empty, e
	}
	var out browserIdentityReply
	if strictjson.Decode(bytes.NewReader(raw), maxBody, &out) != nil || out.StationID != c.station || out.Kind != "business_browser" ||
		!browserID(out.SessionID) || !browserID(out.OrganizationID) || !browserID(out.SubjectID) || !browserID(out.MappingID) ||
		out.MappingEpoch < 1 || out.UserRevocationVersion < 0 || !out.ExpiresAt.After(time.Now()) || out.ExpiresAt.After(time.Now().Add(8*time.Hour)) || !browserLabel(out.SubjectLabel) || !browserLabel(out.OrganizationLabel) {
		return empty, ErrUnavailable
	}
	return out, nil
}
func (c *BrowserClient) Revoke(ctx context.Context, secret string) error {
	if !browserSecret(secret) {
		return ErrBrowserDenied
	}
	raw, e := c.call(ctx, "revoke", struct {
		Secret string `json:"browser_secret"`
	}{secret})
	if e != nil {
		return e
	}
	var empty struct{}
	if strictjson.Decode(bytes.NewReader(raw), maxBody, &empty) != nil {
		return ErrUnavailable
	}
	return nil
}
func (c *BrowserClient) Cancel(ctx context.Context, in BrowserReference) error {
	if !browserReferenceValid(in) {
		return ErrInvalid
	}
	raw, e := c.call(ctx, "cancel", in)
	if e != nil {
		return e
	}
	var empty struct{}
	if strictjson.Decode(bytes.NewReader(raw), maxBody, &empty) != nil {
		return ErrUnavailable
	}
	return nil
}
func (c *BrowserClient) Recover(ctx context.Context, in BrowserReference) error {
	if !browserReferenceValid(in) {
		return ErrInvalid
	}
	raw, e := c.call(ctx, "recover", in)
	if e != nil {
		return e
	}
	var out struct {
		State string `json:"state"`
	}
	if strictjson.Decode(bytes.NewReader(raw), maxBody, &out) != nil || out.State != "restart_required" {
		return ErrUnavailable
	}
	return nil
}
