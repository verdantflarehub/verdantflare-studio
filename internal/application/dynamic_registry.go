package application

import (
	"encoding/json"
	"log/slog"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/navigation"
)

type factStudioNavigationPayload struct {
	AppID             string          `json:"appId"`
	AppVersion        string          `json:"appVersion"`
	ArtifactDigest    string          `json:"artifactDigest"`
	DeclarationDigest string          `json:"declarationDigest"`
	Declaration       json.RawMessage `json:"declaration"`
}

func (a *AppCenter) WithNavigation(n *Navigation) *AppCenter {
	a.navigation = n
	return a
}

func (a *AppCenter) WithMCPGateway(gw *mcp.Gateway) *AppCenter {
	a.mcpGateway = gw
	return a
}

// syncDynamicRegistries projects verified Core facts studio blocks into the
// Dashboard registry, Navigation registry, and MCP Gateway keyed by facts.Revision.
func (a *AppCenter) syncDynamicRegistries(facts appcenter.Facts) {
	if a == nil {
		return
	}
	dashReleases := make([]dashboard.DynamicRelease, 0)
	navReleases := make([]navigation.DynamicRelease, 0)
	mcpFacts := make([]mcp.InstalledAppFact, 0, len(facts.Items))

	for _, item := range facts.Items {
		if item.Installation == nil || item.Installation.State != "installed" {
			continue
		}
		mcpFact := mcp.InstalledAppFact{
			AppID:          item.AppID,
			InstallationID: item.Installation.InstallationID,
			AppVersion:     item.Installation.AppVersion,
			State:          item.Installation.State,
			DesiredState:   item.Installation.DesiredState,
		}
		if item.Studio != nil && item.Studio.SchemaVersion == 1 {
			if len(item.Studio.Dashboard) > 0 {
				var rel dashboard.RegisteredRelease
				if err := json.Unmarshal(item.Studio.Dashboard, &rel); err == nil && rel.AppID == item.AppID && rel.AppVersion == item.Installation.AppVersion {
					dashReleases = append(dashReleases, dashboard.DynamicRelease{
						Release:     rel,
						Declaration: append([]byte(nil), item.Studio.DashboardDeclaration...),
					})
				} else {
					slog.Warn("ignoring malformed studio.dashboard from Core facts", "appId", item.AppID, "appVersion", item.Installation.AppVersion)
				}
			}
			if len(item.Studio.Navigation) > 0 {
				var nav factStudioNavigationPayload
				if err := json.Unmarshal(item.Studio.Navigation, &nav); err == nil && nav.AppID == item.AppID && nav.AppVersion == item.Installation.AppVersion && nav.ArtifactDigest != "" && nav.DeclarationDigest != "" {
					navReleases = append(navReleases, navigation.DynamicRelease{
						AppID:             nav.AppID,
						AppVersion:        nav.AppVersion,
						ArtifactDigest:    nav.ArtifactDigest,
						DeclarationDigest: nav.DeclarationDigest,
					})
				} else {
					slog.Warn("ignoring malformed studio.navigation from Core facts", "appId", item.AppID, "appVersion", item.Installation.AppVersion)
				}
			}
			if item.Studio.MCP != nil {
				mcpFact.MCPService = item.Studio.MCP.Service
				mcpFact.MCPTools = append([]string(nil), item.Studio.MCP.Tools...)
			}
		}
		var manifest struct {
			Domain       string   `json:"group_id"`
			MediaDomain  string   `json:"media_domain"`
			Capabilities []string `json:"capabilities"`
		}
		if json.Unmarshal(item.Catalog, &manifest) == nil {
			mcpFact.MediaDomain = manifest.Domain
			switch manifest.MediaDomain {
			case "image", "music", "video", "speech", "world":
				mcpFact.MediaDomain = manifest.MediaDomain
			}
			mcpFact.Capabilities = manifest.Capabilities
		}
		mcpFacts = append(mcpFacts, mcpFact)
	}

	if a.dashboards != nil && a.dashboards.source != nil {
		a.dashboards.source.SetDynamic(dashboard.DynamicSnapshot{
			Revision: facts.Revision,
			Releases: dashReleases,
		})
	}
	if a.navigation != nil {
		a.navigation.SetDynamic(navigation.DynamicSnapshot{
			Revision: facts.Revision,
			Releases: navReleases,
		})
	}
	if a.mcpGateway != nil {
		a.mcpGateway.UpdateInstalledFacts(mcpFacts)
	}
}
