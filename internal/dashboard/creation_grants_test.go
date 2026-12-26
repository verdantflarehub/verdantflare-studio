package dashboard

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/buildinfo"
)

func TestCreationUsesRegisteredGrants(t *testing.T) {
	old := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = old })
	for _, medium := range []string{"image", "video", "music", "speech", "project"} {
		for _, version := range []string{"0.5.311", "0.5.311-dev.1"} {
			t.Run(medium+"/"+version, func(t *testing.T) {
				buildinfo.Version = version
				f := newRegisteredFixture(t)
				reg := &f.registry.Releases[0]
				reg.AppID = medium + "-mcp"
				if medium == "project" {
					reg.AppID = "project"
				}
				f.installed.AppID = reg.AppID
				decl, err := DecodeDeclaration(strings.NewReader(string(f.responses[reg.Backend.DeclarationPath])))
				if err != nil {
					t.Fatal(err)
				}
				capability := medium + ".creation"
				decl.AppID = reg.AppID
				decl.Dashboard.OptionalCapabilities = []string{capability}
				raw := marshalFixture(t, decl)
				reg.DeclarationDigest = sum(raw)
				f.responses[reg.Backend.DeclarationPath] = raw
				base := slices.Clone(reg.Grants)
				pin := []string{f.actor.StationID, f.actor.OrganizationID, f.actor.UserID, f.installed.InstallationID,
					reg.AppID, reg.AppVersion, reg.DeclarationDigest, reg.ArtifactDigest}
				t.Setenv("STUDIO_DEV_"+strings.ToUpper(medium)+"_CREATION_PIN", sum([]byte(strings.Join(pin, "\x00"))))
				resolver := New(f.source)
				f.write(t)
				if slices.Contains(openFixture(t, resolver, f.actor).GrantedCapabilities, capability) {
					t.Fatal("declaration or obsolete developer pin granted creation")
				}
				reg.Grants = append(slices.Clone(base), capability)
				f.write(t)
				launch := openFixture(t, resolver, f.actor)
				if !slices.Contains(launch.GrantedCapabilities, capability) {
					t.Fatal("registered capability missing")
				}
				reg.Grants = base
				f.write(t)
				if _, err := resolver.Check(context.Background(), f.actor, launch.DashboardSessionID); err == nil {
					t.Fatal("revoked capability survived a registration change")
				}
			})
		}
	}
}
