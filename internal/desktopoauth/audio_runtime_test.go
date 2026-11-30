package desktopoauth

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

type audioVerificationFixture struct{ calls int }

func (f *audioVerificationFixture) CurrentVerificationCapabilities(_ context.Context, domains []string) (string, error) {
	f.calls++
	if !slices.Equal(domains, []string{"artifact", "asset", "duet", "lyrics", "mix", "music", "project", "speech", "stems", "video", "voice", "workflow"}) {
		return "", fmt.Errorf("wrong media domains")
	}
	return strings.Repeat("f", 64), nil
}

func TestAudioVerificationUsesOnlyItsConfiguredDomains(t *testing.T) {
	a, core, _ := newVerificationAuthorityFixture(t)
	if _, err := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); err != nil {
		t.Fatal("B01 depends on audio", err)
	}
	core.c.ScopeID = desktopconnection.WorkBuddyMediaScope
	registry := &audioVerificationFixture{}
	a.registry = registry
	a.videoEnabled = true
	before := core.calls
	if _, err := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); err == nil || core.calls != before || registry.calls != 0 {
		t.Fatal("unconfigured audio consulted identity or registry")
	}
	a.audioEnabled = true
	if _, err := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); err != nil || registry.calls != 1 {
		t.Fatal("B03 directory not bound", err)
	}
}

func audioRuntimePolicy() *mcp.DesktopAudioPolicy {
	return &mcp.DesktopAudioPolicy{Music: mcp.DesktopDomainPolicy{Version: "0.12.9", ToolsSHA256: strings.Repeat("d", 64)}, Speech: mcp.DesktopDomainPolicy{Version: "0.2.14", ToolsSHA256: strings.Repeat("e", 64)}}
}

func TestAudioRuntimeNativeProfileRequiresCompletePolicy(t *testing.T) {
	f := newNativeTargetFixture(t)
	f.config.NativeEntries = []nativeEntryRegistration{{"workbuddy-default", f.connection.OrganizationID, "workbuddy", desktopconnection.WorkBuddyMediaScope}}
	f.write(t)
	video := &mcp.DesktopVideoPolicy{Version: "0.17.108", ToolsSHA256: strings.Repeat("c", 64)}
	factory, _ := assembledFactoryWithVideo(t, f, video, true)
	if runtime, err := desktopconnection.OpenRuntimeWithPublic(t.Context(), assemblyConfig(t, f), "127.0.0.1:8000", factory); err == nil || runtime != nil {
		if runtime != nil {
			runtime.Close()
		}
		t.Fatal("B03 activated without audio policy")
	}
	audio := audioRuntimePolicy()
	factory, _ = assembledFactoryWithAudio(t, f, video, audio, true)
	audio.Music.Version = "latest"
	runtime, err := desktopconnection.OpenRuntimeWithPublic(t.Context(), assemblyConfig(t, f), "127.0.0.1:8000", factory)
	if err != nil || runtime == nil {
		t.Fatal("configured media runtime could not compose", err)
	}
	defer runtime.Close()
	if runtime.PublicHandler() == nil {
		t.Fatal("missing native public dispatcher")
	}
	// A default target reader cannot be used to enable B03 after startup.
	if _, err := NewOAuthBrowserTargets(f.f.oauthFixture.service, f.f.store, f.f.flowFixture.service.core, f.path); err == nil {
		t.Fatal("unconfigured reader admitted B03")
	}
}

func TestPublicRuntimeConfigOptionalAudioPolicy(t *testing.T) {
	options := assemblyOptions(t)
	options.VideoPolicy = &mcp.DesktopVideoPolicy{Version: "0.17.108", ToolsSHA256: strings.Repeat("c", 64)}
	options.AudioPolicy = audioRuntimePolicy()
	scope := desktopconnection.RuntimeScope{StationID: browserTestID(), PublicOrigin: "https://studio.example.invalid", EnvironmentRef: "dev"}
	path := writePublicConfig(t, options, scope)
	raw, _ := os.ReadFile(path)
	var base map[string]any
	if json.Unmarshal(raw, &base) != nil {
		t.Fatal("config fixture")
	}
	valid := base["audio_policy"]
	for i, policy := range []any{valid, nil, map[string]any{}, map[string]any{"music": map[string]any{"version": "latest", "tools_sha256": strings.Repeat("d", 64)}}, map[string]any{"music": map[string]any{"version": "0.12.9", "tools_sha256": strings.Repeat("d", 64)}, "speech": map[string]any{"version": "0.2.14", "tools_sha256": strings.Repeat("e", 64)}, "allow_all": true}} {
		base["audio_policy"] = policy
		changed, _ := json.Marshal(base)
		if os.WriteFile(path, changed, 0600) != nil {
			t.Fatal("config write")
		}
		factory, err := NewConfiguredPublicRuntimeFactory(t.Context(), path, scope, publicDependencies(options))
		if i == 0 {
			if err != nil || factory == nil {
				t.Fatal("valid audio policy rejected", err)
			}
		} else if err == nil || factory != nil {
			t.Fatal("invalid audio policy accepted", i)
		}
	}
	options.VideoPolicy = nil
	if _, err := NewPublicRuntimeFactory(options); err == nil {
		t.Fatal("audio activated without Video dependency")
	}
}
