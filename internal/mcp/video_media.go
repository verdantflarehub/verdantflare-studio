package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
)

func legacyVideoImport(name string) bool {
	switch name {
	case "video.import", "video.import_prepare", "video.import_chunk", "video.import_status", "video.import_commit":
		return true
	}
	return false
}

func validVideoArguments(name string, args map[string]any) bool {
	if name == "video.result" {
		for key := range args {
			switch key {
			case "task_id", "video_task_id", "execution_proof_only", "scope", "project_id":
			default:
				return false
			}
		}
	}
	domain, _, _ := strings.Cut(name, ".")
	switch domain {
	case "video", "videoh3", "h3charswap", "h3motion", "videolipsync":
		return validVideoFields(args)
	}
	return true
}

func validVideoFields(value any) bool {
	switch node := value.(type) {
	case []any:
		for _, item := range node {
			if !validVideoFields(item) {
				return false
			}
		}
	case map[string]any:
		for k, v := range node {
			key := strings.ToLower(k)
			switch key {
			case "original", "import_id", "content_ref", "source_content_ref", "url", "uri", "path", "base64", "data_b64", "chunks", "content_path", "download_path", "local_path":
				return false
			}
			if strings.HasSuffix(key, "_url") || strings.HasSuffix(key, "_base64") {
				return false
			}
			if (key == "artifact_id" || strings.HasSuffix(key, "_artifact_id")) && v != nil {
				id, _ := v.(string)
				if !validMediaID(id) {
					return false
				}
			}
			if !validVideoFields(v) {
				return false
			}
		}
	}
	return true
}

func videoReadTool(name string) bool {
	switch name {
	case "video.status", "video.cancel", "video.list", "video.result":
		return true
	}
	return false
}

// Older peers can duplicate private transport data in the text reply.
// Rebuild both representations from the same public task or proof.
func videoReadResult(raw json.RawMessage) (json.RawMessage, bool) {
	var reply struct {
		Structured map[string]any `json:"structuredContent"`
		IsError    bool           `json:"isError"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&reply) != nil {
		return nil, false
	}
	if reply.Structured == nil && !reply.IsError {
		return nil, false
	}
	data := videoSummary(reply.Structured)
	if reply.IsError && data["error"] == nil {
		data["error"] = map[string]any{"code": "video_error"}
	}
	text, _ := json.Marshal(data)
	out, err := json.Marshal(map[string]any{"structuredContent": data, "content": []any{map[string]string{"type": "text", "text": string(text)}}, "isError": reply.IsError})
	return out, err == nil
}

func videoSummary(data map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range data {
		switch key {
		case "artifact_id", "output_artifact_id":
			if id, ok := value.(string); ok && validMediaID(id) {
				out[key] = id
			}
		case "delivery", "collection":
			if s, ok := value.(string); ok {
				out[key] = s
				continue
			}
			fallthrough
		case "order", "error", "media", "execution_proof", "parameters":
			if obj, ok := value.(map[string]any); ok {
				out[key] = videoSummary(obj)
			}
		case "tasks", "orders", "outputs", "inputs", "image_guides":
			if rows, ok := value.([]any); ok {
				items := []any{}
				for _, item := range rows {
					if obj, ok := item.(map[string]any); ok {
						items = append(items, videoSummary(obj))
					}
				}
				out[key] = items
			}
		case "task_id", "video_task_id", "project_id", "order_id", "status", "service", "route",
			"runtime_route", "stage", "created_at", "updated_at", "needs_attention", "progress", "request_id", "idempotency_key",
			"title", "operator_app_id", "canonical_tool", "image_guidance", "input_digest", "cancellation", "acceptance", "generation",
			"validation", "integrity", "output_id", "output_count",
			"stored_count", "readable_count", "validated_count", "recovery_count", "mismatch_count", "total", "offset", "limit",
			"code", "retryable", "sha256", "size", "mime", "width", "height", "duration_ms",
			"frames", "frame_rate", "video_codec", "schema_version", "service_id", "run_id", "state",
			"model_id", "prompt_sha256", "duration_seconds", "aspect_ratio", "quality_profile", "audio_guidance", "fps",
			"resolution", "mode", "purpose", "label":
			switch value.(type) {
			case string, json.Number, bool:
				out[key] = value
			}
		}
	}
	return out
}
