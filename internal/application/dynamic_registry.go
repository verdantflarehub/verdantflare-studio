package application

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"slices"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/navigation"
)

const maxScopedDynamicRegistries = 64

type scopedDynamicFacts struct {
	dash []dashboard.DynamicRelease
	nav  []navigation.DynamicRelease
	mcp  []mcp.InstalledAppFact
}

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

	scopeKey := facts.Scope.StationID + ":" + facts.Scope.OrganizationID
	a.dynamicMu.Lock()
	defer a.dynamicMu.Unlock()
	if a.dynamicByScope == nil {
		a.dynamicByScope = make(map[string]scopedDynamicFacts)
	}
	if len(dashReleases) == 0 && len(navReleases) == 0 && len(mcpFacts) == 0 {
		delete(a.dynamicByScope, scopeKey)
	} else {
		if _, exists := a.dynamicByScope[scopeKey]; !exists && len(a.dynamicByScope) >= maxScopedDynamicRegistries {
			keys := make([]string, 0, len(a.dynamicByScope))
			for k := range a.dynamicByScope {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			delete(a.dynamicByScope, keys[0])
		}
		a.dynamicByScope[scopeKey] = scopedDynamicFacts{
			dash: dashReleases,
			nav:  navReleases,
			mcp:  mcpFacts,
		}
	}

	scopeKeys := make([]string, 0, len(a.dynamicByScope))
	for k := range a.dynamicByScope {
		scopeKeys = append(scopeKeys, k)
	}
	slices.Sort(scopeKeys)

	mergedDash := make([]dashboard.DynamicRelease, 0, len(dashReleases))
	seenDash := make(map[string]bool)
	mergedNav := make([]navigation.DynamicRelease, 0, len(navReleases))
	seenNav := make(map[string]bool)
	mergedMCP := make([]mcp.InstalledAppFact, 0, len(mcpFacts))
	seenMCP := make(map[string]bool)
	for _, k := range scopeKeys {
		scoped := a.dynamicByScope[k]
		for _, item := range scoped.dash {
			relKey := item.Release.AppID + "@" + item.Release.AppVersion
			if !seenDash[relKey] {
				seenDash[relKey] = true
				mergedDash = append(mergedDash, item)
			}
		}
		for _, item := range scoped.nav {
			navKey := item.AppID + "@" + item.AppVersion
			if !seenNav[navKey] {
				seenNav[navKey] = true
				mergedNav = append(mergedNav, item)
			}
		}
		for _, item := range scoped.mcp {
			if !seenMCP[item.AppID] {
				seenMCP[item.AppID] = true
				mergedMCP = append(mergedMCP, item)
			}
		}
	}
	slices.SortFunc(mergedDash, func(x, y dashboard.DynamicRelease) int {
		kx := x.Release.AppID + "@" + x.Release.AppVersion
		ky := y.Release.AppID + "@" + y.Release.AppVersion
		if kx < ky {
			return -1
		}
		if kx > ky {
			return 1
		}
		return 0
	})
	slices.SortFunc(mergedNav, func(x, y navigation.DynamicRelease) int {
		kx := x.AppID + "@" + x.AppVersion
		ky := y.AppID + "@" + y.AppVersion
		if kx < ky {
			return -1
		}
		if kx > ky {
			return 1
		}
		return 0
	})

	if a.dashboards != nil && a.dashboards.source != nil {
		a.dashboards.source.SetDynamic(dashboard.DynamicSnapshot{
			Revision: facts.Revision,
			Releases: mergedDash,
		})
	}
	if a.navigation != nil {
		navRevision := ""
		if len(mergedNav) > 0 {
			rawNav, _ := json.Marshal(mergedNav)
			sumNav := sha256.Sum256(rawNav)
			navRevision = "sha256:" + hex.EncodeToString(sumNav[:])
		}
		a.navigation.SetDynamic(navigation.DynamicSnapshot{
			Revision: navRevision,
			Releases: mergedNav,
		})
	}
	if a.mcpGateway != nil {
		a.mcpGateway.UpdateInstalledFacts(mergedMCP)
	}
}
