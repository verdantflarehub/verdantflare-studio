package mcp

import (
	"bytes"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// image.import is now a fixed-ID binding. Historical byte schemas are never callable.
func legacyImageImport(name string) bool {
	return strings.HasPrefix(name, "image.import_") && name != "image.import_delete"
}

func fixedImageDefinition(t ToolDefinition) bool {
	if t.Name != "image.import" {
		return !legacyImageImport(t.Name)
	}
	props, _ := t.InputSchema["properties"].(map[string]any)
	pid, _ := props["project_id"].(map[string]any)
	purpose, _ := props["purpose"].(map[string]any)
	return t.InputSchema["type"] == "object" && t.InputSchema["additionalProperties"] == false &&
		len(props) == 3 && pid["type"] == "string" && operatorArtifactSchema(props["artifact_id"]) &&
		purpose["type"] == "string" && schemaStringSet(purpose["enum"], "reference", "source", "mask", "style") &&
		schemaStringSet(t.InputSchema["required"], "project_id", "artifact_id", "purpose")
}

func schemaStringSet(value any, names ...string) bool {
	items, ok := value.([]any)
	if !ok || len(items) != len(names) {
		return false
	}
	for _, name := range names {
		if !slices.Contains(items, any(name)) {
			return false
		}
	}
	return true
}

var imageTransport = regexp.MustCompile(`(?i)(?:https?|file|ftp|blob)://|data:[^,]*;base64,|` + inlineMediaPattern)

func validImageArguments(name string, args map[string]any) bool {
	domain, _, _ := strings.Cut(name, ".")
	switch domain {
	case "image", "imagegen", "imageedit", "imagemoss", "imagesr", "facefusion":
	default:
		return true
	}
	if legacyImageImport(name) {
		return false
	}
	// Image uses this top-level boolean to select a fixed version. Keep the
	// transport filter on every other field, including nested switches.
	if name == "image.result" {
		task, _ := args["task_id"].(string)
		if strings.TrimSpace(task) == "" {
			return false
		}
		for key, v := range args {
			switch key {
			case "task_id", "original":
			case "project_id":
				if pid, _ := v.(string); !project.ValidID(pid) {
					return false
				}
			case "scope":
				if !validPersonalMediaCall(name, args) {
					return false
				}
			case "execution_proof_only":
				if _, ok := v.(bool); !ok {
					return false
				}
			case "output_index", "turn":
				n := frameNumber(v)
				if n < 0 || key == "turn" && n == 0 {
					return false
				}
			default:
				return false
			}
		}
		if value, present := args["original"]; present {
			original, ok := value.(bool)
			if !ok || original && args["execution_proof_only"] == true {
				return false
			}
			args = maps.Clone(args)
			delete(args, "original")
		}
	}
	if name == "image.import" {
		pid, _ := args["project_id"].(string)
		id, _ := args["artifact_id"].(string)
		switch args["purpose"] {
		case "reference", "source", "mask", "style":
			return len(args) == 3 && project.ValidID(pid) && validMediaID(id)
		}
		return false
	}
	if name == "image.budget" {
		target, _ := args["tool"].(string)
		if legacyImageImport(target) || target == "image.import" || target == "image.import_delete" {
			return false
		}
	}
	if name == "image.import_delete" {
		for key := range args {
			switch key {
			case "project_id", "import_id", "idempotency_key", "sha256", "source_version_id":
			default:
				return false
			}
		}
		for _, v := range args {
			if v != nil {
				if s, ok := v.(string); !ok || imageTransport.MatchString(s) {
					return false
				}
			}
		}
		return true
	}
	return validBusinessMedia(args, "image")
}

func imageReceiptTool(name string) bool {
	switch name {
	case "image.status", "image.wait", "image.list", "image.result", "image.cancel", "image.archive_for_video", "image.import", "image.import_delete", "image.create", "image.generate", "image.create_set", "image.edit", "image.inpaint", "image.upscale", "image.faceswap", "image.faceswap_status", "image.rate_content":
		return true
	}
	return false
}

var imageReceiptToken = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,164}$`)

func imageReceiptFields(data map[string]any, depth int) (map[string]any, bool) {
	if depth > 12 {
		return nil, false
	}
	out := map[string]any{}
	for key, value := range data {
		switch key {
		case "artifact_id":
			if value == nil {
				continue
			}
			id, _ := value.(string)
			if !validMediaID(id) {
				return nil, false
			}
			out[key] = id
		case "sha256":
			if value == nil {
				continue
			}
			sha, _ := value.(string)
			if !projectTransferSHA(sha) {
				return nil, false
			}
			out[key] = sha
		case "mime", "media_type":
			switch value {
			case "image/png", "image/jpeg", "image/webp":
				out[key] = value
			}
		case "outputs", "tasks", "items", "results", "orders", "order", "execution_proof", "result", "error", "turns", "images", "summary":
			switch v := value.(type) {
			case map[string]any:
				group, ok := imageReceiptFields(v, depth+1)
				if !ok {
					return nil, false
				}
				out[key] = group
			case []any:
				group := make([]any, 0, len(v))
				for _, item := range v {
					obj, ok := item.(map[string]any)
					if !ok {
						return nil, false
					}
					entry, ok := imageReceiptFields(obj, depth+1)
					if !ok {
						return nil, false
					}
					group = append(group, entry)
				}
				out[key] = group
			case string:
				if key == "error" && imageErrorCode(v) && len(v) <= 128 {
					out[key] = v
				}
			}
		case "task_id", "project_id", "order_id", "request_id", "session_id", "status", "phase", "engine", "model", "duration_seconds",
			"turn", "index", "output_index", "result_kind", "generation", "collection", "validation", "delivery", "can_recover",
			"width", "height", "expected_aspect_ratio", "size", "size_bytes", "received_count", "available_count", "output_count", "readable_count",
			"missing_count", "partial", "mismatch_count", "collection_failed", "cancellation_requested", "completed", "failed", "pending", "canceled",
			"total", "count", "limit", "offset", "has_more", "upstream_request_count", "rating", "error_code", "code", "retryable", "success",
			"needs_attention", "created_at", "execution_started_at", "updated_at", "purpose", "idempotency_key", "archive_required":
			switch v := value.(type) {
			case bool, json.Number:
				out[key] = v
			case string:
				if imageReceiptToken.MatchString(v) && !strings.HasPrefix(v, "art-") && !strings.HasPrefix(v, "art_") && !strings.HasPrefix(v, "data:") && !strings.HasPrefix(v, "file:") {
					out[key] = v
				}
			}
		}
	}
	return out, true
}

// Older status replies omit the project on task reads and the key on
// submission lookups. A wait reply may identify the project only in result.
func matchesImagePoll(args, raw, data map[string]any, pid string) bool {
	task, _ := data["task_id"].(string)
	if _, present := raw["task_id"]; present && task == "" {
		return false
	}
	if requested, ok := args["task_id"].(string); ok && requested != "" && task != "" && task != requested {
		return false
	}
	if project, present := raw["project_id"]; present {
		reported, _ := project.(string)
		if reported == "" || pid != "" && reported != pid {
			return false
		}
		pid = reported
	}
	if key, keyed := args["idempotency_key"].(string); keyed && task != "" {
		if args["project_id"] != nil && raw["project_id"] != args["project_id"] {
			return false
		}
		if echoed, present := raw["idempotency_key"]; present && echoed != key {
			return false
		}
	}
	if result, present := raw["result"]; present && result != nil {
		nested, ok := result.(map[string]any)
		if !ok || task == "" || nested["task_id"] != nil && nested["task_id"] != task ||
			pid != "" && nested["project_id"] != nil && nested["project_id"] != pid ||
			nested["artifact_id"] != nil && nested["artifact_id"] != raw["artifact_id"] {
			return false
		}
	}
	return task != "" || raw["artifact_id"] == nil
}

// Rebuild text from the same projected receipt. Legacy text and attachments
// are never a fallback when a peer omits the structured result.
func imageReadResult(name string, args map[string]any, projectID string, raw json.RawMessage) (json.RawMessage, bool) {
	var reply struct {
		Data   map[string]any `json:"structuredContent"`
		Failed bool           `json:"isError"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&reply) != nil || reply.Data == nil && !reply.Failed {
		return nil, false
	}
	data, ok := imageReceiptFields(reply.Data, 0)
	if !ok {
		return nil, false
	}
	if reply.Failed {
		if data["error"] == nil {
			data["error"] = map[string]any{"code": "image_error"}
		}
		if name == "image.import" {
			failure, _ := data["error"].(map[string]any)
			code, _ := failure["code"].(string)
			if text, ok := data["error"].(string); ok {
				code = text
			}
			if len(code) > 128 || !imageErrorCode(code) {
				code = "image_error"
			}
			safe := map[string]any{"code": code}
			if retryable, ok := failure["retryable"].(bool); ok {
				safe["retryable"] = retryable
			}
			data = map[string]any{"error": safe}
		}
	} else if name == "image.status" || name == "image.wait" {
		if !matchesImagePoll(args, reply.Data, data, projectID) {
			return nil, false
		}
	} else if name == "image.import" {
		pid, _ := args["project_id"].(string)
		reported, present := reply.Data["project_id"]
		if !validImageArguments(name, args) || projectID != "" && pid != projectID || present && reported != pid ||
			reply.Data["error"] != nil || reply.Data["error_code"] != nil ||
			data["status"] != "completed" || data["artifact_id"] != args["artifact_id"] || data["purpose"] != args["purpose"] {
			return nil, false
		}
		data = videoFields(data, "status", "artifact_id", "purpose")
	} else if name == "image.archive_for_video" {
		if data["status"] != "archived" || data["sha256"] != args["expected_sha256"] || !imageReceiptMedia(data, "size") {
			return nil, false
		}
		data = videoFields(data, "status", "artifact_id", "sha256", "size", "media_type")
	} else if name == "image.result" && data["status"] == "completed" {
		if !validImageOutput(data, args, projectID) {
			return nil, false
		}
	}
	envelope, err := imagePublicResult(data, reply.Failed)
	if err != nil {
		return nil, false
	}
	encoded, err := json.Marshal(envelope)
	return encoded, err == nil
}

func imageReceiptMedia(data map[string]any, sizeKey string) bool {
	size, _ := data[sizeKey].(json.Number)
	n, err := size.Int64()
	return err == nil && n > 0 && data["artifact_id"] != nil && data["sha256"] != nil && data["media_type"] != nil
}

func validImageOutput(data, args map[string]any, pid string) bool {
	original := args["original"] == true
	if original != (data["result_kind"] == "original") {
		return false
	}
	task, _ := data["task_id"].(string)
	projectID, _ := data["project_id"].(string)
	if task == "" || task != args["task_id"] || projectID == "" || pid != "" && projectID != pid {
		return false
	}
	rows, ok := data["outputs"].([]any)
	count, _ := data["received_count"].(json.Number)
	n, err := count.Int64()
	if !ok || err != nil || n != int64(len(rows)) {
		return false
	}
	if len(rows) == 0 {
		return data["error"] == "original_only" && data["artifact_id"] == nil
	}
	seen := map[int64]bool{}
	for i, row := range rows {
		slot, _ := row.(map[string]any)
		index, _ := slot["index"].(json.Number)
		idx, err := index.Int64()
		if !original && slot["delivery"] == "original_only" {
			return false
		}
		if err != nil || idx < 0 || seen[idx] || !imageReceiptMedia(slot, "size_bytes") {
			return false
		}
		seen[idx] = true
		if i == 0 {
			for _, key := range []string{"artifact_id", "sha256", "size_bytes", "media_type", "index"} {
				if data[key] != slot[key] {
					return false
				}
			}
		}
	}
	return true
}
