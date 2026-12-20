package mcp

import "strings"

// HasMediaScope distinguishes omitted scope (the legacy API) from any
// explicit value, including invalid values such as null or an empty string.
func HasMediaScope(name string, args map[string]any) bool {
	_, present := args["scope"]
	return present && (strings.HasPrefix(name, "image.") || strings.HasPrefix(name, "video."))
}

func validPersonalMediaCall(name string, args map[string]any) bool {
	if args["scope"] != "personal" {
		return false
	}
	for _, key := range []string{"project_id", "projectId", "source_project_id", "sourceProjectId",
		"user_id", "userId", "subject_id", "subjectId", "organization_id", "organizationId", "owner_id", "ownerId"} {
		if _, supplied := args[key]; supplied {
			return false
		}
	}
	switch name {
	case "image.create", "video.generate":
		key, _ := args["idempotency_key"].(string)
		return strings.TrimSpace(key) != ""
	case "video.preflight":
		return true
	case "image.status", "video.status":
		ids := 0
		for _, field := range []string{"task_id", "video_task_id", "idempotency_key"} {
			if value, present := args[field]; present {
				s, ok := value.(string)
				if !ok || strings.TrimSpace(s) == "" || (field == "video_task_id" && name != "video.status") {
					return false
				}
				ids++
			}
		}
		return ids == 1
	}
	_, op, _ := strings.Cut(name, ".")
	switch op {
	case "import", "import_prepare", "import_chunk", "import_status", "import_commit", "import_delete",
		"list", "result", "cancel":
		return true
	}
	return false
}

// The schema declares transport support. The service must still validate the
// caller, selected route, operation and artifacts against its current policy.
func declaresPersonalScope(schema, args map[string]any) bool {
	props, _ := schema["properties"].(map[string]any)
	scope, _ := props["scope"].(map[string]any)
	if schema["type"] != "object" || scope["type"] != "string" {
		return false
	}
	// A keyed lookup must never be interpreted as an unfiltered status
	// request by a partially upgraded service.
	if _, keyed := args["idempotency_key"]; keyed {
		key, _ := props["idempotency_key"].(map[string]any)
		if key["type"] != "string" {
			return false
		}
	}
	if required, exists := schema["required"]; exists {
		keys, ok := required.([]any)
		if !ok {
			return false
		}
		for _, key := range keys {
			if s, ok := key.(string); !ok || s == "project_id" {
				return false
			}
		}
	}
	values, _ := scope["enum"].([]any)
	return len(values) == 1 && values[0] == "personal"
}
