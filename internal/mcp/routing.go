package mcp

import (
	"log/slog"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

const DefaultStaleTTL = 300 * time.Second

// InstalledAppFact supplies the trusted installation state and Control-verified
// release MCP declaration from Core facts.
type InstalledAppFact struct {
	AppID          string
	InstallationID string
	AppVersion     string
	State          string
	MCPService     string
	MCPTools       []string
	MediaDomain    string
	Capabilities   []string
	DesiredState   string
}

type resolvedToolRoute struct {
	ownerKey   string
	service    ServiceRegistration
	tool       ToolDefinition
	hasRelease bool
}

func (g *Gateway) currentTime() time.Time {
	if g != nil && g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *Gateway) effectiveStaleTTL() time.Duration {
	if g != nil && g.staleTTL > 0 {
		return g.staleTTL
	}
	return DefaultStaleTTL
}

// SetClock overrides the Gateway clock for deterministic TTL testing.
func (g *Gateway) SetClock(fn func() time.Time) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.now = fn
	g.mu.Unlock()
}

// SetStaleTTL configures how long the last complete tool table may continue
// serving while the etcd watch is disconnected.
func (g *Gateway) SetStaleTTL(ttl time.Duration) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.staleTTL = ttl
	g.mu.Unlock()
}

// UpdateInstalledFacts updates the authoritative Core installation + release
// MCP declarations. Uninstalling an app or changing its installationId takes
// effect immediately, even while etcd watch is disconnected.
func (g *Gateway) UpdateInstalledFacts(facts []InstalledAppFact) {
	if g == nil {
		return
	}
	next := make(map[string]InstalledAppFact, len(facts))
	for _, f := range facts {
		if strings.TrimSpace(f.AppID) == "" {
			continue
		}
		cp := f
		cp.MCPTools = slices.Clone(f.MCPTools)
		cp.Capabilities = slices.Clone(f.Capabilities)
		next[cp.AppID] = cp
	}
	g.mu.Lock()
	if g.knownReleaseApps == nil {
		g.knownReleaseApps = make(map[string]bool)
	}
	if g.knownReleaseServices == nil {
		g.knownReleaseServices = make(map[string]string)
	}
	if g.knownDeclaredOwners == nil {
		g.knownDeclaredOwners = make(map[string]string)
	}
	for appID, f := range next {
		if svc := strings.TrimSpace(f.MCPService); svc != "" {
			g.knownReleaseApps[appID] = true
			g.knownReleaseServices[svc] = appID
			for _, toolName := range f.MCPTools {
				g.knownDeclaredOwners[toolName] = appID
			}
		}
	}
	g.installedFacts = next
	g.mu.Unlock()
}

// SetWatchLostForTest marks watch disconnection without resetting an existing
// disconnect timestamp (mirroring watch retry semantics).
func (g *Gateway) markWatchLostLocked() {
	if g.watchLostAt.IsZero() {
		g.watchLostAt = g.currentTime()
	}
}

func (g *Gateway) clearWatchLostLocked() {
	g.watchLostAt = time.Time{}
}

func (g *Gateway) isStaleExpiredLocked() bool {
	if g.watchLostAt.IsZero() {
		return false
	}
	return g.currentTime().Sub(g.watchLostAt) > g.effectiveStaleTTL()
}

func endpointMatchesDeclaredService(rawEndpoint, declaredService string) bool {
	u, err := url.Parse(rawEndpoint)
	if err != nil {
		return false
	}
	// Release manifests may declare a complete MCP URL. Bind all URL
	// components, not just the hostname, so a different port/path cannot
	// claim the installed release's tools.
	if strings.Contains(declaredService, "://") {
		declared, err := url.Parse(declaredService)
		return err == nil && (declared.Scheme == "http" || declared.Scheme == "https") &&
			declared.Host != "" && declared.User == nil && u.User == nil &&
			declared.RawQuery == "" && u.RawQuery == "" && !declared.ForceQuery && !u.ForceQuery &&
			declared.Fragment == "" && u.Fragment == "" &&
			u.Scheme == declared.Scheme && strings.EqualFold(u.Host, declared.Host) &&
			u.EscapedPath() == declared.EscapedPath()
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	svc := strings.ToLower(strings.TrimSpace(declaredService))
	if host == "" || svc == "" {
		return false
	}
	return host == svc+".verdantflare-app.svc.cluster.local" || host == svc
}

func inClusterServiceEndpointMatches(rawEndpoint, declaredService string) bool {
	if strings.Contains(declaredService, "://") {
		return false
	}
	u, err := url.Parse(rawEndpoint)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	svc := strings.ToLower(strings.TrimSpace(declaredService))
	if host == "" || svc == "" {
		return false
	}
	return host == svc+".verdantflare-app.svc.cluster.local"
}

func (r ServiceRegistration) hasExplicitIdentity() bool {
	return strings.TrimSpace(r.AppID) != "" ||
		strings.TrimSpace(r.AppIDCamel) != "" ||
		strings.TrimSpace(r.InstallationID) != "" ||
		strings.TrimSpace(r.InstallationIDCamel) != ""
}

func (r ServiceRegistration) resolvedAppID() string {
	if strings.TrimSpace(r.AppID) != "" {
		return strings.TrimSpace(r.AppID)
	}
	if strings.TrimSpace(r.AppIDCamel) != "" {
		return strings.TrimSpace(r.AppIDCamel)
	}
	return strings.TrimSpace(r.Domain)
}

func (r ServiceRegistration) resolvedInstallationID() string {
	if strings.TrimSpace(r.InstallationID) != "" {
		return strings.TrimSpace(r.InstallationID)
	}
	return strings.TrimSpace(r.InstallationIDCamel)
}

// validRegistrationForKey validates the structural integrity of a runtime etcd
// registration. When releaseDeclared is true, tool names are authorized by the
// Control-verified studio.mcp.tools intersection rather than requiring a
// "<domain>." prefix (allowing e.g. world-mcp to own world.reconstruct).
func validRegistrationForKey(key string, r ServiceRegistration, releaseDeclared bool) bool {
	serviceKey := strings.TrimPrefix(key, ServicesPrefix)
	if !strings.HasPrefix(key, ServicesPrefix) || serviceKey == "" || !domainPattern.MatchString(serviceKey) {
		return false
	}
	regDomain := strings.TrimSpace(r.Domain)
	if regDomain != serviceKey {
		return false
	}
	if !endpointValid(r.Endpoint) || !endpointValid(r.HealthEndpoint) || !versionPattern.MatchString(r.Version) || r.Tools == nil {
		return false
	}
	if _, e := time.Parse(time.RFC3339, r.UpdatedAt); e != nil {
		return false
	}
	seen := map[string]bool{}
	for _, t := range r.Tools {
		if !toolPattern.MatchString(t.Name) || t.InputSchema == nil || seen[t.Name] {
			return false
		}
		if !releaseDeclared {
			if !strings.HasPrefix(t.Name, r.Domain+".") {
				return false
			}
			if t.Description == "" && !(r.Domain == "video" && pinnedVideoName(t.Name)) {
				return false
			}
		} else if t.Description == "" {
			return false
		}
		seen[t.Name] = true
	}
	return true
}

// Caller must hold g.mu exclusively: this also remembers explicit app identities.
// resolveToolTableLocked computes the deterministic tool routing table from the
// intersection of (1) Core installed facts, (2) Control release MCP declarations,
// and (3) etcd runtime registrations.
func (g *Gateway) resolveToolTableLocked() map[string]resolvedToolRoute {
	if g.isStaleExpiredLocked() {
		return map[string]resolvedToolRoute{}
	}

	// Build deterministic map of all tools owned by installed or previously
	// installed release declarations so legacy registrations can never backfill
	// a tool after its release-declared owner is deleted or uninstalled.
	declaredOwners := make(map[string]string, len(g.knownDeclaredOwners))
	for toolName, appID := range g.knownDeclaredOwners {
		declaredOwners[toolName] = appID
	}
	for appID, fact := range g.installedFacts {
		if fact.State != "installed" || strings.TrimSpace(fact.MCPService) == "" {
			continue
		}
		for _, toolName := range fact.MCPTools {
			declaredOwners[toolName] = appID
		}
	}

	if g.knownExplicitApps == nil {
		g.knownExplicitApps = make(map[string]bool)
	}
	for _, reg := range g.services {
		if strings.TrimSpace(reg.AppID) != "" || strings.TrimSpace(reg.AppIDCamel) != "" {
			g.knownExplicitApps[reg.resolvedAppID()] = true
		}
	}

	keys := make([]string, 0, len(g.services))
	for k := range g.services {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	routes := make(map[string]resolvedToolRoute)
	for _, key := range keys {
		reg := g.services[key]
		fact, hasFact := g.installedFacts[key]
		hasRelease := hasFact && strings.TrimSpace(fact.MCPService) != ""
		boundByInClusterService := false
		if !hasRelease && !reg.hasExplicitIdentity() {
			var matchedFact InstalledAppFact
			matchCount := 0
			for _, candidate := range g.installedFacts {
				if candidate.State != "installed" || strings.TrimSpace(candidate.MCPService) == "" || g.knownExplicitApps[candidate.AppID] {
					continue
				}
				if inClusterServiceEndpointMatches(reg.Endpoint, candidate.MCPService) {
					matchedFact = candidate
					matchCount++
				}
			}
			if matchCount == 1 {
				fact = matchedFact
				hasFact = true
				hasRelease = true
				boundByInClusterService = true
			} else if matchCount == 0 {
				revoked := false
				for knownSvc, knownApp := range g.knownReleaseServices {
					if inClusterServiceEndpointMatches(reg.Endpoint, knownSvc) {
						if cur, ok := g.installedFacts[knownApp]; !ok || cur.State != "installed" {
							revoked = true
							break
						}
					}
				}
				if revoked {
					continue
				}
			}
		}

		// If this app was previously managed by a release declaration and is now
		// uninstalled/removed, reject its runtime registration immediately.
		if g.knownReleaseApps[key] && (!hasFact || fact.State != "installed") {
			continue
		}

		if hasRelease {
			if fact.State != "installed" {
				continue
			}
			if !boundByInClusterService && (reg.resolvedAppID() != fact.AppID || reg.resolvedInstallationID() != fact.InstallationID) {
				g.logWarning("mcp registration identity mismatch", "key", key, "regAppId", reg.resolvedAppID(), "factAppId", fact.AppID, "regInstallationId", reg.resolvedInstallationID(), "factInstallationId", fact.InstallationID)
				continue
			}
			if !endpointMatchesDeclaredService(reg.Endpoint, fact.MCPService) {
				g.logWarning("mcp registration endpoint does not match declared service", "key", key, "endpoint", reg.Endpoint, "declaredService", fact.MCPService)
				continue
			}
			allowedTools := make(map[string]bool, len(fact.MCPTools))
			for _, t := range fact.MCPTools {
				allowedTools[t] = true
			}
			ownerKey := key
			if boundByInClusterService && strings.TrimSpace(fact.AppID) != "" {
				ownerKey = fact.AppID
			}
			for _, tool := range reg.Tools {
				if !allowedTools[tool.Name] {
					g.logWarning("mcp registration reported undeclared tool; dropping", "key", key, "tool", tool.Name)
					continue
				}
				if existing, dup := routes[tool.Name]; dup {
					if existing.hasRelease {
						if existing.ownerKey != ownerKey {
							g.logWarning("conflicting release-declared MCP tool; rejecting conflict", "tool", tool.Name, "ownerA", existing.ownerKey, "ownerB", ownerKey)
							delete(routes, tool.Name)
						}
						continue
					}
					g.logWarning("release-declared MCP tool overrides legacy registration", "tool", tool.Name, "legacy", existing.ownerKey, "owner", ownerKey)
				}
				routes[tool.Name] = resolvedToolRoute{
					ownerKey:   ownerKey,
					service:    reg,
					tool:       tool,
					hasRelease: true,
				}
			}
			continue
		}

		// Legacy registration without an in-chart studio.mcp declaration.
		legacyDomain := reg.Domain
		if legacyDomain == "" {
			legacyDomain = key
		}
		for _, tool := range reg.Tools {
			if !strings.HasPrefix(tool.Name, legacyDomain+".") {
				continue
			}
			if owner, ownedByRelease := declaredOwners[tool.Name]; ownedByRelease {
				// Never allow a legacy registration to claim or backfill a tool
				// owned by a release declaration.
				g.logWarning("legacy MCP registration conflicts with release-declared owner; dropping", "tool", tool.Name, "legacy", key, "owner", owner)
				continue
			}
			if existing, dup := routes[tool.Name]; dup {
				if existing.hasRelease {
					g.logWarning("legacy MCP registration loses to release-declared owner", "tool", tool.Name, "legacy", key, "owner", existing.ownerKey)
					continue
				}
				// Deterministic tie-breaker for legacy-only duplicates (sorted key).
				continue
			}
			routes[tool.Name] = resolvedToolRoute{
				ownerKey:   key,
				service:    reg,
				tool:       tool,
				hasRelease: false,
			}
		}
	}
	// Internal callbacks are never available via legacy or release discovery.
	for name := range routes {
		if privateTelaTool(name) || legacyMusicImport(name) || legacyVideoImport(name) || !fixedBusinessDefinition(routes[name].tool) || (name == "artifact.import" && routes[name].service.Domain != "artifact") {
			delete(routes, name)
		}
	}
	return routes
}

func (g *Gateway) logWarning(msg string, args ...any) {
	if g != nil && g.diagnosticLogger != nil {
		g.diagnosticLogger.Warn(msg, args...)
		return
	}
	slog.Warn(msg, args...)
}

func projectPreviewTool(name string) bool {
	return name == "project.thumbnail" || name == "project.thumbnail.get"
}

func fixedBusinessDefinition(t ToolDefinition) bool {
	if strings.HasPrefix(t.Name, "project.") {
		name := registeredBusinessName(t.Name)
		return !projectPreviewTool(name) && mediaTransportSchemaSafe(name, t.InputSchema, 0)
	}
	return fixedVisualDefinition(t) && fixedImageDefinition(t) && fixedSpeechDefinition(t) && fixedWorldDefinition(t) && fixedMusicDefinition(t) && fixedPhotoDefinition(t)
}
