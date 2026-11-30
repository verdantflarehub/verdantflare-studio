package desktopoauth

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

func TestBlenderVerificationBindsControlledPolicy(t *testing.T) {
	a, core, _ := newVerificationAuthorityFixture(t)
	core.c.ScopeID = desktopconnection.WorkBuddyMediaScope
	a.videoEnabled, a.audioEnabled = true, true
	a.registry = &audioVerificationFixture{}
	previous, err := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c)
	if err != nil {
		t.Fatal(err)
	}
	a.blenderPolicySHA = strings.Repeat("a", 64)
	first, err := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c)
	if err != nil || first.CapabilitiesSHA256 == previous.CapabilitiesSHA256 {
		t.Fatal("Blender policy absent from verification", err)
	}
	a.blenderPolicySHA = strings.Repeat("b", 64)
	next, err := a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c)
	if err != nil || next.CapabilitiesSHA256 == first.CapabilitiesSHA256 {
		t.Fatal("different policy reused verification", err)
	}
	a.blenderPolicySHA = "invalid"
	if _, err = a.Snapshot(t.Context(), browserTestSecret(), core.p, core.c); err == nil {
		t.Fatal("invalid policy digest")
	}
}

func TestBlenderRuntimeConfigOptionalClosedPolicy(t *testing.T) {
	options := assemblyOptions(t)
	options.VideoPolicy = &mcp.DesktopVideoPolicy{Version: "0.17.108", ToolsSHA256: strings.Repeat("c", 64)}
	options.AudioPolicy = audioRuntimePolicy()
	options.BlenderPolicy = &mcp.DesktopBlenderPolicy{Origin: "https://blender.example.invalid", Version: "0.1.20", ToolsSHA256: strings.Repeat("f", 64)}
	scope := desktopconnection.RuntimeScope{StationID: browserTestID(), PublicOrigin: "https://studio.example.invalid", EnvironmentRef: "dev"}
	path := writePublicConfig(t, options, scope)
	raw, _ := os.ReadFile(path)
	var base map[string]any
	if json.Unmarshal(raw, &base) != nil {
		t.Fatal("config fixture")
	}
	valid := base["blender_policy"]
	for i, value := range []any{valid, nil, map[string]any{}, map[string]any{"origin": "https://blender.example.invalid", "version": "0.1.20", "tools_sha256": strings.Repeat("f", 64), "allow_all": true}, map[string]any{"origin": "https://blender.example.invalid/other", "version": "0.1.20", "tools_sha256": strings.Repeat("f", 64)}} {
		base["blender_policy"] = value
		b, _ := json.Marshal(base)
		if os.WriteFile(path, b, 0600) != nil {
			t.Fatal("config write")
		}
		factory, err := NewConfiguredPublicRuntimeFactory(t.Context(), path, scope, publicDependencies(options))
		if i == 0 {
			if err != nil || factory == nil {
				t.Fatal("valid Blender policy", err)
			}
		} else if err == nil || factory != nil {
			t.Fatal("invalid Blender policy", i)
		}
	}
	options.AudioPolicy = nil
	if _, err := NewPublicRuntimeFactory(options); err == nil {
		t.Fatal("Blender enabled without complete media profile")
	}
}

// Real public factory and PostgreSQL; no remote Blender/Hub client or GPU.
func TestBlenderRuntimeNativeMediaComposition(t *testing.T) {
	f := newNativeTargetFixture(t)
	f.config.NativeEntries = []nativeEntryRegistration{{"workbuddy-default", f.connection.OrganizationID, "workbuddy", desktopconnection.WorkBuddyMediaScope}}
	f.write(t)
	video := &mcp.DesktopVideoPolicy{Version: "0.17.108", ToolsSHA256: strings.Repeat("c", 64)}
	blender := &mcp.DesktopBlenderPolicy{Origin: "https://blender.example.invalid", Version: "0.1.20", ToolsSHA256: strings.Repeat("f", 64)}
	factory, _ := assembledFactoryWithBlender(t, f, video, audioRuntimePolicy(), blender, true)
	blender.Origin = "https://uncontrolled.example.invalid/other"
	runtime, err := desktopconnection.OpenRuntimeWithPublic(t.Context(), assemblyConfig(t, f), "127.0.0.1:8000", factory)
	if err != nil || runtime == nil {
		t.Fatal("complete Blender/media composition", err)
	}
	defer runtime.Close()
	if runtime.PublicHandler() == nil {
		t.Fatal("public dispatcher missing")
	}
}
