package mcp

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// ValidateBlenderBridgeResult checks both success and failure before forwarding
// the original bytes. The bool reports the instance's business error flag.
func ValidateBlenderBridgeResult(raw json.RawMessage) (bool, error) {
	env, err := decodeDesktopImageResult(raw)
	if err != nil {
		return false, err
	}
	failed, ok := env["isError"].(bool)
	blocks, _ := env["content"].([]any)
	structured, present := env["structuredContent"]
	fields := 2 // content and isError
	if present {
		fields++
	}
	if !ok || len(blocks) != 1 || len(env) != fields {
		return false, project.ErrDependency
	}
	block, _ := blocks[0].(map[string]any)
	if len(block) != 2 {
		return false, project.ErrDependency
	}
	text, _ := block["text"].(string)
	payload := budgetObject([]byte(text))
	if payload == nil || present && !reflect.DeepEqual(structured, payload) || !validBlenderPayload(payload) {
		return false, project.ErrDependency
	}
	return failed, nil
}

func validBlenderPayload(value any) bool {
	switch node := value.(type) {
	case map[string]any:
		for key, child := range node {
			switch key {
			case "content_ref":
				ref, _ := child.(map[string]any)
				if len(ref) != 3 {
					return false
				}
				for _, field := range []string{"store_id", "artifact_id", "version_id"} {
					id, _ := ref[field].(string)
					if !project.ValidID(id) {
						return false
					}
				}
				continue
			case "path", "project_path", "script_path", "provenance_path", "depth_path", "normal_path":
				path, _ := child.(string)
				if project.PortablePath(path) != nil {
					return false
				}
			case "total_bytes", "max_total_bytes", "reserved_bytes", "subdir_bytes":
				count, _ := child.(json.Number)
				if _, err := strconv.ParseUint(count.String(), 10, 64); err != nil {
					return false
				}
			case "data":
				if _, ok := child.(map[string]any); !ok {
					return false
				}
			default:
				if transportField(strings.ToLower(key)) {
					return false
				}
			}
			if !validBlenderPayload(child) {
				return false
			}
		}
	case []any:
		for _, item := range node {
			if !validBlenderPayload(item) {
				return false
			}
		}
	case string:
		return !imageTransport.MatchString(node)
	}
	return true
}
