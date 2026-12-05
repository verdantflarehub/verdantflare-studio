package navigation

import (
	"context"
	"errors"
	"log/slog"
	"slices"
)

// DynamicRelease carries a verified navigation digest binding delivered by Core
// facts for an installed Market AppVersion. Raw declaration bytes are fetched
// directly from the application service and verified against DeclarationDigest.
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

func recordFailedDynamicNavigation(out *Catalog, key, code string) {
	if out.FailedReleases == nil {
		out.FailedReleases = map[string]string{}
	}
	out.FailedReleases[key] = code
}

func mergeDynamicNavigation(ctx context.Context, out *Catalog, artifacts map[string]string, dyn DynamicSnapshot, fetchDecl func(context.Context, string, string, string) ([]byte, error)) {
	if out == nil || len(dyn.Releases) == 0 {
		return
	}
	for _, rel := range dyn.Releases {
		k := rel.AppID + "@" + rel.AppVersion
		if !digest.MatchString(rel.DeclarationDigest) || !digest.MatchString(rel.ArtifactDigest) {
			slog.Warn("skipping dynamic navigation entry with invalid digest metadata", "appId", rel.AppID, "appVersion", rel.AppVersion)
			recordFailedDynamicNavigation(out, k, "NAVIGATION_DECLARATION_INVALID")
			continue
		}
		if artifacts != nil && artifacts[k] != rel.ArtifactDigest {
			slog.Warn("skipping dynamic navigation entry with artifact digest mismatch", "appId", rel.AppID, "appVersion", rel.AppVersion)
			recordFailedDynamicNavigation(out, k, "NAVIGATION_ARTIFACT_DIGEST_MISMATCH")
			continue
		}
		if fetchDecl == nil {
			slog.Warn("skipping dynamic navigation entry without app declaration fetcher", "appId", rel.AppID, "appVersion", rel.AppVersion)
			recordFailedDynamicNavigation(out, k, "NAVIGATION_DECLARATION_UNAVAILABLE")
			continue
		}
		raw, err := fetchDecl(ctx, rel.AppID, rel.AppVersion, rel.DeclarationDigest)
		if err != nil {
			code := "NAVIGATION_DECLARATION_UNAVAILABLE"
			if errors.Is(err, ErrInvalid) || err.Error() == "INVALID_DASHBOARD_BINDING" {
				code = "NAVIGATION_DECLARATION_DIGEST_MISMATCH"
			}
			slog.Warn("skipping invalid or unavailable dynamic navigation declaration", "appId", rel.AppID, "appVersion", rel.AppVersion, "code", code, "err", err)
			recordFailedDynamicNavigation(out, k, code)
			continue
		}
		if len(raw) == 0 || len(raw) > 64<<10 {
			slog.Warn("skipping dynamic navigation entry with invalid declaration size", "appId", rel.AppID, "appVersion", rel.AppVersion)
			recordFailedDynamicNavigation(out, k, "NAVIGATION_DECLARATION_INVALID")
			continue
		}
		binding := Binding{
			AppID:             rel.AppID,
			AppVersion:        rel.AppVersion,
			ArtifactDigest:    rel.ArtifactDigest,
			DeclarationDigest: rel.DeclarationDigest,
			Declaration:       slices.Clone(raw),
			Trusted:           true,
			Availability:      "unknown",
		}
		decl, err := decode(binding)
		if err != nil {
			slog.Warn("skipping invalid dynamic navigation declaration", "appId", rel.AppID, "appVersion", rel.AppVersion)
			recordFailedDynamicNavigation(out, k, "NAVIGATION_DECLARATION_DIGEST_MISMATCH")
			continue
		}
		if _, exists := out.Rules[decl.Entry.AccessRuleRef]; !exists {
			slog.Warn("skipping dynamic navigation entry with unknown accessRuleRef", "appId", rel.AppID, "rule", decl.Entry.AccessRuleRef)
			recordFailedDynamicNavigation(out, k, "NAVIGATION_UNKNOWN_ACCESS_RULE")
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
