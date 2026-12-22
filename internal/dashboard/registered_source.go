package dashboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// Backend is host configuration only. It is never serialized into Launch.
// AssetPrefix maps package-relative references to the registered resource root.
type Backend struct {
	Origin          string `json:"origin"`
	TokenEnv        string `json:"tokenEnv"`
	DeclarationPath string `json:"declarationPath"`
	IndexPath       string `json:"indexPath"`
	AssetPath       string `json:"assetPath"`
	AssetPrefix     string `json:"assetPrefix"`
}

type RegisteredRelease struct {
	AppID             string          `json:"appId"`
	AppVersion        string          `json:"appVersion"`
	DeclarationDigest string          `json:"declarationDigest"`
	ArtifactDigest    string          `json:"artifactDigest"`
	AppAPIPolicyRef   string          `json:"appApiPolicyRef"`
	Backend           Backend         `json:"backend"`
	Grants            []string        `json:"grants"`
	Rules             []Rule          `json:"rules"`
	InstanceEntries   []InstanceEntry `json:"instanceEntries,omitempty"`
}

type Registry struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Releases      []RegisteredRelease `json:"releases"`
}

// InstalledRelease is derived from the verified Core response and identity.
type InstalledRelease struct {
	InstallationID, AppID, AppVersion, StationID, OrganizationID, State string
	Revision                                                            int64
	CanManage                                                           bool
}

type InstallationReader func(context.Context, Actor, string) (InstalledRelease, error)

type reconciledReleaseEntry struct {
	effective   RegisteredRelease
	declaration Declaration
	rawDecl     []byte
	expiresAt   time.Time
}

type negativeReconcileEntry struct {
	err       error
	expiresAt time.Time
}

const (
	inClusterPositiveCacheTTL = 30 * time.Second
	inClusterNegativeCacheTTL = 15 * time.Second
	inClusterProbeTimeout     = 1500 * time.Millisecond
)

type RegisteredSource struct {
	path            string
	read            InstallationReader
	client          *http.Client
	credential      func(string) string
	now             func() time.Time
	warn            func(string, ...any)
	mu              sync.RWMutex
	dynamicRevision string
	dynamicReleases []DynamicRelease
	declCache       map[string][]byte
	reconcileCache  map[string]reconciledReleaseEntry
	negativeCache   map[string]negativeReconcileEntry
}

// Path reports the registry file so callers can detect releases by metadata.
func (s *RegisteredSource) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

var credentialName = regexp.MustCompile(`^STUDIO_APP_[A-Z0-9_]+_TOKEN$`)
var serviceHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.svc\.cluster\.local$`)
var inClusterAppHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.verdantflare-app\.svc\.cluster\.local$`)
var rawDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var errCapabilityDenied = fmt.Errorf("%w: capability not granted", ErrDenied)

func isInClusterAppOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(origin, "\\ \t\r\n#?") {
		return false
	}
	if strings.Contains(u.Host, ":") {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != u.Port() {
			return false
		}
	}
	return inClusterAppHost.MatchString(u.Hostname())
}

// maxRegistryReleases bounds historical App/version rows. maxRegistryBytes is the
// file cap. 512 leaves room for accumulated releases so one new version cannot
// reject the entire AppCenter view.
const maxRegistryReleases = 512
const maxRegistryBytes = 5 << 20

func NewRegisteredSource(path string, reader InstallationReader) *RegisteredSource {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &RegisteredSource{
		path:           path,
		read:           reader,
		credential:     os.Getenv,
		now:            time.Now,
		warn:           slog.Warn,
		declCache:      map[string][]byte{},
		reconcileCache: map[string]reconciledReleaseEntry{},
		negativeCache:  map[string]negativeReconcileEntry{},
		client: &http.Client{
			Transport:     transport,
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// SetHTTPClient overrides the internal app-service HTTP client (primarily for tests).
func (s *RegisteredSource) SetHTTPClient(client *http.Client) {
	if s == nil || client == nil {
		return
	}
	s.mu.Lock()
	s.client = client
	s.mu.Unlock()
}

// SetCredentialReader overrides credential lookup (primarily for tests).
func (s *RegisteredSource) SetCredentialReader(fn func(string) string) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	s.credential = fn
	s.mu.Unlock()
}

// SetClock overrides time reading for deterministic TTL cache tests.
func (s *RegisteredSource) SetClock(fn func() time.Time) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	s.now = fn
	s.mu.Unlock()
}

// SetWarnLogger overrides structured warning logging for rate-limit tests.
func (s *RegisteredSource) SetWarnLogger(fn func(string, ...any)) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	s.warn = fn
	s.mu.Unlock()
}

func (s *RegisteredSource) currentTime() time.Time {
	s.mu.RLock()
	fn := s.now
	s.mu.RUnlock()
	if fn == nil {
		return time.Now()
	}
	return fn()
}

func (s *RegisteredSource) emitWarn(msg string, args ...any) {
	s.mu.RLock()
	fn := s.warn
	s.mu.RUnlock()
	if fn == nil {
		slog.Warn(msg, args...)
		return
	}
	fn(msg, args...)
}

func (s *RegisteredSource) readCredential(name string) string {
	s.mu.RLock()
	fn := s.credential
	s.mu.RUnlock()
	if fn == nil {
		return os.Getenv(name)
	}
	return fn(name)
}

func (s *RegisteredSource) hasValidCredential(name string) bool {
	if !credentialName.MatchString(name) {
		return false
	}
	token := s.readCredential(name)
	return len(token) >= 32 && !strings.ContainsAny(token, " \t\r\n")
}

func cloneRegisteredRelease(in RegisteredRelease) RegisteredRelease {
	out := in
	out.Grants = slices.Clone(in.Grants)
	out.Rules = slices.Clone(in.Rules)
	if len(in.InstanceEntries) > 0 {
		entries := make([]InstanceEntry, len(in.InstanceEntries))
		for i, e := range in.InstanceEntries {
			e.Rules = slices.Clone(e.Rules)
			entries[i] = e
		}
		out.InstanceEntries = entries
	}
	return out
}

func cloneDeclaration(in Declaration) Declaration {
	out := in
	if in.Dashboard != nil {
		d := *in.Dashboard
		d.RequiredCapabilities = slices.Clone(in.Dashboard.RequiredCapabilities)
		d.OptionalCapabilities = slices.Clone(in.Dashboard.OptionalCapabilities)
		out.Dashboard = &d
	}
	return out
}

type probeActorKey struct{}

type probeActorInfo struct {
	actor          Actor
	canCacheDenied bool
}

// WithProbeActor attaches the verified caller Actor to ctx so in-cluster
// declaration/index reconciliation probes pass principal authorization on
// strict management backends (e.g. comfyui, midjourney, network). Pure
// artifact snapshots remain actor-independent; non-admin callers set
// canCacheDenied=false so a 403 never poisons the negative cache for admins.
func WithProbeActor(ctx context.Context, actor Actor, canCacheDenied bool) context.Context {
	if ctx == nil || !validActor(actor) {
		return ctx
	}
	return context.WithValue(ctx, probeActorKey{}, probeActorInfo{
		actor:          actor,
		canCacheDenied: canCacheDenied,
	})
}

func probeActorFromContext(ctx context.Context) (Actor, bool) {
	if ctx != nil {
		if info, ok := ctx.Value(probeActorKey{}).(probeActorInfo); ok && validActor(info.actor) {
			return info.actor, info.canCacheDenied
		}
	}
	return internalDeclarationActor(), true
}

func internalDeclarationActor() Actor {
	id := uuid.Must(uuid.NewV7()).String()
	return Actor{UserID: id, OrganizationID: id, StationID: id}
}

func navigationPathForBackend(b Backend) string {
	if strings.HasSuffix(b.DeclarationPath, "/declaration") {
		return strings.TrimSuffix(b.DeclarationPath, "/declaration") + "/navigation"
	}
	return "/internal/dashboard/navigation"
}

func (s *RegisteredSource) getCachedDecl(cacheKey string) ([]byte, bool) {
	s.mu.RLock()
	raw, ok := s.declCache[cacheKey]
	s.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return slices.Clone(raw), true
}

func (s *RegisteredSource) putCachedDecl(cacheKey string, raw []byte) {
	s.mu.Lock()
	if s.declCache == nil {
		s.declCache = map[string][]byte{}
	}
	if len(s.declCache) >= 512 {
		clear(s.declCache)
	}
	s.declCache[cacheKey] = slices.Clone(raw)
	s.mu.Unlock()
}

// FetchNavigationDeclaration retrieves the raw navigation-declaration.json bytes
// directly from the installed application service and verifies them strictly
// against the Core-delivered declarationDigest.
func (s *RegisteredSource) FetchNavigationDeclaration(ctx context.Context, appID, appVersion, expectedDigest string) ([]byte, error) {
	if s == nil || !identifier.MatchString(appID) || !version.MatchString(appVersion) || !digest.MatchString(expectedDigest) {
		return nil, ErrInvalid
	}
	cacheKey := "nav:" + appID + "@" + appVersion + ":" + expectedDigest
	if cached, ok := s.getCachedDecl(cacheKey); ok {
		return cached, nil
	}
	reg, _, err := s.registry()
	if err != nil {
		return nil, err
	}
	var matched *RegisteredRelease
	for i := range reg.Releases {
		if reg.Releases[i].AppID == appID && reg.Releases[i].AppVersion == appVersion {
			matched = &reg.Releases[i]
			break
		}
	}
	if matched == nil {
		return nil, ErrUnavailable
	}
	probeActor, _ := probeActorFromContext(ctx)
	data, _, err := s.fetch(ctx, probeActor, matched.Backend, "GET", navigationPathForBackend(matched.Backend), nil, 64<<10, "application/json")
	if err != nil {
		return nil, err
	}
	if sum(data) != expectedDigest {
		return nil, ErrInvalid
	}
	s.putCachedDecl(cacheKey, data)
	return slices.Clone(data), nil
}

func (s *RegisteredSource) fetchDynamicDashboardDeclaration(ctx context.Context, release RegisteredRelease) ([]byte, error) {
	cacheKey := "dash:" + release.AppID + "@" + release.AppVersion + ":" + release.DeclarationDigest
	if cached, ok := s.getCachedDecl(cacheKey); ok {
		return cached, nil
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	probeActor, _ := probeActorFromContext(ctx)
	data, _, err := s.fetch(fetchCtx, probeActor, release.Backend, "GET", release.Backend.DeclarationPath, nil, 64<<10, "application/json")
	if err != nil {
		return nil, err
	}
	if sum(data) != release.DeclarationDigest {
		return nil, ErrInvalid
	}
	s.putCachedDecl(cacheKey, data)
	return slices.Clone(data), nil
}

// reconcileInClusterRelease verifies an in-cluster managed application's live
// declaration and asset-index against the platform-pinned security ceiling in
// baseRelease. Pure artifact snapshots are cached for 30s (15s negative backoff);
// Actor, tenant ownership and management permissions are NEVER cached here.
func (s *RegisteredSource) reconcileInClusterRelease(ctx context.Context, baseRelease RegisteredRelease, installedVersion string) (reconciledReleaseEntry, error) {
	if s == nil || !version.MatchString(installedVersion) || !validRegisteredRelease(baseRelease) || !isInClusterAppOrigin(baseRelease.Backend.Origin) {
		return reconciledReleaseEntry{}, ErrInvalid
	}
	if !s.hasValidCredential(baseRelease.Backend.TokenEnv) {
		return reconciledReleaseEntry{}, ErrUnavailable
	}
	baseRev := releaseRevision(baseRelease)
	cacheKey := baseRelease.Backend.Origin + "|" + baseRelease.AppID + "|" + installedVersion + "|" + baseRev
	now := s.currentTime()

	s.mu.RLock()
	if pos, ok := s.reconcileCache[cacheKey]; ok && now.Before(pos.expiresAt) {
		cloned := reconciledReleaseEntry{
			effective:   cloneRegisteredRelease(pos.effective),
			declaration: cloneDeclaration(pos.declaration),
			rawDecl:     slices.Clone(pos.rawDecl),
			expiresAt:   pos.expiresAt,
		}
		s.mu.RUnlock()
		return cloned, nil
	}
	if neg, ok := s.negativeCache[cacheKey]; ok && now.Before(neg.expiresAt) {
		cachedErr := neg.err
		s.mu.RUnlock()
		return reconciledReleaseEntry{}, cachedErr
	}
	s.mu.RUnlock()

	if err := ctx.Err(); err != nil {
		return reconciledReleaseEntry{}, err
	}

	probeActor, canCacheDenied := probeActorFromContext(ctx)

	recordFailure := func(err error) (reconciledReleaseEntry, error) {
		if ctx.Err() != nil {
			return reconciledReleaseEntry{}, ctx.Err()
		}
		if errors.Is(err, ErrDenied) && !canCacheDenied {
			return reconciledReleaseEntry{}, err
		}
		at := s.currentTime()
		s.mu.Lock()
		if s.negativeCache == nil {
			s.negativeCache = map[string]negativeReconcileEntry{}
		}
		if len(s.negativeCache) >= 512 {
			clear(s.negativeCache)
		}
		alreadyBackedOff := false
		if prev, exists := s.negativeCache[cacheKey]; exists && at.Before(prev.expiresAt) {
			alreadyBackedOff = true
		} else {
			s.negativeCache[cacheKey] = negativeReconcileEntry{
				err:       err,
				expiresAt: at.Add(inClusterNegativeCacheTTL),
			}
		}
		delete(s.reconcileCache, cacheKey)
		s.mu.Unlock()
		if !alreadyBackedOff {
			s.emitWarn("in-cluster dashboard release reconciliation failed",
				"appId", baseRelease.AppID,
				"installedVersion", installedVersion,
				"baseVersion", baseRelease.AppVersion,
				"err", err,
			)
		}
		return reconciledReleaseEntry{}, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, inClusterProbeTimeout)
	defer cancel()

	// Gate 2: closed JSON shape & pinned policy anchors on live declaration.
	rawDecl, _, err := s.fetchProbe(probeCtx, probeActor, baseRelease.Backend, "GET", baseRelease.Backend.DeclarationPath, nil, 64<<10, "application/json")
	if err != nil {
		return recordFailure(err)
	}
	decl, err := DecodeDeclaration(bytes.NewReader(rawDecl))
	if err != nil {
		return recordFailure(ErrInvalid)
	}
	if decl.SchemaVersion != 1 || decl.AppID != baseRelease.AppID || !version.MatchString(decl.AppVersion) {
		return recordFailure(ErrInvalid)
	}
	decl.AppVersion = installedVersion
	if decl.Dashboard == nil {
		return recordFailure(ErrUnsupported)
	}
	page := decl.Dashboard
	if page.Adapter != "wujie" || page.SDKMajor != 1 || (page.MinimumSDKVersion != "1.0.0" && page.MinimumSDKVersion != "1.1.0" && page.MinimumSDKVersion != "1.2.0") {
		return recordFailure(ErrUnsupported)
	}
	if page.AppAPIPolicyRef != baseRelease.AppAPIPolicyRef || !strings.HasPrefix(page.EntryRef, baseRelease.Backend.AssetPrefix) || !entryChars.MatchString(page.EntryRef) || !validPath("/"+page.EntryRef) || !digest.MatchString(page.ArtifactDigest) {
		return recordFailure(ErrInvalid)
	}

	// Gate 3: platform-pinned Grants & Rules ceiling (zero privilege escalation).
	effective := cloneRegisteredRelease(baseRelease)
	effective.AppVersion = installedVersion
	effective.DeclarationDigest = sum(rawDecl)
	effective.ArtifactDigest = page.ArtifactDigest
	effectiveRev := releaseRevision(effective)
	if _, err := validateDefinition(Binding{
		AppID:          effective.AppID,
		AppVersion:     effective.AppVersion,
		Revision:       effectiveRev,
		ArtifactDigest: effective.ArtifactDigest,
		Declaration:    decl,
		Grants:         effective.Grants,
		Rules:          effective.Rules,
	}); err != nil {
		if errors.Is(err, ErrDenied) {
			return recordFailure(errCapabilityDenied)
		}
		return recordFailure(err)
	}

	// Gate 4: live asset-index cryptographic self-consistency & entryRef membership.
	indexBytes, _, err := s.fetchProbe(probeCtx, probeActor, baseRelease.Backend, "GET", baseRelease.Backend.IndexPath, nil, 64<<10, "application/json")
	if err != nil {
		return recordFailure(err)
	}
	if sum(indexBytes) != effective.ArtifactDigest {
		return recordFailure(ErrInvalid)
	}
	var index assetIndex
	if strictjson.Decode(bytes.NewReader(indexBytes), 64<<10, &index) != nil || index.SchemaVersion != 1 || len(index.Files) == 0 || len(index.Files) > 256 {
		return recordFailure(ErrInvalid)
	}
	for filePath, hash := range index.Files {
		if !entryChars.MatchString(filePath) || !validPath("/"+filePath) || !rawDigest.MatchString(hash) {
			return recordFailure(ErrInvalid)
		}
	}
	entryRel := strings.TrimPrefix(page.EntryRef, baseRelease.Backend.AssetPrefix)
	if _, ok := index.Files[entryRel]; !ok {
		return recordFailure(ErrInvalid)
	}

	at := s.currentTime()
	resolved := reconciledReleaseEntry{
		effective:   effective,
		declaration: decl,
		rawDecl:     slices.Clone(rawDecl),
		expiresAt:   at.Add(inClusterPositiveCacheTTL),
	}
	s.mu.Lock()
	if s.reconcileCache == nil {
		s.reconcileCache = map[string]reconciledReleaseEntry{}
	}
	if len(s.reconcileCache) >= 512 {
		clear(s.reconcileCache)
	}
	s.reconcileCache[cacheKey] = reconciledReleaseEntry{
		effective:   cloneRegisteredRelease(effective),
		declaration: cloneDeclaration(decl),
		rawDecl:     slices.Clone(rawDecl),
		expiresAt:   resolved.expiresAt,
	}
	delete(s.negativeCache, cacheKey)
	s.mu.Unlock()
	return resolved, nil
}

func (s *RegisteredSource) Close() { s.client.CloseIdleConnections() }

// Versions exposes only the platform registration membership, not origins,
// credentials or a claim that App assets have already passed load-time checks.
func (s *RegisteredSource) Versions() (map[string]bool, error) {
	registry, _, err := s.registry()
	if err != nil {
		return nil, err
	}
	versions := map[string]bool{}
	for _, release := range registry.Releases {
		versions[release.AppID+"@"+release.AppVersion] = true
		if isInClusterAppOrigin(release.Backend.Origin) {
			versions[release.AppID] = true
		}
	}
	return versions, nil
}

func sum(data []byte) string {
	hash := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(hash[:])
}

func (s *RegisteredSource) registry() (Registry, string, error) {
	reg, rev, _, err := s.registryWithDeclarations()
	return reg, rev, err
}

func (s *RegisteredSource) registryWithDeclarations() (Registry, string, map[string][]byte, error) {
	dynRev, dynamic := s.snapshotDynamic()
	var staticReg Registry
	staticRev := ""
	hasStatic := false
	if s.path != "" {
		f, err := os.Open(s.path)
		if err != nil {
			if os.IsNotExist(err) {
				if len(dynamic) == 0 {
					return Registry{}, "", nil, ErrDenied
				}
			} else {
				return Registry{}, "", nil, ErrUnavailable
			}
		} else {
			defer f.Close()
			data, err := io.ReadAll(io.LimitReader(f, maxRegistryBytes+1))
			if err != nil || len(data) > maxRegistryBytes {
				return Registry{}, "", nil, ErrInvalid
			}
			if strictjson.Decode(bytes.NewReader(data), maxRegistryBytes, &staticReg) != nil || staticReg.SchemaVersion != 1 || staticReg.Releases == nil || len(staticReg.Releases) > maxRegistryReleases {
				return Registry{}, "", nil, ErrInvalid
			}
			seen := map[string]bool{}
			for _, release := range staticReg.Releases {
				key := release.AppID + "@" + release.AppVersion
				if seen[key] || !validRegisteredRelease(release) {
					return Registry{}, "", nil, ErrInvalid
				}
				seen[key] = true
			}
			staticRev = strings.TrimPrefix(sum(data), "sha256:")
			hasStatic = true
		}
	}
	return mergeStaticAndDynamicRegistry(staticReg, staticRev, hasStatic, dynRev, dynamic)
}

func validBackend(b Backend) bool {
	u, err := url.Parse(b.Origin)
	if err != nil {
		return false
	}
	if strings.Contains(u.Host, ":") {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != u.Port() {
			return false
		}
	}
	labels := strings.Split(u.Hostname(), ".")
	if len(labels) != 5 || len(labels[0]) > 63 || len(labels[1]) > 63 {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && serviceHost.MatchString(u.Hostname()) &&
		u.User == nil && u.Path == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && !strings.ContainsAny(b.Origin, "\\ \t\r\n#?") &&
		credentialName.MatchString(b.TokenEnv) && validPath(b.DeclarationPath) && validPath(b.IndexPath) &&
		!strings.Contains(b.DeclarationPath+b.IndexPath+b.AssetPath, ":") &&
		strings.HasSuffix(b.AssetPath, "/") && validPath(strings.TrimSuffix(b.AssetPath, "/")) &&
		strings.HasSuffix(b.AssetPrefix, "/") && entryChars.MatchString(b.AssetPrefix) && validPath("/"+strings.TrimSuffix(b.AssetPrefix, "/"))
}

func sameParameters(path, upstream string) bool {
	parameters := func(path string) (map[string]bool, bool) {
		out := map[string]bool{}
		for _, part := range strings.Split(path, "/") {
			if strings.HasPrefix(part, ":") {
				name := strings.TrimPrefix(part, ":")
				if !parameterName.MatchString(name) || out[name] {
					return nil, false
				}
				out[name] = true
			} else if strings.Contains(part, ":") {
				return nil, false
			}
		}
		return out, true
	}
	one, ok := parameters(path)
	if !ok {
		return false
	}
	two, ok := parameters(upstream)
	if !ok || len(one) != len(two) {
		return false
	}
	for key := range one {
		if !two[key] {
			return false
		}
	}
	return true
}

func (s *RegisteredSource) Lookup(ctx context.Context, actor Actor, id string) (Binding, error) {
	// Step 0: per-request identity, tenant ownership, and installed state check
	// executed 100% outside any artifact cache.
	if s == nil || s.read == nil || !validActor(actor) || !identifier.MatchString(id) {
		return Binding{}, ErrDenied
	}
	installed, err := s.read(ctx, actor, id)
	if err != nil {
		return Binding{}, err
	}
	if installed.InstallationID != id || installed.OrganizationID != actor.OrganizationID || installed.StationID != actor.StationID || installed.Revision < 1 {
		return Binding{}, ErrDenied
	}
	if installed.State != "installed" {
		return Binding{}, ErrDenied
	}
	registry, revision, err := s.registry()
	if err != nil {
		return Binding{}, err
	}
	var matched *RegisteredRelease
	for i := range registry.Releases {
		release := &registry.Releases[i]
		if release.AppID == installed.AppID && release.AppVersion == installed.AppVersion {
			matched = release
			break
		}
	}
	if matched == nil {
		for i := len(registry.Releases) - 1; i >= 0; i-- {
			release := &registry.Releases[i]
			if release.AppID == installed.AppID && isInClusterAppOrigin(release.Backend.Origin) {
				matched = release
				break
			}
		}
	}
	if matched == nil {
		return Binding{}, ErrDenied
	}

	var release RegisteredRelease
	var declaration Declaration
	inCluster := isInClusterAppOrigin(matched.Backend.Origin)
	if inCluster {
		// Both exact version hits and cross-version fallbacks in verdantflare-app
		// pass through the unified 4-gate declaration & asset-index reconciliation.
		reconciled, recErr := s.reconcileInClusterRelease(WithProbeActor(ctx, actor, installed.CanManage), *matched, installed.AppVersion)
		if recErr != nil {
			return Binding{}, recErr
		}
		release = reconciled.effective
		declaration = reconciled.declaration
		grantDevCreation(actor, id, &release, declaration)
	} else {
		release = cloneRegisteredRelease(*matched)
		data, _, fetchErr := s.fetch(ctx, actor, release.Backend, "GET", release.Backend.DeclarationPath, nil, 64<<10, "application/json")
		if fetchErr != nil {
			return Binding{}, fetchErr
		}
		if sum(data) != release.DeclarationDigest {
			for i := len(registry.Releases) - 1; i >= 0; i-- {
				candidate := &registry.Releases[i]
				if candidate.AppID == installed.AppID && !isInClusterAppOrigin(candidate.Backend.Origin) && candidate.DeclarationDigest == sum(data) {
					release = cloneRegisteredRelease(*candidate)
					break
				}
			}
		}
		if sum(data) != release.DeclarationDigest {
			return Binding{}, ErrInvalid
		}
		declaration, err = DecodeDeclaration(bytes.NewReader(data))
		if err != nil {
			return Binding{}, err
		}
		if declaration.Dashboard == nil || declaration.Dashboard.AppAPIPolicyRef != release.AppAPIPolicyRef || !strings.HasPrefix(declaration.Dashboard.EntryRef, release.Backend.AssetPrefix) {
			return Binding{}, ErrInvalid
		}
	}

	rules := []Rule{}
	for _, rule := range release.Rules {
		if installed.CanManage || (rule.Method == "GET" && !rule.RequireManage) || contentBusinessRule(installed.AppID, rule) {
			rules = append(rules, rule)
		}
	}
	backendCopy := release.Backend
	binding := Binding{
		InstallationID: id, AppID: installed.AppID, AppVersion: installed.AppVersion,
		StationID: actor.StationID, OrganizationID: actor.OrganizationID,
		ArtifactDigest: release.ArtifactDigest, Revision: revision,
		Declaration: declaration, Trusted: true,
		Grants: slices.Clone(release.Grants), Rules: rules, Backend: &backendCopy,
	}
	binding.InstallationRevision = installed.Revision
	binding.ReleaseRevision = releaseRevision(release)
	// Editing workspaces require the current manage permission. Removing it
	// changes the binding and retires any previously opened workspace.
	if installed.CanManage && len(release.InstanceEntries) > 0 {
		entries := make([]InstanceEntry, len(release.InstanceEntries))
		for i, e := range release.InstanceEntries {
			e.Rules = slices.Clone(e.Rules)
			entries[i] = e
		}
		binding.InstanceEntries = entries
	}
	// The full installation revision and reconciled release revision invalidate
	// sessions after management operations or rolling package updates.
	binding.Revision = sum([]byte(revision + ":" + binding.ReleaseRevision + ":" + fmtRevision(installed.Revision)))
	if _, err = validate(actor, binding, id); err != nil {
		return Binding{}, err
	}
	if !inCluster {
		if _, err = s.readIndex(ctx, actor, binding); err != nil {
			return Binding{}, err
		}
	}
	return binding, nil
}

func fmtRevision(revision int64) string {
	// Keep revision formatting independent of locale and public identifiers.
	return strconv.FormatInt(revision, 10)
}

func (s *RegisteredSource) internalRequest(ctx context.Context, actor Actor, backend Backend, method, path string, body []byte, mime string) (*http.Request, error) {
	if !validBackend(backend) || !validPath(path) {
		return nil, ErrInvalid
	}
	token := s.readCredential(backend.TokenEnv)
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return nil, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, method, backend.Origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrInvalid
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-User-Id", actor.UserID)
	req.Header.Set("X-Organization-Id", actor.OrganizationID)
	req.Header.Set("X-Station-Id", actor.StationID)
	switch path {
	case "/api/v1/project/collaboration", "/api/v1/project/create", "/api/v1/project/list", "/api/v1/project/open", "/api/v1/project/delete", "/api/v1/project/restore", "/api/v1/project/lifecycle_status":
		if method == "POST" && ctx.Value(groupAdminKey{}) == true {
			req.Header.Set("X-VF-Group-Admin", "1")
		}
	}
	req.Header.Set("X-Request-Id", uuid.Must(uuid.NewV7()).String())
	req.Header.Set("Accept", mime)
	if IncludeNSFW(ctx) {
		req.Header.Set("X-VF-Include-NSFW", "1")
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (s *RegisteredSource) httpClientNoRedirect() *http.Client {
	s.mu.RLock()
	base := s.client
	s.mu.RUnlock()
	copied := *base
	copied.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copied
}

func (s *RegisteredSource) fetchProbe(ctx context.Context, actor Actor, backend Backend, method, path string, body []byte, maximum int64, mime string) ([]byte, int, error) {
	req, err := s.internalRequest(ctx, actor, backend, method, path, body, mime)
	if err != nil {
		return nil, 0, err
	}
	client := s.httpClientNoRedirect()
	if client.Timeout <= 0 || client.Timeout > inClusterProbeTimeout {
		client.Timeout = inClusterProbeTimeout
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 {
		return nil, resp.StatusCode, ErrDenied
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, ErrUnavailable
	}
	if strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]) != mime {
		return nil, 0, ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maximum+1))
	if err != nil || int64(len(data)) > maximum {
		return nil, 0, ErrInvalid
	}
	return data, resp.StatusCode, nil
}

func (s *RegisteredSource) fetch(ctx context.Context, actor Actor, backend Backend, method, path string, body []byte, maximum int64, mime string) ([]byte, int, error) {
	req, err := s.internalRequest(ctx, actor, backend, method, path, body, mime)
	if err != nil {
		return nil, 0, err
	}
	resp, err := s.httpClientNoRedirect().Do(req)
	if err != nil {
		return nil, 0, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 {
		return nil, resp.StatusCode, ErrDenied
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, ErrUnavailable
	}
	if strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]) != mime {
		return nil, 0, ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maximum+1))
	if err != nil || int64(len(data)) > maximum {
		return nil, 0, ErrInvalid
	}
	return data, resp.StatusCode, nil
}

type assetIndex struct {
	SchemaVersion int               `json:"schemaVersion"`
	Files         map[string]string `json:"files"`
}

func (s *RegisteredSource) readIndex(ctx context.Context, actor Actor, binding Binding) (assetIndex, error) {
	if binding.Backend == nil || binding.Declaration.Dashboard == nil {
		return assetIndex{}, ErrUnavailable
	}
	data, _, err := s.fetch(ctx, actor, *binding.Backend, "GET", binding.Backend.IndexPath, nil, 64<<10, "application/json")
	if err != nil {
		return assetIndex{}, err
	}
	if sum(data) != binding.ArtifactDigest {
		return assetIndex{}, ErrInvalid
	}
	// File names are data, not Go fields; decode their bounded dictionary after
	// strict validation of duplicate JSON keys and the two-field outer shape.
	var index assetIndex
	if strictjson.Decode(bytes.NewReader(data), 64<<10, &index) != nil || index.SchemaVersion != 1 || len(index.Files) == 0 || len(index.Files) > 256 {
		return assetIndex{}, ErrInvalid
	}
	for path, hash := range index.Files {
		if !entryChars.MatchString(path) || !validPath("/"+path) || !rawDigest.MatchString(hash) {
			return assetIndex{}, ErrInvalid
		}
	}
	entry := strings.TrimPrefix(binding.Declaration.Dashboard.EntryRef, binding.Backend.AssetPrefix)
	if _, ok := index.Files[entry]; !ok {
		return assetIndex{}, ErrInvalid
	}
	return index, nil
}

// Asset consumes a Binding already checked by Resolver for this request.
func (s *RegisteredSource) Asset(ctx context.Context, actor Actor, binding Binding, path string) ([]byte, string, error) {
	if binding.Backend == nil || !entryChars.MatchString(path) || !validPath("/"+path) || !strings.HasPrefix(path, binding.Backend.AssetPrefix) {
		return nil, "", ErrDenied
	}
	index, err := s.readIndex(ctx, actor, binding)
	if err != nil {
		return nil, "", err
	}
	relative := strings.TrimPrefix(path, binding.Backend.AssetPrefix)
	expected, ok := index.Files[relative]
	if !ok {
		return nil, "", ErrDenied
	}
	mime := ""
	switch {
	case strings.HasSuffix(relative, ".html"):
		mime = "text/html"
	case strings.HasSuffix(relative, ".mjs"), strings.HasSuffix(relative, ".js"):
		mime = "text/javascript"
	case strings.HasSuffix(relative, ".css"):
		mime = "text/css"
	default:
		return nil, "", ErrUnsupported
	}
	data, _, err := s.fetch(ctx, actor, *binding.Backend, "GET", binding.Backend.AssetPath+relative, nil, 4<<20, mime)
	if err != nil {
		return nil, "", err
	}
	if sum(data) != "sha256:"+expected {
		return nil, "", ErrInvalid
	}
	return data, mime + "; charset=utf-8", nil
}

var _ Source = (*RegisteredSource)(nil)

type groupAdminKey struct{}

func WithVerifiedGroupAdmin(ctx context.Context, admin bool) context.Context {
	return context.WithValue(ctx, groupAdminKey{}, admin)
}
