package desktopoauth

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

func TestVideoVerificationUsesOnlyItsConfiguredCapabilityDomains(t *testing.T) {
	a, core, registry := newVerificationAuthorityFixture(t)
	a.videoEnabled = true
	if _, err := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); err != nil {
		t.Fatal("B01 unexpectedly depends on Video", err)
	}
	core.c.ScopeID = desktopconnection.WorkBuddyVideoScope
	registry.video = true
	if _, err := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); err != nil {
		t.Fatal("B02 lost Video capability binding", err)
	}
	a.videoEnabled = false
	before := core.calls
	if _, err := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); err == nil || core.calls != before {
		t.Fatal("unconfigured Video consulted authority")
	}
}

// Actual persistent runtime construction with explicit Core/TLS fixtures. No
// target deployment, provider login, media generation or desktop acceptance.
func TestVideoRuntimeNativeProfileRequiresExplicitVideoPolicy(t *testing.T) {
	f := newNativeTargetFixture(t)
	f.config.NativeEntries = []nativeEntryRegistration{{"workbuddy-default", f.connection.OrganizationID, "workbuddy", desktopconnection.WorkBuddyVideoScope}}
	f.write(t)
	factory, _ := assembledFactory(t, f, true)
	if runtime, err := desktopconnection.OpenRuntimeWithPublic(t.Context(), assemblyConfig(t, f), "127.0.0.1:8000", factory); err == nil || runtime != nil {
		if runtime != nil {
			runtime.Close()
		}
		t.Fatal("B02 started without Video policy")
	}
	policy := &mcp.DesktopVideoPolicy{Version: "0.17.108", ToolsSHA256: strings.Repeat("c", 64)}
	factory, _ = assembledFactoryWithVideo(t, f, policy, true)
	// The factory owns a copy, so later caller changes cannot activate another
	// version or make the configured profile disappear.
	policy.Version = "latest"
	runtime, err := desktopconnection.OpenRuntimeWithPublic(t.Context(), assemblyConfig(t, f), "127.0.0.1:8000", factory)
	if err != nil || runtime == nil {
		t.Fatal("configured B02 runtime could not compose", err)
	}
	defer runtime.Close()
	if runtime.PublicHandler() == nil {
		t.Fatal("missing native public dispatcher")
	}
}

func TestPublicRuntimeConfigOptionalVideoPolicy(t *testing.T) {
	options := assemblyOptions(t)
	scope := desktopconnection.RuntimeScope{StationID: browserTestID(), PublicOrigin: "https://studio.example.invalid", EnvironmentRef: "dev"}
	path := writePublicConfig(t, options, scope)
	raw, _ := os.ReadFile(path)
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		t.Fatal("config fixture")
	}
	valid := map[string]any{"version": "0.17.108", "tools_sha256": strings.Repeat("c", 64)}
	for _, policy := range []any{valid, nil, map[string]any{"version": "latest", "tools_sha256": strings.Repeat("c", 64)}, map[string]any{"version": "0.17.108"}, map[string]any{"version": "0.17.108", "tools_sha256": strings.Repeat("c", 64), "allow_all": true}} {
		value["video_policy"] = policy
		current, _ := json.Marshal(value)
		if os.WriteFile(path, current, 0600) != nil {
			t.Fatal("config write")
		}
		factory, err := NewConfiguredPublicRuntimeFactory(t.Context(), path, scope, publicDependencies(options))
		if policy == nil {
			if err == nil {
				t.Fatal("explicit null video policy accepted")
			}
			continue
		}
		want := policy.(map[string]any)
		good := want["version"] == "0.17.108" && want["tools_sha256"] == strings.Repeat("c", 64) && len(want) == 2
		if good && (err != nil || factory == nil) {
			t.Fatal("valid optional video policy rejected", err)
		}
		if !good && err == nil {
			t.Fatal("invalid video policy accepted")
		}
	}
	options.VideoPolicy = &mcp.DesktopVideoPolicy{Version: "latest", ToolsSHA256: strings.Repeat("c", 64)}
	if _, err := NewPublicRuntimeFactory(options); err == nil {
		t.Fatal("invalid direct video policy accepted")
	}
}
