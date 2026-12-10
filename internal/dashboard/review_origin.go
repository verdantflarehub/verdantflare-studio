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
		return rule.Path == "/api/v1/world/list" || rule.Path == "/api/v1/world/get" || worldStageBusinessPaths[rule.Path]
	}
	return false
}

// worldStageBusinessPaths are the exact L1 live-stage facade operations. The
// world content service re-checks organization, project and role on every call
// and delegates to world-mcp; no prefix or wildcard is accepted here.
var worldStageBusinessPaths = map[string]bool{
	"/api/v1/world/stage/open":            true,
	"/api/v1/world/stage/status":          true,
	"/api/v1/world/stage/control_light":   true,
	"/api/v1/world/stage/sequence_lights": true,
	"/api/v1/world/stage/set_camera":      true,
	"/api/v1/world/stage/enhancer/set":    true,
	"/api/v1/world/stage/webrtc/session":  true,
	"/api/v1/world/stage/webrtc/ice":      true,
	"/api/v1/world/stage/webrtc/close":    true,
	"/api/v1/world/stage/record_take":     true,
	"/api/v1/world/stage/close":           true,
	"/api/v1/world/stage/replay_render":   true,
}
