package mcp

import (
	"encoding/json"
	"strings"
)

// Reconstruction selects files from a project revision. Draft manifests
// have their own relative paths and version references outside this contract.
func worldMediaTarget(name string) string {
	domain, op, _ := strings.Cut(name, ".")
	var action string
	switch domain {
	case "world", "worldmirror", "world3dgs", "worldcapture":
		action = "reconstruct"
	case "worlddlss5":
		action = "enhance"
	default:
		return ""
	}
	if op != "budget" && op != action {
		return ""
	}
	return domain + "." + action
}

func worldMediaField(key string) bool {
	switch key {
	case "project_id", "prior_revision_id", "route", "input_file_ids", "idempotency_key", "request_id":
		return true
	}
	return false
}

func fixedWorldDefinition(tool ToolDefinition) bool {
	target := worldMediaTarget(tool.Name)
	if target != "" && !mediaTransportSchemaSafe(tool.Name, tool.InputSchema, 0) {
		return false
	}
	if target == "" || target != tool.Name {
		return !strings.HasPrefix(tool.Name, "world.") || worldSchemaFields(tool.InputSchema, tool.Name, 0)
	}
	props, _ := tool.InputSchema["properties"].(map[string]any)
	for key, raw := range props {
		if !worldMediaField(key) {
			return false
		}
		if key == "input_file_ids" {
			schema, _ := raw.(map[string]any)
			items, _ := schema["items"].(map[string]any)
			if schema["type"] != "array" || items["type"] != "string" {
				return false
			}
		}
	}
	return true
}

func validWorldMediaArguments(name string, args map[string]any) bool {
	if name == "world.budget" && args["tool"] != "world.reconstruct" {
		op, _ := args["tool"].(string)
		if strings.HasPrefix(op, "world.") && op != "world.budget" {
			nested, _ := args["arguments"].(map[string]any)
			return len(args) == 2 && nested != nil && validWorldBusinessInput(op, nested)
		}
	}
	target := worldMediaTarget(name)
	if target == "" {
		return !strings.HasPrefix(name, "world.") || validWorldBusinessInput(name, args)
	}
	if target != name {
		// The existing budget router owns target visibility and 404s.
		if args["tool"] != target {
			return true
		}
		nested, _ := args["arguments"].(map[string]any)
		if len(args) != 2 || nested == nil {
			return false
		}
		args = nested
	}
	for key, value := range args {
		if !worldMediaField(key) {
			return false
		}
		if key != "input_file_ids" {
			s, ok := value.(string)
			if !ok || imageTransport.MatchString(s) {
				return false
			}
			continue
		}
		// Check typed slices as well as decoded JSON arrays.
		raw, err := json.Marshal(value)
		var ids []string
		if err != nil || json.Unmarshal(raw, &ids) != nil || len(ids) == 0 {
			return false
		}
		for _, id := range ids {
			if id == "" || id == "." || id == ".." || strings.TrimSpace(id) != id || strings.ContainsAny(id, "/\\:\r\n\x00") || strings.HasPrefix(id, "art_") || strings.HasPrefix(id, "vfa1_") {
				return false
			}
		}
	}
	return true
}
