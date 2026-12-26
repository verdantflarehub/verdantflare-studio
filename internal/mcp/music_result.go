package mcp

import (
	"encoding/json"
	"slices"
	"strings"
)

func musicTaskRead(name string) bool {
	return name == "music.list" || name == "music.status" || name == "music.result"
}

// Only declared containers may hold nested values. Retain json.Number so the
// gateway never rounds pagination or file sizes through a float.
var musicReadFields = map[string][]string{
	"list":        strings.Fields("tasks total limit offset"),
	"task":        strings.Fields("task_id project_id operation status delivery_status created_at updated_at duration_seconds lyrics_lrc artifact_id artifacts"),
	"history":     strings.Fields("title title_revision workflow workflow_label type_code type_label spec_label audio_length channel_label status_label model voice_model_id bpm prompt duration_formatted duration_Formatted rating content_rating can_clear_rating can_mark_rating"),
	"file":        strings.Fields("artifact_id filename media_type size sha256 created_at download_path download_url uri"),
	"rating":      strings.Fields("rating source rubric_version evaluator_model reasons reason rated_by rated_at human_cleared cleared_by cleared_at clear_note"),
	"failure":     strings.Fields("error error_code code message retryable task_id project_id status"),
	"error":       strings.Fields("code message retryable"),
	"request":     strings.Fields("project_id request_id task_id operation status"),
	"spec":        strings.Fields("engine channel operation accepting recovery text_limits bounds"),
	"text_limits": strings.Fields("lyrics instructions"),
	"bounds":      strings.Fields("candidate_number seed max_duration_seconds"),
	"range":       strings.Fields("minimum maximum"),
	// Old report-only envelopes do not have an enclosing task.
	"report": strings.Fields("media_type size download_path download_url uri plan_asset_id lyrics"),
}

func projectMusicRead(kind string, obj map[string]any) bool {
	if (kind == "task" || kind == "history") && obj["delivery_status"] != nil && obj["delivery_status"] != "completed" {
		delete(obj, "artifact_id")
		obj["artifacts"] = []any{}
	}
	for k, v := range obj {
		if !slices.Contains(musicReadFields[kind], k) &&
			!(kind == "history" && slices.Contains(musicReadFields["task"], k)) &&
			!(kind == "task" && slices.Contains(musicReadFields["report"], k)) {
			delete(obj, k)
			continue
		}
		if v == nil {
			continue
		}
		switch k {
		case "tasks", "artifacts":
			items, ok := v.([]any)
			if !ok {
				return false
			}
			child := "file"
			if k == "tasks" {
				child = "history"
			}
			for _, item := range items {
				row, ok := item.(map[string]any)
				if !ok || !projectMusicRead(child, row) {
					return false
				}
			}
		case "error", "content_rating", "text_limits", "bounds", "candidate_number", "seed", "max_duration_seconds":
			if _, text := v.(string); k == "error" && text {
				continue
			}
			child := k
			if k == "content_rating" {
				child = "rating"
			} else if kind == "bounds" {
				child = "range"
			}
			nested, ok := v.(map[string]any)
			if !ok || !projectMusicRead(child, nested) {
				return false
			}
		case "reasons":
			list, ok := v.([]any)
			if !ok {
				return false
			}
			for _, reason := range list {
				if _, ok := reason.(string); !ok {
					return false
				}
			}
		case "total", "limit", "offset", "size", "title_revision", "duration_seconds", "bpm", "minimum", "maximum":
			if _, ok := v.(json.Number); !ok {
				return false
			}
		case "can_clear_rating", "can_mark_rating", "accepting", "human_cleared", "retryable":
			if _, ok := v.(bool); !ok {
				return false
			}
		default:
			if kind == "text_limits" {
				if _, ok := v.(json.Number); !ok {
					return false
				}
			} else if _, ok := v.(string); !ok {
				return false
			}
		}
	}
	return true
}

func musicReadMatches(name string, reply, args map[string]any, projectID string) bool {
	if reply["isError"] == true {
		return true
	}
	data := reply
	for _, key := range []string{"structuredContent", "data"} {
		if obj, ok := reply[key].(map[string]any); ok {
			data = obj
			break
		}
	}
	matches := func(row map[string]any) bool {
		return (projectID == "" || row["project_id"] == projectID) &&
			(args["project_id"] == nil || row["project_id"] == args["project_id"])
	}
	if name == "music.status" && args["creation_spec"] == true {
		return data["operation"] == "music.generate" && data["engine"] == "music3"
	}
	if name == "music.status" && args["request_id"] != nil {
		return matches(data) && data["request_id"] == args["request_id"]
	}
	if name != "music.list" {
		task, _ := args["task_id"].(string)
		return task != "" && matches(data) && data["task_id"] == task
	}
	tasks, ok := data["tasks"].([]any)
	for _, item := range tasks {
		row, _ := item.(map[string]any)
		if !matches(row) {
			return false
		}
	}
	return ok
}
