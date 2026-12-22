package dashboard

import (
	"slices"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/buildinfo"
)

func TestDevCreationPinIsBoundToActorAndVerifiedBundle(t *testing.T) {
	old := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = old })
	for _, medium := range []string{"image", "video", "speech", "music"} {
		app := medium + "-mcp"
		cap := medium + ".creation"
		pin := sum([]byte(strings.Join([]string{"s", "o", "u", "install", app, "1.0.0", "decl", "assets"}, "\x00")))
		t.Setenv("STUDIO_DEV_"+strings.ToUpper(medium)+"_CREATION_PIN", pin)
		for _, test := range []string{"exact", "production", "actor", "artifact", "declaration", "origin", "app", "no-request", "not-optional", "install"} {
			actor := Actor{StationID: "s", OrganizationID: "o", UserID: "u"}
			base := RegisteredRelease{AppID: app, AppVersion: "1.0.0", DeclarationDigest: "decl", ArtifactDigest: "assets",
				Backend: Backend{Origin: "http://media.verdantflare-app.svc.cluster.local:8080"}, Grants: []string{"app.request"}}
			decl := Declaration{Dashboard: &Dashboard{OptionalCapabilities: []string{cap}}}
			buildinfo.Version = "1.0.0-dev.100"
			id := "install"
			switch test {
			case "production":
				buildinfo.Version = "1.0.0"
			case "actor":
				actor.UserID = "other"
			case "artifact":
				base.ArtifactDigest = "new"
			case "declaration":
				base.DeclarationDigest = "new"
			case "origin":
				base.Backend.Origin = "https://example.org"
			case "app":
				base.AppID = "unknown"
			case "install":
				id = "other"
			case "no-request":
				base.Grants = nil
			case "not-optional":
				decl.Dashboard.OptionalCapabilities = nil
			}
			binding := Binding{InstallationID: id, Revision: "registry", Declaration: decl, Grants: base.Grants}
			bindCreationGrants(actor, &binding, base)
			if binding.ReleaseRevision != releaseRevision(base) || (binding.Revision != "registry") != (test == "exact") {
				t.Fatalf("AppCenter release or per-user session revision mismatch: %s", test)
			}
			release := base
			grantDevCreation(actor, id, &release, decl)
			if slices.Contains(release.Grants, cap) != (test == "exact") || slices.Contains(base.Grants, cap) {
				t.Fatalf("%s %s: %v", app, test, release.Grants)
			}
		}
	}
}
