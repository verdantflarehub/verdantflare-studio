package mcp

import (
	"slices"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func productionTool(name string) bool {
	return name == "project.production_read" || name == "project.production_apply"
}

func validProjectArguments(name string, args map[string]any) bool {
	quote := name == "project.budget"
	if quote {
		name = registeredBusinessName(textOf(args, "tool"))
		if !productionTool(name) {
			inner, ok := args["arguments"].(map[string]any)
			return len(args) == 2 && ok && validProjectDocument(name, inner)
		}
	}
	if !productionTool(name) {
		return validProjectDocument(name, args)
	}
	data, ok := normalizedBusinessArgs(args)
	if !ok || !validBusinessValue(data, "project", "") {
		return false
	}
	if quote {
		data, _ = data["arguments"].(map[string]any)
	}
	return name != "project.production_apply" || validProductionSources(data)
}

// Check required media slots after normalizing typed slices. The general
// media walker permits null for optional fields in other operations.
func validProductionSources(args map[string]any) bool {
	switch args["action"] {
	case "draft":
		shot, _ := args["shot"].(map[string]any)
		frame, _ := shot["frame"].(map[string]any)
		return validMediaID(textOf(frame, "artifact_id"))
	case "cut":
		if raw, present := args["drama_clips"]; present {
			return validDramaClipVersions(raw)
		}
	}
	return true
}

func validDramaClipVersions(raw any) bool {
	clips, ok := raw.([]any)
	if !ok || len(clips) < 2 || len(clips) > 12 {
		return false
	}
	for _, item := range clips {
		clip, _ := item.(map[string]any)
		if !validMediaID(textOf(clip, "artifact_id")) {
			return false
		}
	}
	return true
}

// Only the Project service's scoped snapshots can supply legacy coordinates.
// Never derive a cut's version from a take, file ID or current revision.
func productionVersion(item map[string]any, field string) bool {
	id, fixed := item["artifact_id"]
	if fixed && !validMediaID(textOf(item, "artifact_id")) {
		return false
	}
	value, old := item[field]
	if !old {
		return true
	}
	ref, _ := value.(map[string]any)
	version := textOf(ref, "version_id")
	if !project.ValidID(textOf(ref, "store_id")) || !project.ValidID(textOf(ref, "artifact_id")) ||
		!project.ValidID(version) || fixed && id != "vfa1_"+version {
		return false
	}
	delete(item, field)
	item["artifact_id"] = "vfa1_" + version
	return true
}

var filmUsageFields = strings.Fields("method_id beat_id role source title sha256 field reason")

// These are the public shapes of Project's filmResult and rehearsal reply.
// A nested object may only occur under its declared parent.
var productionFields = map[string][]string{
	"result":      strings.Fields("project_id revision production"),
	"rehearsal":   strings.Fields("phase rehearsal_receipt shot used skill_version prompt_preview planned_frames"),
	"production":  strings.Fields("sequence takes cut draft_id parent skill_version phase shot used request input_digest reason approval attempt task_id artifact_id file_id"),
	"sequence":    strings.Fields("script preparation shots"),
	"shots":       strings.Fields("shot_id description frames"),
	"takes":       strings.Fields("shot_id take_key task_id file_id artifact_id"),
	"cut":         strings.Fields("edit_id clips drama_clips target_frames decision director_review timeline_file_id file_id artifact_id"),
	"clips":       strings.Fields("take_key source_in_frame source_out_frame"),
	"drama_clips": strings.Fields("episode_key scene_key shot_key artifact_id source_in_frame source_out_frame"),
	"shot":        strings.Fields("duration_seconds start_check schema_version shot_id intent frame composition movement beats decisions"),
	"start_check": strings.Fields("state compatible"),
	"frame":       strings.Fields("image_task_id sha256 artifact_id"),
	"beats":       strings.Fields("id start end action"),
	"decisions":   strings.Fields("beat_id role ref field reason"),
	"request":     strings.Fields("project_id idempotency_key route quality_profile mode model aspect_ratio image_guidance duration_seconds prompt references"),
	"references":  {"images"},
	"images":      {"artifact_id", "purpose"},

	"decision":        filmUsageFields,
	"director_review": filmUsageFields,
	"used":            filmUsageFields,
}

func filterProductionFields(kind string, data map[string]any) bool {
	for key, value := range data {
		if !slices.Contains(productionFields[kind], key) {
			delete(data, key)
			continue
		}
		if value == nil {
			continue
		}
		switch key {
		case "shots", "takes", "clips", "drama_clips", "used", "beats", "decisions", "images":
			items, ok := value.([]any)
			if !ok {
				return false
			}
			for _, item := range items {
				child, ok := item.(map[string]any)
				if !ok || !filterProductionFields(key, child) {
					return false
				}
			}
		default:
			child, object := value.(map[string]any)
			_, list := value.([]any)
			if list || object != (productionFields[key] != nil) || object && !filterProductionFields(key, child) {
				return false
			}
		}
	}
	return true
}

func projectProductionData(name string, data, args map[string]any, failed bool) bool {
	if failed {
		code, request := textOf(data, "code"), textOf(data, "request_id")
		details, _ := data["details"].(map[string]any)
		if !imageErrorCode(code) || len(code) > 96 {
			return false
		}
		clear(data)
		data["code"], data["message"] = code, "Project request failed"
		if project.ValidID(request) {
			data["request_id"] = request
		}
		if rev := textOf(details, "current_revision_id"); project.ValidID(rev) {
			data["details"] = map[string]any{"current_revision_id": rev}
		}
		return true
	}
	if name == "project.production_apply" && args["action"] == "rehearse" {
		return data["phase"] == "rehearsal" && data["production"] == nil && textOf(data, "rehearsal_receipt") != "" && filterProductionFields("rehearsal", data)
	}
	pid := textOf(args, "project_id")
	if !project.ValidID(pid) || data["project_id"] != pid || !project.ValidID(textOf(data, "revision")) {
		return false
	}
	state, present := data["production"]
	if state == nil {
		return present && name == "project.production_read" && filterProductionFields("result", data)
	}
	prod, ok := state.(map[string]any)
	if !ok || !productionVersion(prod, "media") {
		return false
	}
	if raw, exists := prod["takes"]; exists {
		takes, ok := raw.([]any)
		if !ok {
			return false
		}
		for _, v := range takes {
			take, ok := v.(map[string]any)
			if !ok || !productionVersion(take, "content_ref") {
				return false
			}
		}
	}
	if raw, exists := prod["cut"]; exists {
		cut, ok := raw.(map[string]any)
		if !ok || !productionVersion(cut, "content_ref") {
			return false
		}
		// A malformed drama list must not fall back to a creative video link.
		// Each source already has its own fixed version in Project's receipt.
		if raw, present := cut["drama_clips"]; present && !validDramaClipVersions(raw) {
			return false
		}
	}
	shot, _ := prod["shot"].(map[string]any)
	frame, _ := shot["frame"].(map[string]any)
	return productionVersion(frame, "content_ref") && filterProductionFields("result", data)
}
