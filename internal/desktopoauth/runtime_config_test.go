package desktopoauth

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

func writePublicConfig(t *testing.T, options PublicRuntimeOptions, scope desktopconnection.RuntimeScope) string {
	t.Helper()
	// Explicit JSON spelling exercises the operator-facing file format rather
	// than relying on the decoder's internal structs to generate its own input.
	pin := func(version, digest string) map[string]string {
		return map[string]string{"version": version, "tools_sha256": digest}
	}
	ingress := []string{}
	for _, prefix := range options.TrustedIngress {
		ingress = append(ingress, prefix.String())
	}
	navigation := []map[string]string{}
	for _, n := range options.Navigation {
		navigation = append(navigation, map[string]string{
			"provider_ref": n.ProviderRef, "origin": n.Origin, "path": n.Path,
			"request_parameter": n.RequestParameter, "state_parameter": n.StateParameter, "mode": n.Mode,
		})
	}
	config := map[string]any{
		"schema_version": 1, "station_id": scope.StationID, "public_origin": scope.PublicOrigin, "environment_ref": scope.EnvironmentRef,
		"source_salt_file": options.SourceSaltFile, "native_target_config_file": options.NativeTargetConfigFile,
		"artifact_store_id": options.ArtifactStoreID, "trusted_ingress": ingress, "navigation": navigation,
		"policy": map[string]any{"project": pin(options.Policy.Project.Version, options.Policy.Project.ToolsSHA256),
			"world": pin(options.Policy.World.Version, options.Policy.World.ToolsSHA256), "artifact": pin(options.Policy.Artifact.Version, options.Policy.Artifact.ToolsSHA256)},
		"image_policy": pin(options.ImagePolicy.Version, options.ImagePolicy.ToolsSHA256),
	}
	if options.VideoPolicy != nil {
		config["video_policy"] = pin(options.VideoPolicy.Version, options.VideoPolicy.ToolsSHA256)
	}
	if options.AudioPolicy != nil {
		config["audio_policy"] = map[string]any{"music": pin(options.AudioPolicy.Music.Version, options.AudioPolicy.Music.ToolsSHA256), "speech": pin(options.AudioPolicy.Speech.Version, options.AudioPolicy.Speech.ToolsSHA256)}
	}
	if options.BlenderPolicy != nil {
		config["blender_policy"] = map[string]string{"origin": options.BlenderPolicy.Origin, "version": options.BlenderPolicy.Version, "tools_sha256": options.BlenderPolicy.ToolsSHA256}
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "public-runtime.json")
	if os.WriteFile(path, raw, 0600) != nil {
		t.Fatal("fixture config write")
	}
	return path
}

func publicDependencies(options PublicRuntimeOptions) PublicRuntimeDependencies {
	return PublicRuntimeDependencies{options.Intents, options.Gateway, options.Management, options.Logger}
}

func TestPublicRuntimeConfigScopeAndInertConstruction(t *testing.T) {
	options := assemblyOptions(t)
	scope := desktopconnection.RuntimeScope{StationID: browserTestID(), PublicOrigin: "https://studio.example.invalid", EnvironmentRef: "dev"}
	path := writePublicConfig(t, options, scope)
	factory, err := NewConfiguredPublicRuntimeFactory(t.Context(), path, scope, publicDependencies(options))
	if err != nil || factory == nil {
		t.Fatal("valid static config", err)
	}
	// No referenced file exists, no Core/pool is supplied, and no handler runs.
	// Reading static config must not open secrets, create a pool or do discovery.
	for _, mutate := range []func(*desktopconnection.RuntimeScope){
		func(s *desktopconnection.RuntimeScope) { s.StationID = browserTestID() },
		func(s *desktopconnection.RuntimeScope) { s.PublicOrigin = "https://other.example.invalid" },
		func(s *desktopconnection.RuntimeScope) { s.EnvironmentRef = "prod" },
	} {
		wrong := scope
		mutate(&wrong)
		if s, h, e := factory(t.Context(), nil, wrong); s != nil || h != nil || !errors.Is(e, ErrInvalid) {
			t.Fatal("factory reused outside original binding", e)
		}
		if f, e := NewConfiguredPublicRuntimeFactory(t.Context(), path, wrong, publicDependencies(options)); f != nil || !errors.Is(e, ErrInvalid) {
			t.Fatal("config accepted for wrong binding", e)
		}
	}
	if s, h, e := factory(t.Context(), nil, scope); s != nil || h != nil || !errors.Is(e, ErrUnavailable) {
		t.Fatal("static config replaced required Runtime dependencies", e)
	}
}

func TestPublicRuntimeConfigRejectsUnsafeAndAmbiguousInput(t *testing.T) {
	options := assemblyOptions(t)
	scope := desktopconnection.RuntimeScope{StationID: browserTestID(), PublicOrigin: "https://studio.example.invalid", EnvironmentRef: "dev"}
	path := writePublicConfig(t, options, scope)
	raw, _ := os.ReadFile(path)
	base := string(raw)
	saltJSON, _ := json.Marshal(options.SourceSaltFile)
	cases := map[string]string{
		"duplicate":         strings.Replace(base, `"schema_version":1`, `"schema_version":1,"schema_version":1`, 1),
		"case_alias":        strings.Replace(base, `"schema_version"`, `"Schema_Version"`, 1),
		"missing":           strings.Replace(base, `"schema_version":1,`, "", 1),
		"null":              strings.Replace(base, `"trusted_ingress":[]`, `"trusted_ingress":null`, 1),
		"tail":              base + "{}",
		"unknown":           strings.Replace(base, `"schema_version":1`, `"schema_version":1,"allow_all":true`, 1),
		"schema":            strings.Replace(base, `"schema_version":1`, `"schema_version":2`, 1),
		"relative_secret":   strings.Replace(base, string(saltJSON), `"source-salt"`, 1),
		"discovery_pin":     strings.Replace(base, `"version":"0.1.0"`, `"version":"latest"`, 1),
		"digest":            strings.Replace(base, strings.Repeat("a", 64), "bad", 1),
		"all_ingress":       strings.Replace(base, `"trusted_ingress":[]`, `"trusted_ingress":["0.0.0.0/0"]`, 1),
		"unmasked":          strings.Replace(base, `"trusted_ingress":[]`, `"trusted_ingress":["192.0.2.1/24"]`, 1),
		"mapped":            strings.Replace(base, `"trusted_ingress":[]`, `"trusted_ingress":["::ffff:192.0.2.0/120"]`, 1),
		"duplicate_ingress": strings.Replace(base, `"trusted_ingress":[]`, `"trusted_ingress":["192.0.2.0/24","192.0.2.0/24"]`, 1),
		"navigation":        strings.Replace(base, `"mode":"query"`, `"mode":"unknown"`, 1),
	}
	for name, changed := range cases {
		t.Run(name, func(t *testing.T) {
			if changed == base || os.WriteFile(path, []byte(changed), 0600) != nil {
				t.Fatal("fixture did not change")
			}
			if factory, err := NewConfiguredPublicRuntimeFactory(t.Context(), path, scope, publicDependencies(options)); factory != nil || !errors.Is(err, ErrInvalid) {
				t.Fatal("unsafe configuration accepted", err)
			}
		})
	}
}

func TestPublicRuntimeConfigRequiresFilesContextAndAuthority(t *testing.T) {
	options := assemblyOptions(t)
	scope := desktopconnection.RuntimeScope{StationID: browserTestID(), PublicOrigin: "https://studio.example.invalid", EnvironmentRef: "dev"}
	path := writePublicConfig(t, options, scope)
	deps := publicDependencies(options)
	for _, mutate := range []func(*PublicRuntimeDependencies){
		func(d *PublicRuntimeDependencies) { var p *connectionIntentFixture; d.Intents = p },
		func(d *PublicRuntimeDependencies) { d.Gateway = nil },
		func(d *PublicRuntimeDependencies) { d.Management = nil },
		func(d *PublicRuntimeDependencies) { d.Logger = nil },
	} {
		changed := deps
		mutate(&changed)
		if factory, err := NewConfiguredPublicRuntimeFactory(t.Context(), path, scope, changed); factory != nil || !errors.Is(err, ErrInvalid) {
			t.Fatal("missing dependency silently replaced", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ctx := range []context.Context{nil, ctx} {
		if f, e := NewConfiguredPublicRuntimeFactory(ctx, path, scope, deps); f != nil || !errors.Is(e, ErrInvalid) {
			t.Fatal("invalid context accepted", e)
		}
	}
	for _, file := range []string{"relative", filepath.Dir(path), path + ".missing"} {
		if f, e := NewConfiguredPublicRuntimeFactory(t.Context(), file, scope, deps); f != nil || e == nil || strings.Contains(e.Error(), file) {
			t.Fatal("invalid file accepted or path disclosed")
		}
	}
	if os.WriteFile(path, []byte(strings.Repeat(" ", maxPublicRuntimeConfig+1)), 0600) != nil {
		t.Fatal("fixture oversized file")
	}
	if f, e := NewConfiguredPublicRuntimeFactory(t.Context(), path, scope, deps); f != nil || !errors.Is(e, ErrUnavailable) {
		t.Fatal("unbounded config accepted", e)
	}
}
