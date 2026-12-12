package dashboard

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
)

// DynamicRelease is a verified studio.dashboard entry delivered by Core facts
// from an installed Market AppVersion.
type DynamicRelease struct {
	Release     RegisteredRelease
	Declaration []byte
}

// DynamicSnapshot carries the latest Core facts revision and all dynamic
// releases extracted from that facts snapshot.
type DynamicSnapshot struct {
	Revision string
	Releases []DynamicRelease
}

func cloneDynamicRelease(in DynamicRelease) DynamicRelease {
	out := in
	out.Release.Grants = slices.Clone(in.Release.Grants)
	out.Release.Rules = slices.Clone(in.Release.Rules)
	if len(in.Release.InstanceEntries) > 0 {
		entries := make([]InstanceEntry, len(in.Release.InstanceEntries))
		for i, e := range in.Release.InstanceEntries {
			e.Rules = slices.Clone(e.Rules)
			entries[i] = e
		}
		out.Release.InstanceEntries = entries
	}
	out.Declaration = slices.Clone(in.Declaration)
	return out
}

// SetDynamic atomically updates the Core-delivered dynamic release overlay.
// Only verified entries passing full release validation are retained.
func (s *RegisteredSource) SetDynamic(snapshot DynamicSnapshot) {
	if s == nil {
		return
	}
	valid := make([]DynamicRelease, 0, len(snapshot.Releases))
	seen := make(map[string]bool, len(snapshot.Releases))
	for _, item := range snapshot.Releases {
		key := item.Release.AppID + "@" + item.Release.AppVersion
		if seen[key] || !validRegisteredRelease(item.Release) {
			slog.Warn("ignoring invalid dynamic dashboard release", "appId", item.Release.AppID, "appVersion", item.Release.AppVersion)
			continue
		}
		seen[key] = true
		valid = append(valid, cloneDynamicRelease(item))
	}
	// Core facts revisions are scoped to the reading principal (user and
	// authorization epoch), so any other viewer would change snapshot.Revision.
	// Dashboard bindings must only change with the releases they serve;
	// otherwise every App Center read retires all open dashboard sessions.
	revision := ""
	if len(valid) > 0 {
		raw, _ := json.Marshal(valid)
		revision = sum(raw)
	}
	s.mu.Lock()
	s.dynamicRevision = revision
	s.dynamicReleases = valid
	s.mu.Unlock()
}

// DynamicRevision returns the latest Core facts revision applied to this source.
func (s *RegisteredSource) DynamicRevision() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dynamicRevision
}

func (s *RegisteredSource) snapshotDynamic() (string, []DynamicRelease) {
	if s == nil {
		return "", nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.dynamicReleases) == 0 {
		return s.dynamicRevision, nil
	}
	out := make([]DynamicRelease, len(s.dynamicReleases))
	for i, item := range s.dynamicReleases {
		out[i] = cloneDynamicRelease(item)
	}
	return s.dynamicRevision, out
}

func validRegisteredRelease(release RegisteredRelease) bool {
	if !identifier.MatchString(release.AppID) || !version.MatchString(release.AppVersion) ||
		!digest.MatchString(release.DeclarationDigest) || !digest.MatchString(release.ArtifactDigest) ||
		!identifier.MatchString(release.AppAPIPolicyRef) || release.Grants == nil || release.Rules == nil ||
		len(release.Grants) > 128 || len(release.Rules) > 128 || !validBackend(release.Backend) {
		return false
	}
	if !validInstanceEntries(release.InstanceEntries) {
		return false
	}
	grants := map[string]bool{}
	for _, grant := range release.Grants {
		if !identifier.MatchString(grant) || grants[grant] {
			return false
		}
		grants[grant] = true
	}
	return validRules(release.Rules)
}

func mergeStaticAndDynamicRegistry(staticReg Registry, staticRev string, hasStatic bool, dynRev string, dynamic []DynamicRelease) (Registry, string, map[string][]byte, error) {
	if !hasStatic && len(dynamic) == 0 {
		return Registry{}, "", nil, ErrUnavailable
	}
	merged := make([]RegisteredRelease, 0, len(staticReg.Releases)+len(dynamic))
	indexByKey := make(map[string]int, len(staticReg.Releases)+len(dynamic))
	for _, rel := range staticReg.Releases {
		key := rel.AppID + "@" + rel.AppVersion
		indexByKey[key] = len(merged)
		merged = append(merged, rel)
	}
	dynDecls := make(map[string][]byte, len(dynamic))
	for _, item := range dynamic {
		key := item.Release.AppID + "@" + item.Release.AppVersion
		if idx, exists := indexByKey[key]; exists {
			prev := merged[idx]
			if prev.DeclarationDigest != item.Release.DeclarationDigest || prev.ArtifactDigest != item.Release.ArtifactDigest || prev.Backend != item.Release.Backend {
				slog.Warn("dynamic dashboard release overrides differing static entry",
					"appId", item.Release.AppID, "appVersion", item.Release.AppVersion,
					"staticArtifact", prev.ArtifactDigest, "dynamicArtifact", item.Release.ArtifactDigest)
			}
			merged[idx] = item.Release
		} else {
			indexByKey[key] = len(merged)
			merged = append(merged, item.Release)
		}
		// Mark every dynamic release key so RegisteredEntries fetches raw declaration
		// bytes directly from the application service rather than trusting Control's
		// jsonb-reordered copy.
		dynDecls[key] = item.Declaration
	}
	if len(merged) > maxRegistryReleases {
		return Registry{}, "", nil, ErrInvalid
	}
	outReg := Registry{SchemaVersion: 1, Releases: merged}
	rev := staticRev
	if len(dynamic) > 0 || rev == "" {
		raw, _ := json.Marshal(struct {
			Static  string              `json:"static"`
			Dynamic string              `json:"dynamic"`
			Items   []RegisteredRelease `json:"items"`
		}{staticRev, dynRev, merged})
		rev = strings.TrimPrefix(sum(raw), "sha256:")
	}
	return outReg, rev, dynDecls, nil
}

func validateDynamicDeclarationBytes(release RegisteredRelease, entry *RegisteredEntry, raw []byte) error {
	if len(raw) == 0 || len(raw) > 64<<10 || sum(raw) != release.DeclarationDigest {
		return ErrInvalid
	}
	declaration, err := DecodeDeclaration(bytes.NewReader(raw))
	if err != nil {
		return ErrInvalid
	}
	page := declaration.Dashboard
	if page == nil || page.AppAPIPolicyRef != release.AppAPIPolicyRef || !strings.HasPrefix(page.EntryRef, release.Backend.AssetPrefix) {
		return ErrInvalid
	}
	_, err = validateDefinition(Binding{
		AppID:          release.AppID,
		AppVersion:     release.AppVersion,
		Revision:       entry.Revision,
		ArtifactDigest: release.ArtifactDigest,
		Declaration:    declaration,
		Grants:         release.Grants,
		Rules:          release.Rules,
	})
	entry.Quality = "known"
	switch {
	case err == nil:
		entry.Availability, entry.ReasonCode = "available", ""
		return nil
	case err == ErrUnsupported:
		entry.Availability, entry.ReasonCode = "incompatible", "HOST_UNSUPPORTED"
		return nil
	case err == ErrDenied:
		entry.Availability, entry.ReasonCode = "denied", "PERMISSION_DENIED"
		return nil
	default:
		return ErrInvalid
	}
}
