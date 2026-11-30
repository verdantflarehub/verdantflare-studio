package desktopoauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const verificationContextRoute = "/internal/identity/desktop-verifications/context/v1"

type VerificationCapabilities interface {
	CurrentVerificationCapabilities(context.Context, []string) (string, error)
}
type VerificationAuthority struct {
	station          string
	core             ServiceCaller
	registry         VerificationCapabilities
	domains          []string
	videoEnabled     bool
	audioEnabled     bool
	blenderPolicySHA string
}
type verificationContextReply struct {
	ConnectionID          string    `json:"connection_id"`
	OrganizationID        string    `json:"organization_id"`
	SubjectID             string    `json:"subject_id"`
	MappingID             string    `json:"mapping_id"`
	MappingEpoch          int64     `json:"mapping_epoch"`
	UserRevocationVersion int64     `json:"user_revocation_version"`
	ConnectionRevision    int64     `json:"connection_revision"`
	AuthorizationEpoch    int64     `json:"authorization_epoch"`
	IdentitySHA256        string    `json:"identity_sha256"`
	CheckedAt             time.Time `json:"checked_at"`
	ValidUntil            time.Time `json:"valid_until"`
}

var verificationDomain = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

func NewVerificationAuthority(station string, core ServiceCaller, registry VerificationCapabilities, domains []string) (*VerificationAuthority, error) {
	if !browserID(station) || core == nil || core.Receiver() != "core" || registry == nil || len(domains) == 0 || len(domains) > 32 {
		return nil, ErrInvalid
	}
	owned := append([]string(nil), domains...)
	sort.Strings(owned)
	for i, d := range owned {
		if !verificationDomain.MatchString(d) || (i > 0 && d == owned[i-1]) {
			return nil, ErrInvalid
		}
	}
	return &VerificationAuthority{station: station, core: core, registry: registry, domains: owned}, nil
}

func verificationSHA(value string) bool {
	b, e := hex.DecodeString(value)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == value
}

func (a *VerificationAuthority) identity(ctx context.Context, secret string, p desktopconnection.BrowserIdentity, c desktopconnection.Connection) (verificationContextReply, error) {
	var empty verificationContextReply
	id, e := flowID()
	if e != nil {
		return empty, desktopconnection.ErrUnavailable
	}
	started := time.Now()
	raw, e := a.core.Call(ctx, verificationContextRoute, struct {
		RequestID string `json:"request_id"`
		StationID string `json:"station_id"`
		Input     struct {
			Secret       string `json:"browser_secret"`
			ConnectionID string `json:"connection_id"`
		} `json:"input"`
	}{id, a.station, struct {
		Secret       string `json:"browser_secret"`
		ConnectionID string `json:"connection_id"`
	}{secret, c.ConnectionID}})
	if e != nil {
		return empty, desktopconnection.ErrUnavailable
	}
	var envelope struct {
		RequestID string          `json:"request_id"`
		StationID string          `json:"station_id"`
		Code      string          `json:"code"`
		Body      json.RawMessage `json:"body"`
	}
	if strictjson.Decode(bytes.NewReader(raw), 16<<10, &envelope) != nil || envelope.RequestID != id || envelope.StationID != a.station {
		return empty, desktopconnection.ErrUnavailable
	}
	if envelope.Code != "ok" {
		var closed struct{}
		if strictjson.Decode(bytes.NewReader(envelope.Body), 16<<10, &closed) != nil {
			return empty, desktopconnection.ErrUnavailable
		}
		if envelope.Code == "denied" {
			return empty, desktopconnection.ErrUnauthorized
		}
		return empty, desktopconnection.ErrUnavailable
	}
	var out verificationContextReply
	if strictjson.Decode(bytes.NewReader(envelope.Body), 16<<10, &out) != nil || out.ConnectionID != c.ConnectionID || out.OrganizationID != p.OrganizationID || out.SubjectID != p.SubjectID || !browserID(out.MappingID) || out.MappingEpoch < 1 || out.UserRevocationVersion < 0 || out.ConnectionRevision != c.Revision || out.AuthorizationEpoch != c.AuthorizationEpoch || !verificationSHA(out.IdentitySHA256) {
		return empty, desktopconnection.ErrUnavailable
	}
	// Actual times are validated independently of the digest; the stable hash
	// must not change merely because the same facts were read again.
	now := time.Now()
	if out.CheckedAt.Before(started.Add(-5*time.Second)) || out.CheckedAt.After(now.Add(5*time.Second)) || !out.ValidUntil.After(now) || out.ValidUntil.After(out.CheckedAt.Add(2*time.Second)) {
		return empty, desktopconnection.ErrUnavailable
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(envelope.Body, &fields) != nil || len(fields) != 11 {
		return empty, desktopconnection.ErrUnavailable
	}
	for key, value := range map[string]time.Time{"checked_at": out.CheckedAt, "valid_until": out.ValidUntil} {
		var text string
		if json.Unmarshal(fields[key], &text) != nil || text != value.UTC().Format(time.RFC3339Nano) {
			return empty, desktopconnection.ErrUnavailable
		}
	}
	return out, nil
}

func sameVerificationIdentity(a, b verificationContextReply) bool {
	a.CheckedAt, a.ValidUntil = time.Time{}, time.Time{}
	b.CheckedAt, b.ValidUntil = time.Time{}, time.Time{}
	return a == b
}

func (a *VerificationAuthority) Snapshot(ctx context.Context, secret string, p desktopconnection.BrowserIdentity, c desktopconnection.Connection) (desktopconnection.VerificationSnapshot, error) {
	var empty desktopconnection.VerificationSnapshot
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !browserSecret(secret) || p.Kind != "business_browser" || !browserID(p.SubjectID) || !browserID(p.OrganizationID) || p.StationID != a.station || c.StationID != a.station || c.OrganizationID != p.OrganizationID || c.OwnerUserID != p.SubjectID || !browserID(c.ConnectionID) || c.DeletedAt != nil || c.HostProductID != "workbuddy" || !desktopconnection.SupportedWorkBuddyScope(c.ScopeID) || c.Revision < 1 || c.AuthorizationEpoch < 1 {
		return empty, desktopconnection.ErrUnauthorized
	}
	domains := append([]string(nil), a.domains...)
	if c.ScopeID == desktopconnection.WorkBuddyVideoScope || c.ScopeID == desktopconnection.WorkBuddyMediaScope {
		if !a.videoEnabled {
			return empty, desktopconnection.ErrUnavailable
		}
		domains = append(domains, "video")
		sort.Strings(domains)
	}
	if c.ScopeID == desktopconnection.WorkBuddyMediaScope {
		if !a.audioEnabled {
			return empty, desktopconnection.ErrUnavailable
		}
		domains = append(domains, "asset", "duet", "lyrics", "mix", "music", "stems", "voice", "workflow", "speech")
		sort.Strings(domains)
	}
	before, e := a.identity(ctx, secret, p, c)
	if e != nil {
		return empty, e
	}
	digest, e := a.registry.CurrentVerificationCapabilities(ctx, domains)
	if e != nil || !verificationSHA(digest) {
		return empty, desktopconnection.ErrUnavailable
	}
	if c.ScopeID == desktopconnection.WorkBuddyMediaScope && a.blenderPolicySHA != "" {
		if !verificationSHA(a.blenderPolicySHA) {
			return empty, desktopconnection.ErrUnavailable
		}
		h := sha256.Sum256([]byte(digest + "\n" + a.blenderPolicySHA))
		digest = hex.EncodeToString(h[:])
	}
	after, e := a.identity(ctx, secret, p, c)
	if e != nil {
		return empty, e
	}
	if !sameVerificationIdentity(before, after) || !after.ValidUntil.After(time.Now()) {
		return empty, desktopconnection.ErrUnavailable
	}
	return desktopconnection.VerificationSnapshot{IdentitySHA256: after.IdentitySHA256, CapabilitiesSHA256: digest}, nil
}

var _ desktopconnection.VerificationAuthority = (*VerificationAuthority)(nil)
