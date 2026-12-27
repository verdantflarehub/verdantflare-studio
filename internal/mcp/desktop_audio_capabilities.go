package mcp

import (
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

var audioRatingShape = imageLeafShape("tool rubric_version", "supported add_only mcp_clear_supported", "", "ratings")

func projectDesktopAudioCapabilities(raw []byte, name string) (any, error) {
	envelope, err := decodeDesktopImageResult(raw)
	if err != nil {
		return nil, err
	}
	data, ok := envelope["structuredContent"].(map[string]any)
	if !ok {
		return nil, project.ErrDependency
	}
	if envelope["isError"] == true {
		return imagePublicResult(map[string]any{"error": map[string]string{"code": "capability_unavailable"}}, true)
	}
	var shape imagePublicShape
	switch name {
	case "speech.capabilities":
		engine := imageLeafShape("engine model_manifest_sha256", "ready", "max_text_chars", "languages emotion_inputs unsupported")
		audio := imageLeafShape("", "", "min_seconds max_seconds max_bytes channels", "")
		audio["sample_rates_hz"] = "scalars"
		engine["reference_audio"] = audio
		shape = imageLeafShape("service_version", "", "", "")
		shape["engines"], shape["content_rating"] = []imagePublicShape{engine}, audioRatingShape
	case "workflow.preflight":
		shape = imageLeafShape("status workflow guidance", "", "", "blocking_conditions")
		shape["layers"] = imageLeafShape("", "tool_registered orchestration_alive backend_ready", "", "")
		shape["checks"] = []imagePublicShape{imageLeafShape("service reason", "ready wake_on_task", "http_status", "")}
		shape["local_redraw"] = imageLeafShape("contract", "configured ready", "", "")
		shape["duet_generation"] = imageLeafShape("contract model", "ready", "", "")
		if data["voice_source"] != nil {
			shape["voice_source"] = "s"
		}
		if data["voice_model"] != nil {
			shape["voice_model"] = imageLeafShape("model_id reason", "installed", "", "")
		}
	case "music.production_capabilities":
		shape = imageLeafShape("engine timing licensing", "", "sample_rate", "")
		shape["limits"] = imageLeafShape("", "", "max_audio_seconds max_tracks max_polyphony", "")
		shape["content_rating"] = audioRatingShape
	default:
		return nil, project.ErrInvalid
	}
	out, err := projectImageFields(data, shape)
	if err != nil {
		return nil, err
	}
	if name == "music.production_capabilities" {
		// These are public configuration schemas, not Runtime service metadata.
		// Unknown operations and external schema references are never exposed.
		all, ok := data["schemas"].(map[string]any)
		if !ok {
			return nil, project.ErrDependency
		}
		selected := map[string]any{}
		for _, operation := range []string{"voice.tune", "voice.process", "music.instrument_render", "mix.render"} {
			schema, ok := all[operation].(map[string]any)
			if !ok || schema["type"] != "object" || !mediaTransportSchemaSafe(operation, schema, 0) {
				return nil, project.ErrDependency
			}
			compiler := desktopSchemaCompiler()
			id := "vf://desktop-audio-capability/" + operation
			if compiler.AddResource(id, schema) != nil {
				return nil, project.ErrDependency
			}
			if _, err := compiler.Compile(id); err != nil {
				return nil, project.ErrDependency
			}
			selected[operation] = schema
		}
		out["schemas"] = selected
	}
	// Keep numbers encoded as JSON numbers and both result representations equal.
	if _, err = json.Marshal(out); err != nil {
		return nil, project.ErrDependency
	}
	return imagePublicResult(out, false)
}
