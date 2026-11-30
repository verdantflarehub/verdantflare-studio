package desktopoauth

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// PublicRuntimeDependencies are process-owned objects, never config file data.
// In particular there is no default or configuration-defined release authority.
type PublicRuntimeDependencies struct {
	Intents    desktopconnection.IntentAuthority
	Gateway    *mcp.Gateway
	Management http.Handler
	Logger     *slog.Logger
}

type publicDomainConfig struct {
	Version     string `json:"version"`
	ToolsSHA256 string `json:"tools_sha256"`
}
type publicNavigationConfig struct {
	ProviderRef      string `json:"provider_ref"`
	Origin           string `json:"origin"`
	Path             string `json:"path"`
	RequestParameter string `json:"request_parameter"`
	StateParameter   string `json:"state_parameter"`
	Mode             string `json:"mode"`
}
type publicAudioConfig struct {
	Music  publicDomainConfig `json:"music"`
	Speech publicDomainConfig `json:"speech"`
}

type publicBlenderConfig struct {
	Origin      string `json:"origin"`
	Version     string `json:"version"`
	ToolsSHA256 string `json:"tools_sha256"`
}

type publicRuntimeConfig struct {
	SchemaVersion          int                      `json:"schema_version"`
	StationID              string                   `json:"station_id"`
	PublicOrigin           string                   `json:"public_origin"`
	EnvironmentRef         string                   `json:"environment_ref"`
	SourceSaltFile         string                   `json:"source_salt_file"`
	NativeTargetConfigFile string                   `json:"native_target_config_file"`
	ArtifactStoreID        string                   `json:"artifact_store_id"`
	TrustedIngress         []string                 `json:"trusted_ingress"`
	Navigation             []publicNavigationConfig `json:"navigation"`
	Policy                 struct {
		Project  publicDomainConfig `json:"project"`
		World    publicDomainConfig `json:"world"`
		Artifact publicDomainConfig `json:"artifact"`
	} `json:"policy"`
	ImagePolicy   publicDomainConfig   `json:"image_policy"`
	VideoPolicy   *publicDomainConfig  `json:"video_policy,omitempty"`
	AudioPolicy   *publicAudioConfig   `json:"audio_policy,omitempty"`
	BlenderPolicy *publicBlenderConfig `json:"blender_policy,omitempty"`
}

const maxPublicRuntimeConfig = 64 * 1024

// NewConfiguredPublicRuntimeFactory reads static startup configuration only.
// The expected scope does not supply a Core client: the actual Runtime remains
// its sole owner and passes it to the inert factory when opening the pool.
func NewConfiguredPublicRuntimeFactory(ctx context.Context, configFile string, expected desktopconnection.RuntimeScope, deps PublicRuntimeDependencies) (desktopconnection.PublicRuntimeFactory, error) {
	if ctx == nil || ctx.Err() != nil || !filepath.IsAbs(configFile) || !browserID(expected.StationID) || !flowProvider.MatchString(expected.EnvironmentRef) {
		return nil, ErrInvalid
	}
	if _, err := NewBrowserBoundary(expected.PublicOrigin); err != nil {
		return nil, ErrInvalid
	}
	info, err := os.Stat(configFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxPublicRuntimeConfig {
		return nil, ErrUnavailable
	}
	f, err := os.Open(configFile)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxPublicRuntimeConfig {
		return nil, ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxPublicRuntimeConfig+1))
	if err != nil || len(raw) > maxPublicRuntimeConfig || ctx.Err() != nil {
		return nil, ErrUnavailable
	}
	var c publicRuntimeConfig
	if strictjson.Decode(strings.NewReader(string(raw)), maxPublicRuntimeConfig, &c) != nil || c.SchemaVersion != 1 ||
		c.StationID != expected.StationID || c.PublicOrigin != expected.PublicOrigin || c.EnvironmentRef != expected.EnvironmentRef {
		return nil, ErrInvalid
	}
	opts := PublicRuntimeOptions{
		Intents: deps.Intents, Gateway: deps.Gateway, Management: deps.Management, Logger: deps.Logger,
		SourceSaltFile: c.SourceSaltFile, NativeTargetConfigFile: c.NativeTargetConfigFile, ArtifactStoreID: c.ArtifactStoreID,
		Policy: mcp.DesktopPolicy{
			Project:  mcp.DesktopDomainPolicy{Version: c.Policy.Project.Version, ToolsSHA256: c.Policy.Project.ToolsSHA256},
			World:    mcp.DesktopDomainPolicy{Version: c.Policy.World.Version, ToolsSHA256: c.Policy.World.ToolsSHA256},
			Artifact: mcp.DesktopDomainPolicy{Version: c.Policy.Artifact.Version, ToolsSHA256: c.Policy.Artifact.ToolsSHA256},
		},
		ImagePolicy: mcp.DesktopImagePolicy{Version: c.ImagePolicy.Version, ToolsSHA256: c.ImagePolicy.ToolsSHA256},
	}
	if c.VideoPolicy != nil {
		opts.VideoPolicy = &mcp.DesktopVideoPolicy{Version: c.VideoPolicy.Version, ToolsSHA256: c.VideoPolicy.ToolsSHA256}
	}
	if c.AudioPolicy != nil {
		opts.AudioPolicy = &mcp.DesktopAudioPolicy{Music: mcp.DesktopDomainPolicy{Version: c.AudioPolicy.Music.Version, ToolsSHA256: c.AudioPolicy.Music.ToolsSHA256}, Speech: mcp.DesktopDomainPolicy{Version: c.AudioPolicy.Speech.Version, ToolsSHA256: c.AudioPolicy.Speech.ToolsSHA256}}
	}
	if c.BlenderPolicy != nil {
		opts.BlenderPolicy = &mcp.DesktopBlenderPolicy{Origin: c.BlenderPolicy.Origin, Version: c.BlenderPolicy.Version, ToolsSHA256: c.BlenderPolicy.ToolsSHA256}
	}
	seen := map[netip.Prefix]bool{}
	for _, text := range c.TrustedIngress {
		prefix, err := netip.ParsePrefix(text)
		if err != nil || prefix.String() != text || seen[prefix] {
			return nil, ErrInvalid
		}
		seen[prefix] = true
		opts.TrustedIngress = append(opts.TrustedIngress, prefix)
	}
	for _, n := range c.Navigation {
		opts.Navigation = append(opts.Navigation, BrowserNavigation{
			ProviderRef: n.ProviderRef, Origin: n.Origin, Path: n.Path,
			RequestParameter: n.RequestParameter, StateParameter: n.StateParameter, Mode: n.Mode,
		})
	}
	factory, err := NewPublicRuntimeFactory(opts)
	if err != nil || ctx.Err() != nil {
		return nil, ErrInvalid
	}
	// Copy only the three immutable binding values. No supplied Core or other
	// pointer is retained as a substitute for the Runtime-owned actual client.
	station, origin, environment := c.StationID, c.PublicOrigin, c.EnvironmentRef
	return func(ctx context.Context, pool *pgxpool.Pool, scope desktopconnection.RuntimeScope) (*desktopconnection.Store, http.Handler, error) {
		if scope.StationID != station || scope.PublicOrigin != origin || scope.EnvironmentRef != environment {
			return nil, nil, ErrInvalid
		}
		return factory(ctx, pool, scope)
	}, nil
}
