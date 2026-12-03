package dashboard

import "context"

type interactiveReviewKey struct{}
type includeNSFWKey struct{}

// WithInteractiveReview is set only after the browser transport verifies the
// existing session, same-origin request and dashboard envelope. It is never
// populated from App JSON, caller headers or an MCP token.
func WithInteractiveReview(ctx context.Context) context.Context {
	return context.WithValue(ctx, interactiveReviewKey{}, true)
}

// WithIncludeNSFW records whether an authenticated browser UI request opted into
// displaying 18+ (NSFW) content via the local 24h preference header.
func WithIncludeNSFW(ctx context.Context, include bool) context.Context {
	if !include {
		return ctx
	}
	return context.WithValue(ctx, includeNSFWKey{}, true)
}

// IncludeNSFW reports whether the request context carries a verified UI NSFW opt-in.
func IncludeNSFW(ctx context.Context) bool {
	v, _ := ctx.Value(includeNSFWKey{}).(bool)
	return v
}

func reviewOperation(appID, method, path string) bool {
	if method != "POST" || (appID != "project" && appID != "world") {
		return false
	}
	prefix := "/api/v1/" + appID + "/"
	if appID == "project" && (path == prefix+"crew_task" || path == prefix+"character_review") {
		return true
	}
	return path == prefix+"review/open" || path == prefix+"review/append" || path == prefix+"review/status"
}

// Content service operations authorize the actual Project/World object. App
// installation management is not a substitute for that business permission.
// Keep this exception exact; a remapped upstream or management-only rule is
// deliberately excluded.
func contentBusinessRule(appID string, rule Rule) bool {
	if rule.RequireManage || rule.Method != "POST" || rule.Path != rule.UpstreamPath {
		return false
	}
	if reviewOperation(appID, rule.Method, rule.Path) {
		return true
	}
	switch appID {
	case "project":
		return rule.Path == "/api/v1/project/list" || rule.Path == "/api/v1/project/open" ||
			rule.Path == "/api/v1/project/crew_task_list" || rule.Path == "/api/v1/project/crew_task_opinions" ||
			rule.Path == "/api/v1/project/character_import"
	case "world":
		return rule.Path == "/api/v1/world/list" || rule.Path == "/api/v1/world/get"
	}
	return false
}
