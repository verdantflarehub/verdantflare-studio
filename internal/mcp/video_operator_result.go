package mcp

import (
	"encoding/json"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func operatorTaskTool(name string) bool {
	domain, action, _ := strings.Cut(name, ".")
	switch domain {
	case "videoh3", "videolipsync", "h3motion", "h3charswap":
		return videoOperatorSubmitTools[name] || action == "status" || action == "cancel" || action == "result" || action == "preview"
	}
	return false
}

// Operator responses also serve the internal Video collector. Never copy its
// native output slots, intermediate artifacts or arbitrary error messages.
func projectOperatorTask(name string, in map[string]any, failed bool) {
	out := map[string]any{}
	for _, key := range []string{"task_id", "project_id", "app_id", "canonical_tool", "status", "stage", "request_id", "created_at", "updated_at", "route", "image_guidance", "cancellable", "cancel_requested", "version", "wait_reason", "blocking_task_id", "failed_stage", "code", "error_code", "isError"} {
		switch v := in[key].(type) {
		case string, bool, json.Number:
			out[key] = v
		}
	}
	if err, ok := in["error"].(map[string]any); ok {
		out["error"] = videoSummary(videoFields(err, "code", "stage", "retryable"))
	}
	if !failed {
		if media, ok := in["media"].(map[string]any); ok {
			out["media"] = videoSummary(videoFields(media, "sha256", "size", "mime", "width", "height", "duration_ms", "duration_seconds", "frames", "frame_rate", "video_codec", "fps"))
		}
		if in["status"] == "succeeded" {
			projectOperatorOutput(name, in, out)
		}
	}
	clear(in)
	for k, v := range out {
		in[k] = v
	}
}

func operatorReceiptMatches(reply, args map[string]any, pid string, status int) bool {
	data := reply
	for _, key := range []string{"structuredContent", "data"} {
		if nested, ok := reply[key].(map[string]any); ok {
			data = nested
			break
		}
	}
	if data["artifact_id"] == nil {
		return true
	}
	task, _ := data["task_id"].(string)
	projectID, _ := data["project_id"].(string)
	return status == 200 && task != "" && project.ValidID(projectID) &&
		(pid == "" || pid == projectID) && (args["project_id"] == nil || args["project_id"] == projectID) &&
		(args["task_id"] == nil || args["task_id"] == task)
}

func projectOperatorOutput(name string, in, out map[string]any) {
	if in["archive_pending"] == true {
		out["status"] = "archiving"
		return
	}
	id, _ := in["artifact_id"].(string)
	digest, _ := in["output_sha256"].(string)
	if !validMediaID(id) || in["output_artifact_id"] != id || !telaDigest.MatchString(digest) {
		out["status"] = "unavailable"
		return
	}
	if strings.HasPrefix(name, "h3motion.") || strings.HasPrefix(name, "h3charswap.") {
		pair, _ := in["comparison_artifact_id"].(string)
		sha, _ := in["comparison_sha256"].(string)
		if !validMediaID(pair) || pair == id || !telaDigest.MatchString(sha) {
			out["status"] = "unavailable"
			return
		}
		out["comparison_artifact_id"] = pair
		out["comparison_sha256"] = sha
	}
	out["artifact_id"] = id
	out["output_artifact_id"] = id
	out["output_sha256"] = digest
}
