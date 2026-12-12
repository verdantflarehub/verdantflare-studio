package buildinfo

import "runtime/debug"

// Version and Revision are injected at link time by scripts/build.sh from
// STUDIO_VERSION and STUDIO_REVISION, for example:
//
//	-X github.com/verdantflarehub/verdantflare-studio/internal/buildinfo.Version=0.5.280
//
// The release workflow derives STUDIO_VERSION from IMAGE_VERSION, so the
// reported version always matches the image tag and is never edited by hand.
// Local builds without injection report "dev".
var (
	Version  = "dev"
	Revision = ""
)

func init() {
	if Revision != "" {
		return
	}
	// Local `go build` inside a Git checkout records the VCS revision; image
	// builds have no .git in their context and rely on STUDIO_REVISION.
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				Revision = setting.Value
				return
			}
		}
	}
}
