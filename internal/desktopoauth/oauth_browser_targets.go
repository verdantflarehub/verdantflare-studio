package desktopoauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const oauthTargetPrefix = "oauth:"
const maxBrowserTargetConfig = 64 * 1024

// This is controlled Studio configuration, not a Hub wire protocol. No URL,
// navigation parameter, credential, or browser-supplied organization is used.
type browserTargetRegistration struct {
	OrganizationID          string `json:"organization_id"`
	ProviderRef             string `json:"provider_ref"`
	Issuer                  string `json:"issuer"`
	RecipientClientRef      string `json:"recipient_client_ref"`
	CallbackRef             string `json:"callback_ref"`
	ExternalOrganizationRef string `json:"external_organization_ref"`
}
type browserTargetConfig struct {
	NativeEntries  []nativeEntryRegistration   `json:"native_entries,omitempty"`
	SchemaVersion  int                         `json:"schema_version"`
	StationID      string                      `json:"station_id"`
	PublicOrigin   string                      `json:"public_origin"`
	EnvironmentRef string                      `json:"environment_ref"`
	ExpiresAt      time.Time                   `json:"expires_at"`
	Registrations  []browserTargetRegistration `json:"registrations"`
}

// OAuthBrowserTargets only selects the login target of an existing connection.
// It cannot implement IntentAuthority or grant permission to that connection.
type OAuthBrowserTargets struct {
	service      *OAuthBrowserService
	connections  *desktopconnection.Store
	configPath   string
	videoEnabled bool
	audioEnabled bool
}

func NewOAuthBrowserTargets(service *OAuthBrowserService, connections *desktopconnection.Store, browser *BrowserClient, configPath string) (*OAuthBrowserTargets, error) {
	return newOAuthBrowserTargets(service, connections, browser, configPath, false)
}

func newOAuthBrowserTargets(service *OAuthBrowserService, connections *desktopconnection.Store, browser *BrowserClient, configPath string, videoEnabled bool) (*OAuthBrowserTargets, error) {
	return newMediaOAuthBrowserTargets(service, connections, browser, configPath, videoEnabled, false)
}

func newMediaOAuthBrowserTargets(service *OAuthBrowserService, connections *desktopconnection.Store, browser *BrowserClient, configPath string, videoEnabled, audioEnabled bool) (*OAuthBrowserTargets, error) {
	if service == nil || service.core == nil || connections == nil || browser == nil || !connections.UsesRuntime(service.pool, browser) ||
		!sameCoreCaller(browser.core, service.core.core) || connections.StationID() != service.station || browser.station != service.station || connections.PublicOrigin() != service.core.origin || !filepath.IsAbs(configPath) {
		return nil, ErrInvalid
	}
	t := &OAuthBrowserTargets{service: service, connections: connections, configPath: configPath, videoEnabled: videoEnabled, audioEnabled: audioEnabled}
	if _, _, err := t.readConfig(context.Background()); err != nil {
		return nil, err
	}
	return t, nil
}
func (t *OAuthBrowserTargets) StationID() string { return t.service.station }

func targetConfigText(s string) bool {
	if !browserOpaque(s, 256) {
		return false
	}
	for _, r := range s {
		if r < 33 || r == 127 {
			return false
		}
	}
	return true
}
func (t *OAuthBrowserTargets) readConfig(ctx context.Context) (browserTargetConfig, string, error) {
	var empty browserTargetConfig
	if ctx.Err() != nil {
		return empty, "", ErrUnavailable
	}
	info, err := os.Stat(t.configPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBrowserTargetConfig {
		return empty, "", ErrUnavailable
	}
	f, err := os.Open(t.configPath)
	if err != nil {
		return empty, "", ErrUnavailable
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBrowserTargetConfig {
		return empty, "", ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBrowserTargetConfig+1))
	if err != nil || len(raw) > maxBrowserTargetConfig || ctx.Err() != nil {
		return empty, "", ErrUnavailable
	}
	var c browserTargetConfig
	if strictjson.Decode(strings.NewReader(string(raw)), maxBrowserTargetConfig, &c) != nil || c.SchemaVersion != 1 ||
		c.StationID != t.service.station || c.PublicOrigin != t.service.core.origin || c.EnvironmentRef != t.connections.EnvironmentRef() ||
		!c.ExpiresAt.After(time.Now()) || len(c.Registrations) == 0 {
		return empty, "", ErrUnavailable
	}
	seen := make(map[string]bool, len(c.Registrations))
	for _, r := range c.Registrations {
		if !browserID(r.OrganizationID) || seen[r.OrganizationID] || !flowProvider.MatchString(r.ProviderRef) ||
			!flowProvider.MatchString(r.RecipientClientRef) || !flowProvider.MatchString(r.CallbackRef) ||
			!targetConfigText(r.Issuer) || !targetConfigText(r.ExternalOrganizationRef) {
			return empty, "", ErrUnavailable
		}
		seen[r.OrganizationID] = true
	}
	seenEntries := map[string]bool{}
	if len(c.NativeEntries) > 32 {
		return empty, "", ErrUnavailable
	}
	for _, n := range c.NativeEntries {
		if !flowProvider.MatchString(n.EntryRef) || seenEntries[n.EntryRef] || !seen[n.OrganizationID] || n.HostProductID != "workbuddy" || !desktopconnection.SupportedWorkBuddyScope(n.ScopeID) {
			return empty, "", ErrUnavailable
		}
		if (n.ScopeID == desktopconnection.WorkBuddyVideoScope && !t.videoEnabled) || (n.ScopeID == desktopconnection.WorkBuddyMediaScope && (!t.videoEnabled || !t.audioEnabled)) {
			return empty, "", ErrUnavailable
		}
		seenEntries[n.EntryRef] = true
	}
	digest := sha256.Sum256(raw)
	return c, hex.EncodeToString(digest[:]), nil
}

func (t *OAuthBrowserTargets) pending(ctx context.Context, ref OAuthBrowserReference) (oauthBrowserFact, error) {
	f, err := t.service.fact(ctx, t.service.pool, ref, false)
	if err != nil {
		return oauthBrowserFact{}, err
	}
	var now time.Time
	if t.service.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now) != nil {
		return oauthBrowserFact{}, ErrUnavailable
	}
	parsed, err := parseNativeAuthorization(t.service.core.origin, f.Query)
	if err != nil || parsed != f.NativeAuthorization || f.status != "pending" || f.businessHash != nil || !f.expires.After(now) {
		return oauthBrowserFact{}, ErrBrowserDenied
	}
	return f, nil
}
func targetConnectionError(err error) error {
	if errors.Is(err, desktopconnection.ErrForbidden) {
		return ErrBrowserDenied
	}
	return ErrUnavailable
}
func (t *OAuthBrowserTargets) ResolveBrowserTarget(ctx context.Context, ref BrowserTargetReference) (BrowserTarget, error) {
	var empty BrowserTarget
	id := strings.TrimPrefix(ref.Reference, oauthTargetPrefix)
	if !strings.HasPrefix(ref.Reference, oauthTargetPrefix) || !browserID(id) || !browserSecret(ref.BrowserBinding) {
		return empty, ErrBrowserDenied
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	original := OAuthBrowserReference{id, ref.BrowserBinding}
	before, err := t.pending(ctx, original)
	if err != nil {
		return empty, err
	}
	connection, err := t.connections.CurrentContext(ctx, before.ConnectionID)
	if err != nil {
		return empty, targetConnectionError(err)
	}
	if connection.Status != "active" || connection.StationID != t.service.station || connection.Resource != t.service.core.origin+"/mcp/desktop/"+before.ConnectionID {
		return empty, ErrBrowserDenied
	}
	config, configSHA, err := t.readConfig(ctx)
	if err != nil {
		return empty, err
	}
	var selected browserTargetRegistration
	for _, r := range config.Registrations {
		if r.OrganizationID == connection.OrganizationID {
			selected = r
			break
		}
	}
	if selected.ProviderRef == "" {
		return empty, ErrBrowserDenied
	}
	// Only a digest is retained by the flow. Original protocol values and cookie
	// proofs never leave this resolver or enter browser/login target storage.
	raw, err := json.Marshal(struct {
		Domain, RequestID, Query, ConfigSHA256 string
		Connection                             desktopconnection.Context
	}{"vf-oauth-browser-target-v1", before.id, before.Query, configSHA, connection})
	if err != nil {
		return empty, ErrUnavailable
	}
	digest := sha256.Sum256(raw)
	current, err := t.pending(ctx, original)
	if err != nil {
		return empty, err
	}
	after, err := t.connections.CurrentContext(ctx, before.ConnectionID)
	if err != nil {
		return empty, targetConnectionError(err)
	}
	_, afterSHA, err := t.readConfig(ctx)
	if err != nil {
		return empty, err
	}
	if current.NativeAuthorization != before.NativeAuthorization || current.revision != before.revision || !current.expires.Equal(before.expires) || after != connection || afterSHA != configSHA || ctx.Err() != nil {
		return empty, ErrBrowserDenied
	}
	expires := before.expires
	if config.ExpiresAt.Before(expires) {
		expires = config.ExpiresAt
	}
	if !expires.After(time.Now()) {
		return empty, ErrBrowserDenied
	}
	return BrowserTarget{connection.OrganizationID, selected.ProviderRef, hex.EncodeToString(digest[:]), expires.UTC()}, nil
}

var _ BrowserTargetAuthority = (*OAuthBrowserTargets)(nil)
