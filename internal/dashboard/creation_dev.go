package dashboard

import (
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/buildinfo"
)

var creationDevVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+-dev\.[1-9][0-9]*$`)

// A per-actor permission changes the session binding, never the release
// revision shared by AppCenter and OpenChecked. Do not mutate either cache.
func bindCreationGrants(actor Actor, binding *Binding, release RegisteredRelease) {
	binding.ReleaseRevision = releaseRevision(release)
	grantDevCreation(actor, binding.InstallationID, &release, binding.Declaration)
	if !slices.Equal(binding.Grants, release.Grants) {
		binding.Grants = release.Grants
		binding.Revision = sum([]byte(binding.Revision + ":" + releaseRevision(release)))
	}
}

// A temporary platform grant for one user and exact, verified in-cluster
// bundle. Never mutate the shared probe cache or grant an app API rule.
func grantDevCreation(actor Actor, id string, release *RegisteredRelease, declaration Declaration) {
	if !creationDevVersion.MatchString(buildinfo.Version) || declaration.Dashboard == nil ||
		!isInClusterAppOrigin(release.Backend.Origin) || !slices.Contains(release.Grants, "app.request") {
		return
	}
	var name, env string
	switch release.AppID {
	case "image-mcp":
		name, env = "image.creation", "STUDIO_DEV_IMAGE_CREATION_PIN"
	case "video-mcp":
		name, env = "video.creation", "STUDIO_DEV_VIDEO_CREATION_PIN"
	case "music-mcp":
		name, env = "music.creation", "STUDIO_DEV_MUSIC_CREATION_PIN"
	case "speech-mcp":
		name, env = "speech.creation", "STUDIO_DEV_SPEECH_CREATION_PIN"
	default:
		return
	}
	if !slices.Contains(declaration.Dashboard.OptionalCapabilities, name) || slices.Contains(release.Grants, name) {
		return
	}
	parts := []string{actor.StationID, actor.OrganizationID, actor.UserID, id, release.AppID, release.AppVersion, release.DeclarationDigest, release.ArtifactDigest}
	if os.Getenv(env) == sum([]byte(strings.Join(parts, "\x00"))) {
		release.Grants = append(slices.Clone(release.Grants), name)
	}
}
