package desktopoauth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const nativeTargetPrefix = "native:"
const nativePreparationCookiePrefix = "__Host-vf-native-"

type nativeEntryRegistration struct {
	EntryRef       string `json:"entry_ref"`
	OrganizationID string `json:"organization_id"`
	HostProductID  string `json:"host_product_id"`
	ScopeID        string `json:"scope_id"`
}
type NativeConnectionAuthority struct {
	targets *OAuthBrowserTargets
	browser *BrowserClient
}

func NewNativeConnectionAuthority(targets *OAuthBrowserTargets, browser *BrowserClient) (*NativeConnectionAuthority, error) {
	if targets == nil || browser == nil || !targets.connections.UsesRuntime(targets.service.pool, browser) {
		return nil, ErrInvalid
	}
	a := &NativeConnectionAuthority{targets, browser}
	c, _, e := targets.readConfig(context.Background())
	if e != nil || len(c.NativeEntries) == 0 {
		return nil, ErrUnavailable
	}
	return a, nil
}
func (a *NativeConnectionAuthority) entry(ctx context.Context, entry string) (desktopconnection.NativeTarget, browserTargetRegistration, error) {
	var empty desktopconnection.NativeTarget
	var noRegistration browserTargetRegistration
	c, digest, e := a.targets.readConfig(ctx)
	if e != nil {
		return empty, noRegistration, desktopconnection.ErrUnavailable
	}
	for _, n := range c.NativeEntries {
		if n.EntryRef != entry {
			continue
		}
		for _, r := range c.Registrations {
			if r.OrganizationID == n.OrganizationID {
				return desktopconnection.NativeTarget{StationID: c.StationID, OrganizationID: n.OrganizationID, PublicOrigin: c.PublicOrigin, EnvironmentRef: c.EnvironmentRef, ProviderRef: r.ProviderRef, EntryRef: n.EntryRef, ConfigSHA256: digest, HostProductID: n.HostProductID, ScopeID: n.ScopeID, ExpiresAt: c.ExpiresAt}, r, nil
			}
		}
	}
	return empty, noRegistration, desktopconnection.ErrUnavailable
}
func (a *NativeConnectionAuthority) ResolveNativeEntry(ctx context.Context, entry string) (desktopconnection.NativeTarget, error) {
	t, _, e := a.entry(ctx, entry)
	return t, e
}
func (a *NativeConnectionAuthority) AuthorizeNative(ctx context.Context, secret string, target desktopconnection.NativeTarget) (desktopconnection.NativeIdentity, error) {
	var empty desktopconnection.NativeIdentity
	before, r, e := a.entry(ctx, target.EntryRef)
	if e != nil {
		return empty, e
	}
	if before != target {
		return empty, desktopconnection.ErrForbidden
	}
	raw, e := a.browser.call(ctx, "native-context", struct {
		Secret string `json:"browser_secret"`
	}{secret})
	if e != nil {
		if errors.Is(e, ErrBrowserDenied) {
			return empty, desktopconnection.ErrUnauthorized
		}
		return empty, desktopconnection.ErrUnavailable
	}
	var out struct {
		browserIdentityReply
		ProviderRef             string    `json:"provider_ref"`
		Issuer                  string    `json:"issuer"`
		RecipientClientRef      string    `json:"recipient_client_ref"`
		ExternalOrganizationRef string    `json:"external_organization_ref"`
		IdentityRevision        string    `json:"identity_revision"`
		CheckedAt               time.Time `json:"checked_at"`
		ValidUntil              time.Time `json:"valid_until"`
	}
	if strictNativeDecode(raw, &out) != nil || out.StationID != target.StationID || out.OrganizationID != target.OrganizationID || out.Kind != "business_browser" || out.ProviderRef != r.ProviderRef || out.Issuer != r.Issuer || out.RecipientClientRef != r.RecipientClientRef || out.ExternalOrganizationRef != r.ExternalOrganizationRef || !browserID(out.SessionID) || !browserID(out.SubjectID) || !browserID(out.MappingID) || out.MappingEpoch < 1 || out.UserRevocationVersion < 0 || !browserOpaque(out.IdentityRevision, 256) || !browserLabel(out.SubjectLabel) || !browserLabel(out.OrganizationLabel) {
		return empty, desktopconnection.ErrUnauthorized
	}
	after, _, e := a.entry(ctx, target.EntryRef)
	if e != nil {
		return empty, e
	}
	if before != after {
		return empty, desktopconnection.ErrForbidden
	}
	return desktopconnection.NativeIdentity{BrowserEvidenceIdentity: desktopconnection.BrowserEvidenceIdentity{BrowserIdentity: desktopconnection.BrowserIdentity{StationID: out.StationID, OrganizationID: out.OrganizationID, SubjectID: out.SubjectID, Kind: out.Kind}, SessionID: out.SessionID, MappingID: out.MappingID, MappingEpoch: out.MappingEpoch, UserRevocationVersion: out.UserRevocationVersion, ExpiresAt: out.ExpiresAt}, DirectoryRevision: out.IdentityRevision, CheckedAt: out.CheckedAt, ValidUntil: out.ValidUntil}, nil
}

// Keep the strict decoder's duplicate-key, unknown-field and body bounds.
func strictNativeDecode(raw []byte, out any) error {
	return strictjson.Decode(bytes.NewReader(raw), 16<<10, out)
}

type NativeBrowserTargets struct {
	oauth  *OAuthBrowserTargets
	native *desktopconnection.NativeConnections
}

func (t *NativeBrowserTargets) StationID() string { return t.oauth.StationID() }
func (t *NativeBrowserTargets) ResolveBrowserTarget(ctx context.Context, ref BrowserTargetReference) (BrowserTarget, error) {
	if !strings.HasPrefix(ref.Reference, nativeTargetPrefix) {
		return t.oauth.ResolveBrowserTarget(ctx, ref)
	}
	target, digest, e := t.native.LoginTarget(ctx, strings.TrimPrefix(ref.Reference, nativeTargetPrefix), ref.BrowserBinding)
	if e != nil {
		return BrowserTarget{}, nativeBrowserError(e)
	}
	return BrowserTarget{target.OrganizationID, target.ProviderRef, digest, target.ExpiresAt}, nil
}
func nativeBrowserError(e error) error {
	if errors.Is(e, desktopconnection.ErrForbidden) || errors.Is(e, desktopconnection.ErrPreparationExpired) || errors.Is(e, desktopconnection.ErrIdempotency) {
		return ErrBrowserDenied
	}
	return ErrUnavailable
}

func nativeBrowserErrorOrNil(e error) error {
	if e == nil {
		return nil
	}
	return nativeBrowserError(e)
}
