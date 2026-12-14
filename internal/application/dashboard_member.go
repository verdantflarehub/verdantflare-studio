package application

import (
	"context"
	"slices"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/navigation"
)

func isDashboardMember(i identityContext) bool {
	return len(i.Roles) == 1 && i.Roles[0] == "member" && slices.Contains(i.Scopes, "identity:read") && !slices.Contains(i.Scopes, "app:manage")
}

// Apply the same allowlist at discovery and open. These applications
// authorize the actual content separately from installation management.
func memberContentApp(appID string) bool {
	return appID == "project" || appID == "world" || appID == "viewer"
}

// Core reserves /app-installations for administrators. Use only the member's
// own scope-bound facts. Never publish a reader's partial view as a registry.
func (s *Station) memberReleases(ctx context.Context, token, requestID string, actor dashboard.Actor) ([]dashboard.InstalledRelease, error) {
	scope := appcenter.Scope{UserID: actor.UserID, OrganizationID: actor.OrganizationID, StationID: actor.StationID, AuthorizationEpoch: actor.AuthorizationEpoch}
	facts, res := s.fetchBindingFacts(ctx, token, requestID, scope)
	switch res.Status {
	case 200:
	case 401, 403:
		return nil, dashboard.ErrDenied
	case 502:
		return nil, dashboard.ErrInvalid
	default:
		return nil, dashboard.ErrUnavailable
	}
	return memberReleasesFromFacts(facts, time.Now())
}

func memberReleasesFromFacts(facts appcenter.Facts, now time.Time) ([]dashboard.InstalledRelease, error) {
	fresh := func(t time.Time) bool { return !t.After(now.Add(2*time.Second)) && now.Before(t.Add(15*time.Second)) }
	if !fresh(facts.GeneratedAt) {
		return nil, dashboard.ErrUnavailable
	}
	seen, apps := map[string]bool{}, map[string]bool{}
	var out []dashboard.InstalledRelease
	for _, f := range facts.Items {
		i := f.Installation
		if i == nil || i.State != "installed" {
			continue
		}
		if seen[i.InstallationID] || !installationPath.MatchString("installations/"+i.InstallationID) {
			return nil, dashboard.ErrInvalid
		}
		seen[i.InstallationID] = true
		if !memberContentApp(f.AppID) {
			continue
		}
		if apps[f.AppID] || i.Revision < 1 || !dashboardAppVersion.MatchString(i.AppVersion) {
			return nil, dashboard.ErrInvalid
		}
		apps[f.AppID] = true
		if i.DesiredState == "stopped" || f.Service.State != "ready" || f.Service.ObservedAt == nil || !fresh(*f.Service.ObservedAt) {
			continue
		}
		out = append(out, dashboard.InstalledRelease{InstallationID: i.InstallationID, AppID: f.AppID, AppVersion: i.AppVersion, StationID: facts.Scope.StationID, OrganizationID: facts.Scope.OrganizationID, State: i.State, Revision: i.Revision})
	}
	return out, nil
}

func memberNavigation(catalog navigation.Catalog, releases []dashboard.InstalledRelease) []navigation.Binding {
	var out []navigation.Binding
	for _, i := range releases {
		b, ok := catalog.Releases[i.AppID+"@"+i.AppVersion]
		if !ok || b.AppID != i.AppID || b.AppVersion != i.AppVersion {
			continue
		}
		b.InstallationID, b.OrganizationID, b.StationID, b.State = i.InstallationID, i.OrganizationID, i.StationID, i.State
		out = append(out, b)
	}
	return out
}
