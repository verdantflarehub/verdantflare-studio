package web

import (
	"os"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
)

// LegacyBackends identifies existing host-owned proxies. Image and Video legacy
// iframe adapters are retired in favor of Wujie AppDashboards; only Blender's
// host-owned compatibility backend remains advertised when configured.
func (s *Server) LegacyBackends(_ ImageConfig, _ VideoConfig) func() map[string]string {
	return func() map[string]string {
		out := map[string]string{}
		if os.Getenv("STUDIO_BLENDER_SERVICE_TOKEN") != "" {
			if endpoint, ok := s.blenderOrigin(); ok {
				if rev := appcenter.LegacyBackendRevision("blender-host-v1", endpoint.String()); rev != "" {
					out["blender-host-v1"] = rev
				}
			}
		}
		return out
	}
}
