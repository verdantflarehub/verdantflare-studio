package desktopoauth

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

// PublicRuntimeOptions is controlled startup input. Intents, when configured, must consume the
// real release contract; this assembler supplies no default release authority.
// Gateway/Logger remain borrowed from the owning main coordinator. Core is
// borrowed only from RuntimeScope and shared with that Runtime's maintenance.
type PublicRuntimeOptions struct {
	Intents                desktopconnection.IntentAuthority
	Gateway                *mcp.Gateway
	Management             http.Handler
	Logger                 *slog.Logger
	SourceSaltFile         string
	TrustedIngress         []netip.Prefix
	NativeTargetConfigFile string
	Navigation             []BrowserNavigation
	ArtifactStoreID        string
	Policy                 mcp.DesktopPolicy
	ImagePolicy            mcp.DesktopImagePolicy
	VideoPolicy            *mcp.DesktopVideoPolicy
	AudioPolicy            *mcp.DesktopAudioPolicy
	BlenderPolicy          *mcp.DesktopBlenderPolicy
}

var assemblyVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+.*$`)

func assemblyPresent(value any) bool {
	if value == nil {
		return false
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return !v.IsNil()
	default:
		return true
	}
}

// NewPublicRuntimeFactory prepares only an inert factory. The Runtime creates
// and owns the checked pool, then receives exactly this factory's sole Store.
// Registered native entries support first-time MCP connections without a skill
// release; managed skill installs still require a separately supplied authority.
func NewPublicRuntimeFactory(options PublicRuntimeOptions) (desktopconnection.PublicRuntimeFactory, error) {
	if (options.Intents != nil && !assemblyPresent(options.Intents)) || options.Gateway == nil || !assemblyPresent(options.Management) || options.Logger == nil ||
		!filepath.IsAbs(options.SourceSaltFile) || !filepath.IsAbs(options.NativeTargetConfigFile) || !browserID(options.ArtifactStoreID) || len(options.Navigation) == 0 || len(options.Navigation) > 32 {
		return nil, ErrInvalid
	}
	options.TrustedIngress = slices.Clone(options.TrustedIngress)
	options.Navigation = slices.Clone(options.Navigation)
	if options.VideoPolicy != nil {
		video := *options.VideoPolicy
		if !assemblyVersion.MatchString(video.Version) || !verificationSHA(video.ToolsSHA256) {
			return nil, ErrInvalid
		}
		options.VideoPolicy = &video
	}
	if options.AudioPolicy != nil {
		audio := *options.AudioPolicy
		if options.VideoPolicy == nil {
			return nil, ErrInvalid
		}
		for _, pin := range []mcp.DesktopDomainPolicy{audio.Music, audio.Speech} {
			if !assemblyVersion.MatchString(pin.Version) || !verificationSHA(pin.ToolsSHA256) {
				return nil, ErrInvalid
			}
		}
		options.AudioPolicy = &audio
	}
	if options.BlenderPolicy != nil {
		blender := *options.BlenderPolicy
		if options.AudioPolicy == nil || mcp.ValidateDesktopBlenderPolicy(blender) != nil {
			return nil, ErrInvalid
		}
		options.BlenderPolicy = &blender
	}
	seen := map[string]bool{}
	for _, n := range options.Navigation {
		if !n.valid() || seen[n.ProviderRef] {
			return nil, ErrInvalid
		}
		seen[n.ProviderRef] = true
	}
	for _, prefix := range options.TrustedIngress {
		if !prefix.IsValid() || prefix.Bits() == 0 || prefix != prefix.Masked() || prefix.Addr().Is4In6() || prefix.Addr().Zone() != "" {
			return nil, ErrInvalid
		}
	}
	for _, pin := range []mcp.DesktopDomainPolicy{options.Policy.Project, options.Policy.World, options.Policy.Artifact, {Version: options.ImagePolicy.Version, ToolsSHA256: options.ImagePolicy.ToolsSHA256}} {
		// The original dispatcher additionally validates/compiles exact schemas.
		if !assemblyVersion.MatchString(pin.Version) || !verificationSHA(pin.ToolsSHA256) {
			return nil, ErrInvalid
		}
	}
	return func(ctx context.Context, pool *pgxpool.Pool, scope desktopconnection.RuntimeScope) (*desktopconnection.Store, http.Handler, error) {
		fail := func() (*desktopconnection.Store, http.Handler, error) { return nil, nil, ErrUnavailable }
		if ctx == nil || ctx.Err() != nil || pool == nil || scope.Core == nil || scope.Core.Receiver() != "core" {
			return fail()
		}
		browser, err := NewBrowserClient(scope.StationID, scope.Core)
		if err != nil {
			return fail()
		}
		store, err := desktopconnection.New(pool, scope.StationID, scope.PublicOrigin, scope.EnvironmentRef, browser, options.Intents)
		if err != nil {
			return fail()
		}
		flows, err := NewBrowserFlowService(pool, scope.StationID, browser)
		if err != nil {
			return fail()
		}
		oauthCore, err := NewOAuthBrowserClient(scope.StationID, scope.PublicOrigin, scope.Core)
		if err != nil {
			return fail()
		}
		oauthService, err := NewOAuthBrowserService(pool, oauthCore)
		if err != nil {
			return fail()
		}
		salt := FileSalt(options.SourceSaltFile)
		if _, err := salt(); err != nil {
			return fail()
		}
		sources, err := NewSourceKeys(scope.StationID, salt, options.TrustedIngress)
		if err != nil {
			return fail()
		}
		targets, err := newMediaOAuthBrowserTargets(oauthService, store, browser, options.NativeTargetConfigFile, options.VideoPolicy != nil, options.AudioPolicy != nil)
		if err != nil {
			return fail()
		}
		registered, _, err := targets.readConfig(ctx)
		if err != nil {
			return fail()
		}
		for _, target := range registered.Registrations {
			if !seen[target.ProviderRef] {
				return fail()
			}
		}
		for _, entry := range registered.NativeEntries {
			if (entry.ScopeID == desktopconnection.WorkBuddyVideoScope && options.VideoPolicy == nil) || (entry.ScopeID == desktopconnection.WorkBuddyMediaScope && (options.VideoPolicy == nil || options.AudioPolicy == nil)) {
				return fail()
			}
		}
		var native *desktopconnection.NativeConnections
		var browserTargets BrowserTargetAuthority = targets
		if len(registered.NativeEntries) > 0 {
			authority, e := NewNativeConnectionAuthority(targets, browser)
			if e != nil {
				return fail()
			}
			native, e = desktopconnection.NewNativeConnections(store, authority)
			if e != nil {
				return fail()
			}
			browserTargets = &NativeBrowserTargets{targets, native}
		} else if options.Intents == nil {
			return fail()
		}
		consumer, err := desktopconnection.NewCredentialConsumer(store, scope.Core)
		if err != nil {
			return fail()
		}
		uploads, err := desktopconnection.NewUploadRegistry(consumer, options.Gateway)
		if err != nil {
			return fail()
		}
		artifact, err := mcp.NewDesktopArtifact(options.Gateway, uploads, options.ArtifactStoreID)
		if err != nil {
			return fail()
		}
		var desktop *mcp.DiscoveringDesktop
		if options.BlenderPolicy != nil {
			desktop, err = mcp.NewDiscoveringDesktopWithBlender(options.Gateway, consumer, artifact, options.Policy, options.ImagePolicy, *options.VideoPolicy, *options.AudioPolicy, *options.BlenderPolicy)
		} else if options.AudioPolicy != nil {
			desktop, err = mcp.NewDiscoveringDesktopWithAudio(options.Gateway, consumer, artifact, options.Policy, options.ImagePolicy, *options.VideoPolicy, *options.AudioPolicy)
		} else if options.VideoPolicy == nil {
			desktop, err = mcp.NewDiscoveringDesktop(options.Gateway, consumer, artifact, options.Policy, options.ImagePolicy)
		} else {
			desktop, err = mcp.NewDiscoveringDesktopWithVideo(options.Gateway, consumer, artifact, options.Policy, options.ImagePolicy, *options.VideoPolicy)
		}
		if err != nil {
			return fail()
		}
		reader, err := mcp.NewDesktopLocalEvidence(artifact)
		if err != nil {
			return fail()
		}
		authority, err := NewVerificationAuthority(scope.StationID, scope.Core, options.Gateway, []string{"project", "world", "artifact", "image"})
		if err != nil {
			return fail()
		}
		authority.videoEnabled = options.VideoPolicy != nil
		authority.audioEnabled = options.AudioPolicy != nil
		if options.BlenderPolicy != nil {
			authority.blenderPolicySHA = options.BlenderPolicy.SHA256()
		}
		verifications, err := desktopconnection.NewVerificationStore(store, authority, reader)
		if err != nil {
			return fail()
		}
		connections, err := NewVerifiedConnectionHTTPHandler(scope.PublicOrigin, store, verifications, flows, sources, options.Logger)
		if err != nil {
			return fail()
		}
		connections.native = native
		browserHTTP, err := NewBrowserHTTPHandler(scope.PublicOrigin, flows, sources, browserTargets, options.Navigation, options.Logger)
		if err != nil {
			return fail()
		}
		oauthHTTP, err := NewOAuthBrowserHTTPHandler(scope.PublicOrigin, oauthService, flows, sources, options.Logger)
		if err != nil {
			return fail()
		}
		registration, err := NewRegistrationHandler(scope.StationID, scope.Core, sources)
		if err != nil {
			return fail()
		}
		forms, err := NewFormHandler(scope.StationID, scope.PublicOrigin, scope.Core, sources)
		if err != nil {
			return fail()
		}
		mcpHTTP, err := NewDesktopMCPHandler(scope.PublicOrigin, flows, sources, desktop)
		if err != nil {
			return fail()
		}
		content, err := NewDesktopContentHandler(scope.PublicOrigin, flows, sources, consumer, artifact, options.Management)
		if err != nil {
			return fail()
		}
		public, err := NewPublicHTTPHandler(PublicHandlers{browserHTTP, oauthHTTP, registration, forms, connections, mcpHTTP, content})
		if err != nil || ctx.Err() != nil {
			return fail()
		}
		return store, public, nil
	}, nil
}
