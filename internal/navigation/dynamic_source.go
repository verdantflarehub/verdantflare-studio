package navigation

import (
	"log/slog"
	"slices"
)

// DynamicRelease carries a verified navigation declaration delivered by Core
// facts for an installed Market AppVersion.
type DynamicRelease struct {
	AppID             string
	AppVersion        string
	ArtifactDigest    string
	DeclarationDigest string
	Declaration       []byte
}

// DynamicSnapshot is keyed by the Core facts revision.
type DynamicSnapshot struct {
	Revision string
	Releases []DynamicRelease
}

func CloneDynamicSnapshot(in DynamicSnapshot) DynamicSnapshot {
	out := DynamicSnapshot{
		Revision: in.Revision,
		Releases: make([]DynamicRelease, len(in.Releases)),
	}
	for i, r := range in.Releases {
		r.Declaration = slices.Clone(r.Declaration)
		out.Releases[i] = r
	}
	return out
}

func mergeDynamicNavigation(out *Catalog, artifacts map[string]string, dyn DynamicSnapshot) {
	if out == nil || len(dyn.Releases) == 0 {
		return
	}
	for _, rel := range dyn.Releases {
		k := rel.AppID + "@" + rel.AppVersion
		if len(rel.Declaration) == 0 || len(rel.Declaration) > 64<<10 {
			slog.Warn("skipping dynamic navigation entry with invalid declaration size", "appId", rel.AppID, "appVersion", rel.AppVersion)
			continue
		}
		if artifacts != nil && artifacts[k] != rel.ArtifactDigest {
			slog.Warn("skipping dynamic navigation entry with artifact digest mismatch", "appId", rel.AppID, "appVersion", rel.AppVersion)
			continue
		}
		binding := Binding{
			AppID:             rel.AppID,
			AppVersion:        rel.AppVersion,
			ArtifactDigest:    rel.ArtifactDigest,
			DeclarationDigest: rel.DeclarationDigest,
			Declaration:       slices.Clone(rel.Declaration),
			Trusted:           true,
			Availability:      "unknown",
		}
		decl, err := decode(binding)
		if err != nil {
			slog.Warn("skipping invalid dynamic navigation declaration", "appId", rel.AppID, "appVersion", rel.AppVersion)
			continue
		}
		if _, exists := out.Rules[decl.Entry.AccessRuleRef]; !exists {
			slog.Warn("skipping dynamic navigation entry with unknown accessRuleRef", "appId", rel.AppID, "rule", decl.Entry.AccessRuleRef)
			continue
		}
		if prev, exists := out.Releases[k]; exists {
			if prev.DeclarationDigest != binding.DeclarationDigest || prev.ArtifactDigest != binding.ArtifactDigest {
				slog.Warn("dynamic navigation entry overrides differing static entry",
					"appId", rel.AppID, "appVersion", rel.AppVersion,
					"staticDigest", prev.DeclarationDigest, "dynamicDigest", binding.DeclarationDigest)
			}
		}
		out.Releases[k] = binding
	}
}
