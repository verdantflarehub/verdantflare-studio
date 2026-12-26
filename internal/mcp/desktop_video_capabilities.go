package mcp

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// These shapes describe public Video parameters, never arbitrary backend maps.
// Reuse the existing bounded capability leaf copier; it rejects wrong types
// and omits every field that has no explicit business meaning here.
var videoPublicDuration = imageLeafShape("", "", "minimum maximum", "")
var videoPublicMediaCounts = imageLeafShape("", "", "images videos audios minimum_total total", "")
var videoPublicReferences = func() imagePublicShape {
	s := imageLeafShape("scope request_body_encoding", "", "images videos audios minimum_total total max_file_bytes max_image_pixels audio_duration_tolerance_seconds request_body_max_bytes", "required_media_any_of")
	s["total_duration_seconds"] = imageLeafShape("", "", "videos audios", "")
	s["combined_duration_seconds"] = imageLeafShape("", "", "videos audios", "")
	s["max_bytes"] = imageLeafShape("", "", "images videos audios", "")
	s["formats"] = imageLeafShape("", "", "", "images videos audios")
	s["duration_seconds"] = imagePublicShape{"videos": videoPublicDuration, "audios": videoPublicDuration}
	s["image_aspect_ratio"] = videoPublicDuration
	s["by_mode"] = imagePublicShape{
		"text_to_video": videoPublicMediaCounts, "image_to_video": videoPublicMediaCounts,
		"reference_to_video": videoPublicMediaCounts, "video_editing": videoPublicMediaCounts,
		"lip_sync": videoPublicMediaCounts,
	}
	return s
}()
var videoPublicRoute = func() imagePublicShape {
	s := imageLeafShape("route model display_name execution_state readiness limit_scope verification_status frame_grid version runtime_version duration_basis prompt_usage",
		"configured enabled can_submit poll cancel operator_managed wake_on_task", "fps", "aspect_ratios modes resolutions output_resolutions quality_profiles")
	s["duration_seconds"] = videoPublicDuration
	s["reference_limits"] = videoPublicReferences
	s["defaults"] = imageLeafShape("model mode aspect_ratio quality_profile resolution", "", "duration_seconds fps", "")
	s["image_guidance"] = imageLeafShape("default conditioning_strength workflow_boundary", "experimental gpu_verified exact_pixel_preservation hard_geometry_lock", "", "modes")
	s["image_guides"] = imageLeafShape("schema", "experimental gpu_verified exact_pixel_preservation hard_geometry_lock", "maximum index_base", "")
	s["audio_guidance"] = imageLeafShape("default timeline_audio_format", "timeline_experimental gpu_verified exact_audio_preservation lip_sync_verified", "timeline_maximum_requested_seconds", "modes")
	return s
}()
var videoPublicMediaLimits = func() imagePublicShape {
	s := imageLeafShape("", "", "max_file_bytes max_image_pixels max_video_pixels max_video_decoded_pixels max_video_fps", "formats")
	s["reference_duration_seconds"] = videoPublicDuration
	s["reference_audio_duration_seconds"] = videoPublicDuration
	return s
}()
var videoPublicPostprocess = imageLeafShape("profile default_grid_mode readiness runtime_version", "default_enabled configured backend_ready wake_on_task orchestration_alive", "factor", "generation_routes grid_modes")

func projectVideoModels(value any) ([]any, error) {
	models, ok := value.([]any)
	if !ok || len(models) > 256 {
		return nil, project.ErrDependency
	}
	out := make([]any, 0, len(models))
	for _, item := range models {
		model, ok := item.(map[string]any)
		if !ok {
			return nil, project.ErrDependency
		}
		if _, ok := videoPublicIdentifier(model["model"]); !ok {
			return nil, project.ErrDependency
		}
		entry, err := projectImageFields(model, imageLeafShape("model execution_state", "can_submit", "", "routes"))
		if err != nil {
			return nil, err
		}
		if routes, exists := entry["routes"]; exists {
			for _, route := range routes.([]any) {
				if _, ok := videoPublicIdentifier(route); !ok {
					return nil, project.ErrDependency
				}
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

func videoPublicIdentifier(value any) (string, bool) {
	s, ok := value.(string)
	if !ok || s == "" || len(s) > 128 {
		return "", false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c)) {
			return "", false
		}
	}
	return s, true
}

// projectDesktopVideoCapabilities is preparation for the versioned Video
// dispatcher. It does not add Video tools to the existing workbuddy-b01-v1.
// Both MCP representations are rebuilt; the original text can contain private
// catalog or runtime diagnostics even when structuredContent is safe.
func projectDesktopVideoCapabilities(raw []byte) (any, error) {
	if len(raw) > 1<<20 {
		return nil, project.ErrDependency
	}
	envelope, err := decodeDesktopImageResult(raw)
	if err != nil {
		return nil, err
	}
	data, ok := envelope["structuredContent"].(map[string]any)
	if !ok {
		content, ok := envelope["content"].([]any)
		if !ok || len(content) != 1 {
			return nil, project.ErrDependency
		}
		text := content[0].(map[string]any)["text"].(string)
		checked, err := strictjson.ReadValue(strings.NewReader(text), 1<<20)
		if err != nil {
			return nil, project.ErrDependency
		}
		decoder := json.NewDecoder(bytes.NewReader(checked))
		decoder.UseNumber()
		if decoder.Decode(&data) != nil || data == nil {
			return nil, project.ErrDependency
		}
	}
	if envelope["isError"] == true {
		failure, ok := data["error"].(map[string]any)
		if !ok {
			return nil, project.ErrDependency
		}
		code, ok := failure["code"].(string)
		if !ok || len(code) > 128 || !imageErrorCode(code) {
			return nil, project.ErrDependency
		}
		safe, err := projectImageFields(failure, imageLeafShape("code", "retryable", "", ""))
		if err != nil {
			return nil, err
		}
		return imagePublicResult(map[string]any{"error": safe}, true)
	}
	model, modelOK := videoPublicIdentifier(data["default_model"])
	route, routeOK := videoPublicIdentifier(data["default_route"])
	routes, routesOK := data["routes"].([]any)
	if !modelOK || !routeOK || !routesOK || len(routes) == 0 || len(routes) > 256 {
		return nil, project.ErrDependency
	}
	public := make([]any, 0, len(routes))
	seen := map[string]bool{}
	defaultFound := false
	for _, value := range routes {
		r, ok := value.(map[string]any)
		if !ok {
			return nil, project.ErrDependency
		}
		routeID, routeOK := videoPublicIdentifier(r["route"])
		modelID, modelOK := videoPublicIdentifier(r["model"])
		key := routeID + "/" + modelID
		_, configuredOK := r["configured"].(bool)
		if !routeOK || !modelOK || !configuredOK || seen[key] {
			return nil, project.ErrDependency
		}
		switch r["readiness"] {
		case "not_checked", "not_ready", "ready", "unreachable":
		case "scaled_to_zero", "degraded", "stopped":
			if (routeID != "h3-fasth3" && routeID != "h3-singularity") ||
				r["operator_managed"] != true || r["wake_on_task"] != (r["readiness"] != "stopped") {
				return nil, project.ErrDependency
			}
		default:
			return nil, project.ErrDependency
		}
		seen[key] = true
		defaultFound = defaultFound || routeID == route && modelID == model
		// Some provider adapters explicitly report no reference limit object.
		// Omit only this documented optional null; do not mutate input or turn
		// malformed non-null limits into a successful empty object.
		input := r
		if value, exists := r["reference_limits"]; exists && value == nil {
			input = make(map[string]any, len(r)-1)
			for key, value := range r {
				if key != "reference_limits" {
					input[key] = value
				}
			}
		}
		item, err := projectImageFields(input, videoPublicRoute)
		if err != nil {
			return nil, err
		}
		public = append(public, item)
	}
	if !defaultFound {
		return nil, project.ErrDependency
	}
	out, err := projectImageFields(data, imagePublicShape{
		"default_model": "s", "default_route": "s",
		"model_specification": imageLeafShape("", "omni_adaptive", "", "aspect_ratios"),
		"content_rating":      imagePublicRating,
		"postprocess":         imagePublicShape{"interpolate": videoPublicPostprocess, "regenerate_2k": videoPublicPostprocess},
	})
	if err != nil {
		return nil, err
	}
	out["routes"] = public
	if err := projectVideoReferenceLimits(data, out); err != nil {
		return nil, err
	}
	if models, exists := data["models"]; exists {
		out["models"], err = projectVideoModels(models)
		if err != nil {
			return nil, err
		}
	}
	return imagePublicResult(out, false)
}

// Older peers grouped reference limits with their retired upload protocol.
func projectVideoReferenceLimits(data, out map[string]any) error {
	value, exists := data["reference_media_limits"]
	if !exists {
		value, exists = data["chunk_import"]
	}
	delete(out, "inline_image_max_bytes")
	delete(out, "chunk_import")
	if !exists {
		return nil
	}
	input, _ := value.(map[string]any)
	limits, err := projectImageFields(input, videoPublicMediaLimits)
	if err != nil {
		return err
	}
	if value, exists := input["audio_channels"]; exists {
		channels, ok := value.([]any)
		if !ok || len(channels) == 0 || len(channels) > 2 {
			return project.ErrDependency
		}
		seen := map[int64]bool{}
		for _, channel := range channels {
			number, ok := channel.(json.Number)
			if !ok {
				return project.ErrDependency
			}
			count, err := number.Int64()
			if err != nil || (count != 1 && count != 2) || seen[count] {
				return project.ErrDependency
			}
			seen[count] = true
		}
		limits["audio_channels"] = channels
	}
	out["reference_media_limits"] = limits
	return nil
}
