package mcp

import "strings"

func photoDomainTool(name string) bool {
	return strings.HasPrefix(name, "tryon.") || strings.HasPrefix(name, "photocraft.")
}

func photoSourceTool(name string) bool {
	switch name {
	case "photocraft.document.inspect", "photocraft.portrait_retouch", "photocraft.color_grade",
		"photocraft.apply_sfx_makeup", "photocraft.add_atmosphere", "photocraft.composite_patch", "photocraft.export_review":
		return true
	}
	return false
}

func photoRequired(schema map[string]any, name string) bool {
	keys, _ := schema["required"].([]any)
	for _, key := range keys {
		if key == name {
			return true
		}
	}
	return false
}

func fixedPhotoDefinition(t ToolDefinition) bool {
	if (strings.HasPrefix(t.Name, "tryon.") || strings.HasPrefix(t.Name, "photocraft.")) && !mediaTransportSchemaSafe(t.Name, t.InputSchema, 0) {
		return false
	}
	props, _ := t.InputSchema["properties"].(map[string]any)
	if t.Name == "tryon.create" {
		person, _ := props["person"].(map[string]any)
		choices, _ := person["oneOf"].([]any)
		fixed := false
		for _, choice := range choices {
			branch, _ := choice.(map[string]any)
			fields, _ := branch["properties"].(map[string]any)
			if _, legacy := fields["upload"]; legacy {
				return false
			}
			if _, photo := fields["artifact_id"]; photo {
				consent, _ := fields["consent"].(map[string]any)
				if !operatorArtifactSchema(fields["artifact_id"]) || consent["const"] != true ||
					!photoRequired(branch, "artifact_id") || !photoRequired(branch, "consent") {
					return false
				}
				fixed = true
			}
		}
		return fixed && photoRequired(t.InputSchema, "person")
	}
	if !photoSourceTool(t.Name) {
		return true
	}
	for _, name := range []string{"source_file_id", "patch_file_id", "mask_file_id"} {
		if _, old := props[name]; old {
			return false
		}
	}
	if !operatorArtifactSchema(props["source_artifact_id"]) || !photoRequired(t.InputSchema, "source_artifact_id") {
		return false
	}
	return t.Name != "photocraft.composite_patch" || (operatorArtifactSchema(props["patch_artifact_id"]) &&
		photoRequired(t.InputSchema, "patch_artifact_id") && operatorArtifactSchema(props["mask_artifact_id"]))
}

func validPhotoArguments(name string, args map[string]any) bool {
	domain, _, _ := strings.Cut(name, ".")
	if domain != "tryon" && domain != "photocraft" {
		return true
	}
	if name == domain+".budget" {
		target, _ := args["tool"].(string)
		inner, ok := args["arguments"].(map[string]any)
		if !ok || len(args) != 2 || !strings.HasPrefix(target, domain+".") || target == name {
			// Keep unknown and cross-domain targets on the normal 404 path.
			return ok && len(args) == 2 && validBusinessMedia(inner, domain)
		}
		name, args = target, inner
	}
	if !validBusinessMedia(args, domain) {
		return false
	}
	if name == "tryon.create" {
		person, ok := args["person"].(map[string]any)
		if !ok || len(person) != 2 {
			return false
		}
		if id, ok := person["artifact_id"].(string); ok {
			return validMediaID(id) && person["consent"] == true
		}
		asset, _ := person["asset_id"].(string)
		version, _ := person["asset_version_id"].(string)
		return asset != "" && version != ""
	}
	if domain == "photocraft" {
		for key, value := range args {
			switch compactMediaKey(strings.ToLower(key)) {
			case "lutfile", "assetname":
				label, ok := value.(string)
				if !ok || strings.ContainsAny(label, "/\\:") || label == "." || label == ".." {
					return false
				}
			}
		}
		if photoSourceTool(name) {
			id, _ := args["source_artifact_id"].(string)
			if !validMediaID(id) {
				return false
			}
			if name == "photocraft.composite_patch" {
				patch, _ := args["patch_artifact_id"].(string)
				if !validMediaID(patch) {
					return false
				}
				if mask, has := args["mask_artifact_id"]; has {
					fixed, _ := mask.(string)
					return validMediaID(fixed)
				}
			}
		}
	}
	return true
}
