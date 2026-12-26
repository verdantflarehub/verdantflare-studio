package mcp

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// Every copied leaf has an explicit business meaning and type. Arbitrary
// objects/defaults or unknown response extensions are never recursively copied.
type imagePublicShape map[string]any

func imageLeafShape(text, booleans, numbers, lists string) imagePublicShape {
	shape := imagePublicShape{}
	for kind, keys := range map[string]string{"s": text, "b": booleans, "n": numbers, "a": lists} {
		for _, key := range strings.Fields(keys) {
			shape[key] = kind
		}
	}
	return shape
}

var imagePublicLimits = imageLeafShape("default_sampler default_scheduler default_skip_single_layers", "", "min_dimension max_dimension dimension_multiple max_pixels default_width default_height min_steps max_steps default_steps default_cfg_scale default_shift max_layout_items max_reference_images max_face_references", "aspect_ratios resolutions")
var imagePublicInput = func() imagePublicShape {
	s := imageLeafShape("name param_type value_type", "required", "minimum maximum min max min_length max_length", "")
	s["enum"], s["enum_values"] = "scalars", "scalars"
	return s
}()
var imagePublicModel = func() imagePublicShape {
	s := imageLeafShape("model_id display_name official_name official_title mark biz pricing_line price_per_image_usd input_summary output_summary seed_policy version", "available", "", "operations")
	s["exposed_inputs"] = []imagePublicShape{imagePublicInput}
	return s
}()
var imagePublicEngine = func() imagePublicShape {
	s := imageLeafShape("engine model readiness verification_status", "enabled inpaint", "max_reference_images", "supported_models capabilities modes aspect_ratios resolutions")
	s["model_catalog"] = []imagePublicShape{imagePublicModel}
	s["models"] = []imagePublicShape{imagePublicModel}
	s["published_workflows"] = []imagePublicShape{imagePublicModel}
	s["limits"] = imagePublicLimits
	s["scene_edit"] = imageLeafShape("runtime_readiness mode entrypoint", "requires_runtime_edit geometry_guarantee", "max_style_references", "")
	return s
}()
var imagePublicImport = imageLeafShape("", "", "max_image_bytes max_pixels", "formats")
var imagePublicRating = imageLeafShape("tool rubric_version", "supported add_only", "", "")

func projectImageFields(input map[string]any, shape imagePublicShape) (map[string]any, error) {
	if input == nil {
		return nil, project.ErrDependency
	}
	out := map[string]any{}
	for key, kind := range shape {
		value, exists := input[key]
		if !exists {
			continue
		}
		switch k := kind.(type) {
		case string:
			valid := false
			switch k {
			case "s":
				v, ok := value.(string)
				valid = ok && len(v) <= 8192
			case "b":
				_, valid = value.(bool)
			case "n":
				v, ok := value.(json.Number)
				if ok {
					number, e := v.Float64()
					valid = e == nil && !math.IsNaN(number) && !math.IsInf(number, 0) && math.Abs(number) <= 9007199254740991
				}
			case "a":
				list, ok := value.([]any)
				valid = ok && len(list) <= 256
				if valid {
					for _, v := range list {
						s, ok := v.(string)
						if !ok || len(s) > 8192 {
							valid = false
							break
						}
					}
				}
			case "scalars":
				list, ok := value.([]any)
				valid = ok && len(list) <= 256
				for _, v := range list {
					if !imagePublicScalar(v) {
						valid = false
					}
				}
			}
			if !valid {
				return nil, project.ErrDependency
			}
			out[key] = value
		case imagePublicShape:
			object, ok := value.(map[string]any)
			if !ok {
				return nil, project.ErrDependency
			}
			projected, e := projectImageFields(object, k)
			if e != nil {
				return nil, e
			}
			if key == "scene_edit" {
				available, ok := object["configured"].(bool)
				if !ok {
					return nil, project.ErrDependency
				}
				projected["available"] = available
			}
			out[key] = projected
		case []imagePublicShape:
			list, ok := value.([]any)
			if !ok || len(list) > 256 {
				return nil, project.ErrDependency
			}
			result := make([]any, 0, len(list))
			for _, value := range list {
				object, ok := value.(map[string]any)
				if !ok {
					return nil, project.ErrDependency
				}
				item, e := projectImageFields(object, k[0])
				if e != nil {
					return nil, e
				}
				if k[0]["model_id"] != nil {
					id, ok := item["model_id"].(string)
					if !ok || id == "" {
						return nil, project.ErrDependency
					}
				}
				if k[0]["name"] != nil {
					if item["name"] == nil || item["param_type"] == nil || item["required"] == nil {
						return nil, project.ErrDependency
					}
				}
				// Exposed scalar defaults are public parameter values. Object defaults
				// would provide an unreviewed path for nested administrative data.
				if k[0]["name"] != nil {
					if def, exists := object["default"]; exists {
						if !imagePublicScalar(def) {
							return nil, project.ErrDependency
						}
						item["default"] = def
					}
				}
				result = append(result, item)
			}
			out[key] = result
		}
	}
	return out, nil
}

func imagePublicScalar(value any) bool {
	switch v := value.(type) {
	case nil, bool:
		return true
	case string:
		return len(v) <= 8192
	case json.Number:
		n, e := v.Float64()
		return e == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && math.Abs(n) <= 9007199254740991
	}
	return false
}

// The pinned Image server emits text blocks and optional object structuredContent.
// Preserve the original bytes for ordinary results after validating their shape.
func decodeDesktopImageResult(raw []byte) (map[string]any, error) {
	b, e := strictjson.ReadValue(bytes.NewReader(raw), 12<<20)
	if e != nil {
		return nil, project.ErrDependency
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var envelope map[string]any
	if dec.Decode(&envelope) != nil || envelope == nil {
		return nil, project.ErrDependency
	}
	if value, exists := envelope["isError"]; exists {
		if _, ok := value.(bool); !ok {
			return nil, project.ErrDependency
		}
	}
	if value, exists := envelope["structuredContent"]; exists {
		if _, ok := value.(map[string]any); !ok {
			return nil, project.ErrDependency
		}
	}
	content, ok := envelope["content"].([]any)
	if !ok {
		return nil, project.ErrDependency
	}
	for _, value := range content {
		block, ok := value.(map[string]any)
		if !ok || block["type"] != "text" {
			return nil, project.ErrDependency
		}
		if _, ok := block["text"].(string); !ok {
			return nil, project.ErrDependency
		}
	}
	return envelope, nil
}
func imagePublicResult(data map[string]any, isError bool) (any, error) {
	raw, e := json.Marshal(data)
	if e != nil {
		return nil, project.ErrDependency
	}
	return map[string]any{"structuredContent": data, "content": []map[string]string{{"type": "text", "text": string(raw)}}, "isError": isError}, nil
}
func projectDesktopImageCapabilities(raw []byte, version string) (any, error) {
	envelope, e := decodeDesktopImageResult(raw)
	if e != nil {
		return nil, project.ErrDependency
	}
	data, ok := envelope["structuredContent"].(map[string]any)
	if !ok {
		content, ok := envelope["content"].([]any)
		if !ok || len(content) != 1 {
			return nil, project.ErrDependency
		}
		entry, ok := content[0].(map[string]any)
		if !ok || entry["type"] != "text" {
			return nil, project.ErrDependency
		}
		text, ok := entry["text"].(string)
		if !ok {
			return nil, project.ErrDependency
		}
		validated, e := strictjson.ReadValue(strings.NewReader(text), 1<<20)
		if e != nil {
			return nil, project.ErrDependency
		}
		decoder := json.NewDecoder(bytes.NewReader(validated))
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
		safe, e := projectImageFields(failure, imageLeafShape("code", "retryable", "", ""))
		if e != nil {
			return nil, e
		}
		code, ok := safe["code"].(string)
		if !ok || len(code) > 128 || !imageErrorCode(code) {
			return nil, project.ErrDependency
		}
		return imagePublicResult(map[string]any{"error": safe}, true)
	}
	if data["service_version"] != version {
		return nil, project.ErrDependency
	}
	defaultEngine, ok := data["default_engine"].(string)
	if !ok {
		return nil, project.ErrDependency
	}
	engines, ok := data["engines"].([]any)
	if !ok || len(engines) < 6 || len(engines) > 9 {
		return nil, project.ErrDependency
	}
	seen := map[string]bool{}
	public := make([]any, 0, len(engines))
	for _, value := range engines {
		engine, ok := value.(map[string]any)
		if !ok {
			return nil, project.ErrDependency
		}
		name, ok := engine["engine"].(string)
		if !ok || seen[name] {
			return nil, project.ErrDependency
		}
		switch name {
		case "codex", "gemini", "grok", "google-flow", "moss-image", "comfyui", "apimart", "midjourney", "image-sr":
		default:
			return nil, project.ErrDependency
		}
		seen[name] = true
		if _, ok := engine["enabled"].(bool); !ok {
			return nil, project.ErrDependency
		}
		if _, ok := engine["model"].(string); !ok {
			return nil, project.ErrDependency
		}
		item, e := projectImageFields(engine, imagePublicEngine)
		if e != nil {
			return nil, e
		}
		public = append(public, item)
	}
	for _, required := range []string{"codex", "gemini", "grok", "google-flow", "moss-image", "comfyui"} {
		if !seen[required] {
			return nil, project.ErrDependency
		}
	}
	if !seen[defaultEngine] {
		return nil, project.ErrDependency
	}
	ip, e := imageReferenceLimits(data["import"])
	if e != nil {
		return nil, project.ErrDependency
	}
	rating, ok := data["content_rating"].(map[string]any)
	if !ok {
		return nil, project.ErrDependency
	}
	rp, e := projectImageFields(rating, imagePublicRating)
	if e != nil || len(rp) != len(imagePublicRating) {
		return nil, project.ErrDependency
	}
	return imagePublicResult(map[string]any{"service_version": version, "default_engine": defaultEngine, "engines": public, "import": ip, "content_rating": rp}, false)
}
func imageReferenceLimits(value any) (map[string]any, error) {
	imports, _ := value.(map[string]any)
	ip, e := projectImageFields(imports, imagePublicImport)
	if e != nil || len(ip) != len(imagePublicImport) {
		return nil, project.ErrDependency
	}
	if source, exists := imports["source"]; exists {
		if source != "station_artifact_id" {
			return nil, project.ErrDependency
		}
		ip["source"] = source
	}
	return ip, nil
}

func imageErrorCode(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
