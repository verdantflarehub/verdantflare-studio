package mcp

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// Check the public property tree, including alternate draft modes. The
// manifest file is the only input that has a path and version triple.
func worldSchemaFields(schema map[string]any, at string, depth int) bool {
	if depth > 64 {
		return false
	}
	props, _ := schema["properties"].(map[string]any)
	for key, value := range props {
		field, _ := value.(map[string]any)
		k := strings.ToLower(key)
		single, many := mediaIDFields(k, false)
		if transportField(k) || single || many || k == "manifest_ref" {
			switch {
			case at == "world.draft.manifest.files[]" && key == "path":
				if field["type"] != "string" {
					return false
				}
			case at == "world.draft.manifest.files[]" && key == "content_ref":
				p, _ := field["properties"].(map[string]any)
				if len(p) != 3 || p["store_id"] == nil || p["artifact_id"] == nil || p["version_id"] == nil {
					return false
				}
			case at == "world.draft.manifest.files[].content_ref" && (key == "store_id" || key == "artifact_id"):
				if field["type"] != "string" {
					return false
				}
			default:
				return false
			}
		}
		if !worldSchemaFields(field, at+"."+key, depth+1) {
			return false
		}
	}
	if items, ok := schema["items"].(map[string]any); ok && !worldSchemaFields(items, at+"[]", depth+1) {
		return false
	}
	for _, kind := range []string{"oneOf", "anyOf", "allOf"} {
		branches, _ := schema[kind].([]any)
		for _, v := range branches {
			branch, _ := v.(map[string]any)
			if !worldSchemaFields(branch, at, depth+1) {
				return false
			}
		}
	}
	return true
}

// Only draft commit accepts a package manifest. Resolving an existing file
// instead uses its World or project locator, never a caller-provided ref.
func validWorldBusinessInput(name string, args map[string]any) bool {
	if name == "world.job_result" && !validResultLocator(args, "job_id") {
		return false
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var fields map[string]any
	if d.Decode(&fields) != nil {
		return false
	}
	if name == "world.draft" && fields["mode"] == "commit" {
		manifest, _ := fields["manifest"].(map[string]any)
		if files, exists := manifest["files"]; exists {
			list, ok := files.([]any)
			if !ok {
				return false
			}
			for _, item := range list {
				file, _ := item.(map[string]any)
				path, _ := file["path"].(string)
				if project.PortablePath(path) != nil || !worldContentRef(file["content_ref"]) {
					return false
				}
				// This is a detached JSON copy. Validate the rest of each file below.
				delete(file, "path")
				delete(file, "content_ref")
			}
		}
	}
	return visitWorldFields(name, fields, false, 0)
}

func worldContentRef(value any) bool {
	ref, _ := value.(map[string]any)
	return len(ref) == 3 && worldIDs(ref, "store_id", "artifact_id", "version_id")
}

func worldIDs(obj map[string]any, keys ...string) bool {
	for _, k := range keys {
		id, _ := obj[k].(string)
		if !project.ValidID(id) {
			return false
		}
	}
	return true
}

func worldPackageResult(name string) bool {
	switch name {
	case "world.draft", "world.get", "world.register", "world.commit_status", "world.list", "world.review_open", "world.review_append", "world.review_status", "world.job_result", "world.publish", "world.stage.replay_status":
		return true
	}
	return false
}

// World manifests and review evidence contain fixed versions for old packages.
// Preserve whole validated references, never arbitrary descendants of a ref.
func visitWorldFields(name string, value any, output bool, depth int) bool {
	if depth > 64 {
		return false
	}
	switch o := value.(type) {
	case []any:
		for _, child := range o {
			if !visitWorldFields(name, child, output, depth+1) {
				return false
			}
		}
	case string:
		return !imageTransport.MatchString(o)
	case map[string]any:
		take := output && name == "world.stage.record_take" && depth == 0 && worldIDs(o, "artifact_store_id", "artifact_id", "artifact_version_id")
		for key, child := range o {
			k := strings.ToLower(key)
			text, isText := child.(string)
			if output {
				if take && (key == "artifact_store_id" || key == "artifact_id" || key == "artifact_version_id") {
					continue
				}
				if worldPackageResult(name) {
					switch key {
					case "manifest_ref", "content_ref":
						if child == nil || worldContentRef(child) {
							continue
						}
						return false
					case "path", "spz_path":
						if o["content_ref"] != nil || key == "spz_path" && name == "world.job_result" {
							if project.PortablePath(text) != nil {
								return false
							}
							continue
						}
					}
				}
				if _, number := child.(json.Number); number && strings.HasSuffix(k, "_bytes") {
					continue
				}
				if key == "field_path" && isText && !strings.ContainsAny(text, "/\\:") {
					continue
				}
			}
			single, many := mediaIDFields(k, false)
			if output && single && validMediaID(text) {
				continue
			}
			forbidden := transportField(k) || single || many || k == "_meta" || k == "structuredcontent" || k == "input_preview" || k == "output_preview" || k == "artifact_store_id" || k == "artifact_version_id" || k == "manifest_ref"
			if isText {
				free := key == "body" || key == "name" || key == "q" || key == "description" || key == "text"
				forbidden = forbidden || inlineMedia.MatchString(text) || !free && imageTransport.MatchString(text)
			}
			if forbidden {
				if !output {
					return false
				}
				delete(o, key)
				continue
			}
			if !isText && !visitWorldFields(name, child, output, depth+1) {
				return false
			}
		}
	}
	return true
}
