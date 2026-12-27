package mcp

import (
	"encoding/json"
	"maps"
	"strings"
)

// Limit this contract to a single project start frame. Other reference
// layouts, personal calls and explicit frame pairs have separate contracts.
func h3ProjectStart(name string, args map[string]any) (string, bool) {
	if name != "video.preflight" && name != "video.create" && name != "video.generate" ||
		args["route"] != "h3-singularity" || args["mode"] != "reference_to_video" ||
		args["image_guidance"] != "first_frame" || args["scope"] == "personal" {
		return "", false
	}
	// In-process clients can supply concrete slices instead of []any.
	raw, err := json.Marshal(args["references"])
	var refs map[string]any
	if err != nil || json.Unmarshal(raw, &refs) != nil {
		return "", false
	}
	for _, k := range []string{"videos", "audios"} {
		if list, _ := refs[k].([]any); len(list) > 0 {
			return "", false
		}
	}
	images, _ := refs["images"].([]any)
	if len(images) != 1 {
		return "", false
	}
	image, _ := images[0].(map[string]any)
	id, _ := image["artifact_id"].(string)
	return id, image["purpose"] == "first_frame"
}

func projectH3Start(name string, data, args map[string]any, frame string, failed bool) bool {
	failure, _ := data["error"].(map[string]any)
	code, _ := failure["code"].(string)
	if failed && code != "submission_unconfirmed" {
		switch code {
		case "APP_STOPPED", "PERMISSION_DENIED", "INVALID_ARGUMENT", "UNAVAILABLE", "operator_unavailable",
			"project_access_denied", "project_unavailable",
			"frame_mapping_mismatch", "frame_unavailable", "invalid_frame_pair", "first_frame_not_supported",
			"runtime_not_ready", "runtime_unavailable", "runtime_rejected", "capability_not_supported",
			"first_frame_canvas_mismatch", "first_frame_requires_image", "invalid_reference":
		default:
			code = "generation_failed"
		}
		clear(data)
		data["error"] = map[string]any{"code": code}
		return true
	}
	rows, _ := data["reference_mapping"].([]any)
	if len(rows) != 1 || !validMediaID(frame) || data["image_guidance"] != "first_frame" ||
		!failed && (data["error"] != nil || data["error_code"] != nil) {
		return false
	}
	row, _ := rows[0].(map[string]any)
	if row["artifact_id"] != frame || row["purpose"] != "first_frame" || row["tag"] != "<Picture 1>" || row["role"] != "images" {
		return false
	}
	data["reference_mapping"] = []any{videoFields(row, "artifact_id", "purpose", "tag", "role")}
	if name == "video.preflight" {
		if failed || !validH3StartPreflight(data, args) {
			return false
		}
		out := videoFields(data, "status", "prompt", "input_digest", "image_guidance", "reference_mapping",
			"reference_media", "resolved_output", "postprocess", "project_id", "route", "can_submit", "blocked_reason",
			"paid", "requires_channel_account", "runtime_readiness", "operator_app_id", "wake_on_task", "runtime_verified", "submission_lookup")
		clear(data)
		maps.Copy(data, out)
	} else {
		pid, _ := args["project_id"].(string)
		key, _ := args["idempotency_key"].(string)
		task := videoResultTask(data)
		if pid == "" || key == "" || task == "" || data["task_id"] != task || hasVideoField(data, "video_task_id") && data["video_task_id"] != task ||
			data["project_id"] != pid || data["request_id"] != key || data["route"] != args["route"] {
			return false
		}
		switch data["status"] {
		case "queued", "warming", "running", "succeeded":
		default:
			return false
		}
		if failed {
			if data["status"] != "queued" {
				return false
			}
			clear(data)
			data["error"] = map[string]any{"code": code}
			data["task_id"], data["request_id"] = task, key
			return true
		}
		out := videoFields(data, "status", "task_id", "video_task_id", "project_id", "request_id", "route", "image_guidance", "reference_mapping", "created_at", "resolved_output")
		clear(data)
		maps.Copy(data, out)
	}
	return cleanBusinessData(data, false, true, 0)
}

func validH3StartPreflight(data, args map[string]any) bool {
	prompt, _ := args["prompt"].(string)
	echo, _ := data["prompt"].(string)
	digest, _ := data["input_digest"].(string)
	if data["status"] != "validated" || strings.TrimSpace(prompt) == "" || strings.TrimSpace(prompt) != strings.TrimSpace(echo) ||
		hasVideoField(data, "route") && data["route"] != args["route"] ||
		!strings.HasPrefix(digest, "sha256:") || !projectTransferSHA(strings.TrimPrefix(digest, "sha256:")) {
		return false
	}
	if pid, present := data["project_id"]; present {
		requested, _ := args["project_id"].(string)
		if requested == "" || pid != requested {
			return false
		}
	}
	if hasVideoField(data, "runtime_readiness") && (data["runtime_readiness"] != "operator_managed" ||
		data["operator_app_id"] != "video-engine-cluster" || data["wake_on_task"] != true) {
		return false
	}
	output, _ := data["resolved_output"].(map[string]any)
	media, _ := data["reference_media"].(map[string]any)
	images, _ := media["images"].([]any)
	if len(images) != 1 {
		return false
	}
	image, _ := images[0].(map[string]any)
	for _, key := range []string{"width", "height", "frames"} {
		number, _ := output[key].(json.Number)
		if n, err := number.Int64(); err != nil || n <= 0 || key != "frames" && image[key] != number {
			return false
		}
	}
	media["images"] = []any{videoFields(image, "type", "width", "height", "video_codec", "has_audio")}
	for _, key := range []string{"videos", "audios"} {
		if value, present := media[key]; present {
			if rows, ok := value.([]any); !ok || len(rows) != 0 {
				return false
			}
		}
	}
	data["reference_media"] = videoFields(media, "images", "videos", "audios")
	return true
}
