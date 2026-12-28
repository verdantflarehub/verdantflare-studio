package mcp

import (
	"encoding/json"
	"mime"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// Project documents can contain relative file names and retained internal
// references. Those exceptions do not apply to arbitrary tool arguments.
func projectDocumentField(name, key string, root bool) bool {
	switch name {
	case "project.create":
		return root && key == "entry_path"
	case "project.commit":
		return !root && (key == "path" || key == "content_ref" || key == "store_id")
	case "project.crew_task":
		return !root && key == "file"
	}
	return false
}

func validProjectDocument(name string, args map[string]any) bool {
	if !strings.HasPrefix(name, "project.") || name == "project.creation_space" {
		return true
	}
	data, ok := normalizedBusinessArgs(args)
	return ok && validDocumentValue(name, data, 0)
}

func validDocumentValue(scope string, v any, depth int) bool {
	if depth > 64 {
		return false
	}
	switch x := v.(type) {
	case string:
		return !inlineMedia.MatchString(x)
	case []any:
		for _, item := range x {
			if !validDocumentValue(scope, item, depth+1) {
				return false
			}
		}
	case map[string]any:
		if projectAttachment(x) || scope == "update" && !validDocumentUpdate(x) {
			return false
		}
		for k, item := range x {
			next := ""
			switch scope {
			case "project.create":
				if k == "entry_path" {
					if project.PortablePath(textOf(x, k)) != nil {
						return false
					}
					continue
				}
			case "project.commit":
				if k == "changes" || k == "manifest" {
					next = k
				}
			case "changes":
				if k == "upsert_files" {
					next = "update"
				}
			case "manifest":
				if k == "files" {
					next = "retained"
				}
				if k == "extensions" {
					next = "extension"
				}
			case "extension":
				// Extension objects own their field names. Check embedded media strings.
				next = scope
				if k == "data" || k == "content" || k == "path" || k == "file" {
					if !validDocumentValue(next, item, depth+1) {
						return false
					}
					continue
				}
			case "project.crew_task":
				if k == "submission" {
					next = k
				}
			case "submission":
				if k == "file" {
					if !validDocumentValue("", item, depth+1) {
						return false
					}
					continue
				}
			case "update", "retained":
				if k == "path" {
					if project.PortablePath(textOf(x, k)) != nil {
						return false
					}
					continue
				}
				if k == "content_ref" {
					if !validDocumentRef(item) {
						return false
					}
					continue
				}

			}
			if transportField(strings.ToLower(k)) || !validDocumentValue(next, item, depth+1) {
				return false
			}
		}
	}
	return true
}

func validDocumentRef(value any) bool {
	ref, _ := value.(map[string]any)
	return len(ref) == 3 && project.ValidID(textOf(ref, "store_id")) && project.ValidID(textOf(ref, "artifact_id")) && project.ValidID(textOf(ref, "version_id"))
}

// Keep the three Project write forms disjoint. Only plain text and JSON
// are eligible for the existing inline document path.
func validDocumentUpdate(file map[string]any) bool {
	_, fixed := file["artifact_id"]
	_, hash := file["sha256"]
	_, ref := file["content_ref"]
	_, text := file["text"]
	_, kind := file["mime"]
	if fixed || hash {
		return !ref && !text && !kind && validMediaID(textOf(file, "artifact_id")) && projectTransferSHA(textOf(file, "sha256"))
	}
	switch file["role"] {
	case "image", "video", "audio":
		return false
	}
	if ref {
		return !text && !kind
	}
	media, _, err := mime.ParseMediaType(textOf(file, "mime"))
	_, ok := file["text"].(string)
	return ok && err == nil && (strings.HasPrefix(media, "text/") || media == "application/json")
}

// A proposal is only for the requested draft, shot or literal selection.
// Project omits empty optional target fields, but preserves excerpt whitespace.
func rewriteReceiptMatches(obj, args map[string]any, failed bool) bool {
	if failed {
		for key := range obj {
			switch key {
			case "code", "message", "request_id", "details":
			default:
				return false
			}
		}
		return textOf(obj, "code") != ""
	}
	text := textOf(obj, "text")
	if len(obj) != 5 || text == "" || len(text) > 128<<10 || strings.ContainsRune(text, 0) ||
		!project.ValidID(textOf(obj, "project_id")) || obj["project_id"] != args["project_id"] ||
		!project.ValidID(textOf(obj, "revision_id")) || obj["revision_id"] != args["expected_revision_id"] ||
		!project.ValidID(textOf(obj, "operation_id")) || obj["operation_id"] != args["operation_id"] {
		return false
	}
	request, ok := normalizedBusinessArgs(args)
	target, _ := request["target"].(map[string]any)
	if !ok || textOf(target, "kind") == "" || textOf(target, "key") == "" {
		return false
	}
	for _, field := range []string{"episode", "scene", "excerpt"} {
		if target[field] == "" {
			delete(target, field)
		}
	}
	return sameContent(target, obj["target"])
}

// Do not strip fields from a saved manifest: doing so could turn a later
// round trip into a destructive edit. Reject an invalid response as a unit.
func validProjectReply(value any, depth int) bool {
	if depth > 64 {
		return false
	}
	switch node := value.(type) {
	case string:
		return !inlineMedia.MatchString(node)
	case []any:
		for _, item := range node {
			if !validProjectReply(item, depth+1) {
				return false
			}
		}
	case map[string]any:
		if projectAttachment(node) {
			return false
		}
		for key, item := range node {
			k := strings.ToLower(key)
			if transportField(k) {
				switch k {
				case "path", "entry_path", "filename":
					if project.PortablePath(textOf(node, key)) != nil {
						return false
					}
				case "store_id":
					if !project.ValidID(textOf(node, key)) {
						return false
					}
				case "content_ref":
					if !validDocumentRef(item) {
						return false
					}
				case "file", "content", "data":
					// Namespaced document metadata.
				default:
					if _, ok := item.(json.Number); !ok || !strings.HasSuffix(k, "_bytes") {
						return false
					}
				}
			}
			if !validProjectReply(item, depth+1) {
				return false
			}
		}
	}
	return true
}

// JSON extensions may contain ordinary data. They cannot contain an MCP
// attachment even when the block is nested under a document-owned key.
func projectAttachment(node map[string]any) bool {
	switch strings.ToLower(textOf(node, "type")) {
	case "audio", "image", "video", "resource", "resource_link":
		for _, key := range []string{"data", "resource", "uri", "blob"} {
			if _, found := node[key]; found {
				return true
			}
		}
	}
	return false
}
