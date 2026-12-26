package dashboard

import (
	"context"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

type interactiveReviewKey struct{}
type includeNSFWKey struct{}

var musicTaskID = regexp.MustCompile(`^task_[0-9a-f]{12}$`)
var musicArtifactID = regexp.MustCompile(`^art_[0-9a-f]{32}$`)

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
	if appID == "project" && (path == prefix+"delivery_import" || path == prefix+"crew_task" || path == prefix+"character_review") {
		return true
	}
	return path == prefix+"review/open" || path == prefix+"review/append" || path == prefix+"review/status"
}

// Origin projection is separate from contentBusinessRule: adding a human UI
// route must never grant an installation-management permission exception.
func reviewOriginOperation(appID, method, path string) bool {
	if reviewOperation(appID, method, path) || (appID == "project" && method == "POST" && path == "/api/v1/project/edit") {
		return true
	}
	if appID == "music-mcp" && method == "POST" {
		parts := strings.Split(strings.TrimPrefix(path, "/music"), "/")
		if len(parts) != 5 || parts[0] != "" {
			return false
		}
		return (parts[1] == "api" && parts[2] == "tasks" && musicTaskID.MatchString(parts[3]) && parts[4] == "content-rating") ||
			(parts[1] == "internal" && parts[2] == "content-ratings" &&
				(musicTaskID.MatchString(parts[3]) || musicArtifactID.MatchString(parts[3])) && (parts[4] == "mark" || parts[4] == "clear"))
	}
	if appID != "speech-mcp" || method != "POST" {
		return false
	}
	path = strings.TrimPrefix(path, "/speech")
	parts := strings.Split(path, "/")
	if len(parts) != 5 || parts[0] != "" {
		return false
	}
	id, err := uuid.Parse(parts[3])
	if err != nil || id.Version() != 7 || id.Variant() != uuid.RFC4122 || id.String() != parts[3] {
		return false
	}
	return (parts[1] == "api" && parts[2] == "tasks" && (parts[4] == "content-rating" || parts[4] == "review")) ||
		(parts[1] == "internal" && parts[2] == "content-ratings" && (parts[4] == "mark" || parts[4] == "clear"))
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
		return rule.Path == "/api/v1/project/delete" || rule.Path == "/api/v1/project/restore" || rule.Path == "/api/v1/project/lifecycle_status" ||
			rule.Path == "/api/v1/project/list" || rule.Path == "/api/v1/project/open" ||
			rule.Path == "/api/v1/project/create" || rule.Path == "/api/v1/project/collaboration" || rule.Path == "/api/v1/project/shot_input" || rule.Path == "/api/v1/project/run_status" || rule.Path == "/api/v1/project/drama_rewrite_available" || rule.Path == "/api/v1/project/drama_rewrite" || rule.Path == "/api/v1/project/edit" || rule.Path == "/api/v1/project/commit_status" ||
			rule.Path == "/api/v1/project/thumbnail" || rule.Path == "/api/v1/project/character_cards" || rule.Path == "/api/v1/project/use_asset" ||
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
