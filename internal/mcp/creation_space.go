package mcp

import (
	"encoding/json"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func validCreationSpaceArguments(name string, args map[string]any, projectHeader string) bool {
	if name != "project.creation_space" {
		return true
	}
	if projectHeader != "" {
		return false
	}
	switch args["action"] {
	case "lookup", "ensure":
		return len(args) == 1
	case "register_audio":
		audio, _ := args["audio"].(map[string]any)
		return len(args) == 2 && validCreationAudio(audio)
	}
	return false
}

// The Project service sends the same receipt as JSON and text. Never relay
// an independent text block, attachment, or arbitrary error details.
func creationSpaceReply(raw json.RawMessage, requestID string, status int) (map[string]any, bool) {
	var envelope map[string]any
	if json.Unmarshal(raw, &envelope) != nil {
		return nil, false
	}
	value, wrapped := envelope["structuredContent"]
	data, ok := value.(map[string]any)
	if !wrapped {
		// Older peers return the state object directly.
		return envelope, status == 200 && validSpaceState(envelope)
	}
	if !ok {
		return nil, false
	}
	failed, hasFlag := envelope["isError"]
	if hasFlag && failed != (status >= 400) {
		return nil, false
	}
	if status == 200 {
		if !validSpaceState(data) {
			return nil, false
		}
	} else if status < 400 || !validSpaceError(data, requestID) {
		return nil, false
	}
	text, err := json.Marshal(data)
	if err != nil {
		return nil, false
	}
	return map[string]any{"structuredContent": data, "content": []map[string]string{{"type": "text", "text": string(text)}}, "isError": status >= 400}, true
}

func validSpaceState(data map[string]any) bool {
	switch data["state"] {
	case "ready":
		return len(data) == 2 && project.ValidID(textOf(data, "project_id"))
	case "absent", "preparing":
		return len(data) == 1
	}
	return false
}

func validSpaceError(data map[string]any, requestID string) bool {
	if !project.ValidID(requestID) || data["request_id"] != requestID || data["message"] != "Project request failed" {
		return false
	}
	switch data["code"] {
	case "REVISION_CONFLICT":
		if details, ok := data["details"].(map[string]any); ok {
			return len(data) == 4 && len(details) == 1 && project.ValidID(textOf(details, "current_revision_id"))
		}
	case "INVALID_ARGUMENT", "PERMISSION_DENIED", "NOT_FOUND", "IDEMPOTENCY_CONFLICT", "CONTENT_NOT_READY", "DEPENDENCY_UNAVAILABLE", "UNSUPPORTED_MEDIA", "PAYLOAD_TOO_LARGE", "RATE_LIMITED", "PROJECT_BUSY", "LIFECYCLE_CONFLICT", "INTERNAL":
	default:
		return false
	}
	return len(data) == 3
}
