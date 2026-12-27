package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func videoCapabilitiesExample() map[string]any {
	return map[string]any{
		"default_model": "minimax-h3-ref2va", "default_route": "h3-sol",
		"models": []any{
			map[string]any{"model": "minimax-h3-ref2va"},
			map[string]any{"model": "veo_3_1", "routes": []string{"google-flow"}, "execution_state": "ready", "can_submit": false, "private": "PRIVATE_BACKEND_CANARY"},
		},
		"postprocess": map[string]any{
			"interpolate":   map[string]any{"profile": "rife_2x", "backend": "PRIVATE_BACKEND_CANARY", "factor": 2, "generation_routes": []string{"h3-fasth3", "h3-singularity"}, "default_enabled": false, "configured": true, "readiness": "not_ready", "runtime_capabilities": map[string]any{"private": "PRIVATE_BACKEND_CANARY"}},
			"regenerate_2k": map[string]any{"profile": "open_h3_2k_ic", "grid_modes": []string{"budget_1440p"}, "default_grid_mode": "budget_1440p", "configured": true, "readiness": "scaled_to_zero", "backend_ready": false, "wake_on_task": true, "orchestration_alive": true, "reason": "PRIVATE_BACKEND_CANARY"},
			"private":       "PRIVATE_BACKEND_CANARY",
		},
		"catalog":              map[string]any{"private": "PRIVATE_BACKEND_CANARY"},
		"channel_capabilities": map[string]any{"private": "PRIVATE_BACKEND_CANARY"},
		"routes": []any{map[string]any{
			"route": "h3-sol", "model": "minimax-h3-ref2va", "configured": true,
			"readiness": "not_checked", "verification_status": "not_recorded", "fps": 24,
			"duration_seconds":     map[string]any{"minimum": 5, "maximum": 15},
			"aspect_ratios":        []string{"16:9", "9:16"},
			"reference_limits":     map[string]any{"images": 9, "total": 12, "private": "PRIVATE_BACKEND_CANARY"},
			"image_guidance":       map[string]any{"modes": []string{"reference"}, "gpu_verified": false},
			"runtime_capabilities": map[string]any{"private": "PRIVATE_BACKEND_CANARY"},
			"url":                  "PRIVATE_BACKEND_CANARY", "headers": map[string]any{"Authorization": "PRIVATE_BACKEND_CANARY"},
		}},
		"inline_image_max_bytes": 3145728,
		"chunk_import":           map[string]any{"max_chunk_bytes": 524288, "formats": []string{"PNG", "WAV/PCM"}, "audio_channels": []int{1, 2}},
		"content_rating":         map[string]any{"supported": true, "tool": "video.rate_content", "add_only": true},
	}
}

func videoCapabilitiesEnvelope(t *testing.T, data map[string]any, textOnly, isError bool) []byte {
	t.Helper()
	text, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	envelope := map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}, "isError": isError}
	if !textOnly {
		envelope["structuredContent"] = data
		// A safe structured object must never make the original text safe.
		envelope["content"] = []map[string]string{{"type": "text", "text": "PRIVATE_BACKEND_CANARY"}}
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDesktopVideoCapabilitiesPublicProjection(t *testing.T) {
	for _, textOnly := range []bool{false, true} {
		result, err := projectDesktopVideoCapabilities(videoCapabilitiesEnvelope(t, videoCapabilitiesExample(), textOnly, false))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(result)
		if strings.Contains(string(raw), "PRIVATE_BACKEND_CANARY") || strings.Contains(string(raw), "runtime_capabilities") || strings.Contains(string(raw), "catalog") {
			t.Fatalf("private fields escaped projection: %s", raw)
		}
		envelope := result.(map[string]any)
		data := envelope["structuredContent"].(map[string]any)
		text := envelope["content"].([]map[string]string)[0]["text"]
		encoded, _ := json.Marshal(data)
		if text != string(encoded) || envelope["isError"] != false {
			t.Fatal("MCP representations disagree")
		}
		route := data["routes"].([]any)[0].(map[string]any)
		if route["readiness"] != "not_checked" || route["verification_status"] != "not_recorded" || route["configured"] != true {
			t.Fatal("configuration or readiness was promoted to acceptance")
		}
		limits := route["reference_limits"].(map[string]any)
		if limits["images"] != json.Number("9") || limits["total"] != json.Number("12") {
			t.Fatal("H3 reference limits were lost")
		}
		models := data["models"].([]any)
		cloud := models[1].(map[string]any)
		if len(models) != 2 || cloud["model"] != "veo_3_1" || cloud["can_submit"] != false {
			t.Fatal("model availability was lost or promoted")
		}
		post := data["postprocess"].(map[string]any)
		interpolate := post["interpolate"].(map[string]any)
		regenerate := post["regenerate_2k"].(map[string]any)
		if interpolate["factor"] != json.Number("2") || interpolate["readiness"] != "not_ready" || regenerate["backend_ready"] != false || regenerate["wake_on_task"] != true || regenerate["readiness"] != "scaled_to_zero" {
			t.Fatal("postprocess parameters or actual readiness were lost")
		}
		if strings.Contains(string(raw), "chunk_import") || strings.Contains(string(raw), "inline_image_max_bytes") || strings.Contains(string(raw), "max_chunk_bytes") {
			t.Fatal("retired transport advertised")
		}
		channels := data["reference_media_limits"].(map[string]any)["audio_channels"].([]any)
		if len(channels) != 2 || channels[0] != json.Number("1") || channels[1] != json.Number("2") {
			t.Fatal("accepted audio channel counts were lost")
		}
	}
}

func TestVideoChannelInlineImage(t *testing.T) {
	raw := []byte(`{"structuredContent":{"models":[
		{"properties":{"image":{"properties":{"data":{},"mime_type":{}}},"mode":{}},"required":["image","mode"]},
		{"properties":{"image":{"type":"boolean"}},"required":["image"]}
	]}}`)
	reply, ok := businessMediaReply(raw, "video.capabilities", nil)
	if !ok {
		t.Fatal("channel catalog rejected")
	}
	models := reply["structuredContent"].(map[string]any)["models"]
	b, _ := json.Marshal(models)
	if string(b) != `[{"properties":{"mode":{}},"required":["mode"]},{"properties":{"image":{"type":"boolean"}},"required":["image"]}]` {
		t.Fatalf("channel parameters %s", b)
	}
}

func TestVideoCapabilityParameterSchemas(t *testing.T) {
	const pattern = `^vfa1_[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`
	type obj = map[string]any
	fixed := obj{"type": "string", "pattern": pattern}
	for _, key := range []string{"parameter_schema", "channel_parameter_schema"} {
		data := videoCapabilitiesExample()
		row := data["routes"].([]any)[0].(obj)
		props := obj{"artifact_id": fixed, "artifact_ids": obj{"type": "array", "items": fixed}}
		row[key] = obj{"properties": obj{"first_frame": obj{"type": "object", "properties": props, "required": []string{"artifact_id"}}}}
		row["artifact_id"] = fixed
		for _, textOnly := range []bool{true, false} {
			web, ok := businessMediaReply(videoCapabilitiesEnvelope(t, data, textOnly, false), "video.capabilities", nil)
			if !ok {
				t.Fatal(key, "single frame rejected")
			}
			out := web["structuredContent"].(obj)
			r := out["routes"].([]any)[0].(obj)
			frame := r[key].(obj)["properties"].(obj)["first_frame"].(obj)
			got := frame["properties"].(obj)
			if r["artifact_id"] != nil || !operatorArtifactSchema(got["artifact_id"]) || !operatorArtifactSchema(got["artifact_ids"].(obj)["items"]) || frame["required"].([]any)[0] != "artifact_id" {
				t.Fatal(key, "fixed ID declaration confused with result value")
			}
			b, _ := json.Marshal(out)
			if web["content"].([]map[string]string)[0]["text"] != string(b) {
				t.Fatal(key, "text mismatch")
			}
		}
		for _, bad := range []obj{
			{"artifact_id": obj{"type": "string"}},
			{"artifact_ids": obj{"type": "array", "items": obj{"type": "string"}}},
			{"payload": obj{"type": "string", "format": "byte"}},
			{"payload": obj{"type": "array", "items": obj{"format": "binary"}}},
			{"payload": obj{"oneOf": []any{obj{"contentEncoding": "base64"}}}},
		} {
			row[key] = obj{"properties": bad}
			if _, ok := businessMediaReply(videoCapabilitiesEnvelope(t, data, false, false), "video.capabilities", nil); ok {
				t.Fatal(key, "invalid media schema accepted", bad)
			}
		}
	}
}

func TestVideoCapabilitiesFixedReferences(t *testing.T) {
	data := videoCapabilitiesExample()
	data["reference_media_limits"] = map[string]any{"max_file_bytes": 1024, "reference_audio_duration_seconds": map[string]any{"minimum": 2, "maximum": 15}}
	// The current limits take precedence even during a mixed-version rollout.
	data["catalog"] = map[string]any{"properties": map[string]any{"image_url": map[string]any{}, "resolution": map[string]any{}},
		"required": []string{"image_url", "fixedInputs", "resolution"},
		"allOf":    []any{map[string]any{"required": []string{"station_inputs", "inputStream", "prompt"}}}}
	raw := videoCapabilitiesEnvelope(t, data, false, false)
	web, ok := businessMediaReply(raw, "video.capabilities", nil)
	b, _ := json.Marshal(web)
	if !ok || strings.Contains(string(b), "image_url") || !strings.Contains(string(b), `"required":["resolution"]`) ||
		!strings.Contains(string(b), `"required":["prompt"]`) {
		t.Fatal("provider transport in schema")
	}
	desktop, err := projectDesktopVideoCapabilities(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, reply := range []any{web, desktop} {
		obj := reply.(map[string]any)["structuredContent"].(map[string]any)
		limits := obj["reference_media_limits"].(map[string]any)
		if len(limits) != 2 || limits["max_file_bytes"] != json.Number("1024") || limits["reference_audio_duration_seconds"] == nil ||
			obj["inline_image_max_bytes"] != nil || obj["chunk_import"] != nil {
			t.Fatal("reference limits", limits)
		}
	}
}

func TestDesktopVideoManagedReadiness(t *testing.T) {
	for _, route := range []string{"h3-fasth3", "h3-singularity", "fal"} {
		for _, state := range []string{"scaled_to_zero", "degraded", "stopped"} {
			data := videoCapabilitiesExample()
			data["default_route"] = route
			row := data["routes"].([]any)[0].(map[string]any)
			row["route"], row["readiness"] = route, state
			for _, managed := range []bool{true, false} {
				for _, wake := range []bool{true, false} {
					row["operator_managed"], row["wake_on_task"] = managed, wake
					reply, err := projectDesktopVideoCapabilities(videoCapabilitiesEnvelope(t, data, false, false))
					want := route != "fal" && managed && wake == (state != "stopped")
					if (err == nil) != want {
						t.Fatal(route, state, managed, wake, err)
					}
					if want {
						got := reply.(map[string]any)["structuredContent"].(map[string]any)["routes"].([]any)[0].(map[string]any)
						if got["readiness"] != state || got["operator_managed"] != true || got["wake_on_task"] != wake {
							t.Fatal(got)
						}
					}
				}
			}
		}
	}
}

func TestDesktopVideoCapabilitiesProviderReferenceLimits(t *testing.T) {
	for _, textOnly := range []bool{false, true} {
		data := videoCapabilitiesExample()
		data["routes"] = append(data["routes"].([]any), map[string]any{
			"route": "higgsfield", "model": "generic-video", "configured": false, "readiness": "not_checked", "reference_limits": nil,
		})
		route := data["routes"].([]any)[0].(map[string]any)
		route["reference_limits"] = map[string]any{
			"scope": "video_adapter", "images": 1, "total": 1, "max_total_bytes": nil,
			"max_bytes": map[string]any{"images": 10485760, "videos": 0, "audios": 0},
			"formats":   map[string]any{"images": []string{"PNG", "JPEG"}, "videos": []string{}, "audios": []string{}},
			"by_mode": map[string]any{
				"text_to_video":  map[string]any{"images": 0, "videos": 0, "audios": 0, "total": 0},
				"image_to_video": map[string]any{"images": 1, "videos": 0, "audios": 0, "total": 1, "minimum_total": 1, "private": "PRIVATE_BACKEND_CANARY"},
				"unknown":        map[string]any{"private": "PRIVATE_BACKEND_CANARY"},
			},
			"duration_seconds": map[string]any{"videos": map[string]any{"minimum": 2, "maximum": 15}},
			"private":          "PRIVATE_BACKEND_CANARY",
		}
		result, err := projectDesktopVideoCapabilities(videoCapabilitiesEnvelope(t, data, textOnly, false))
		if err != nil {
			t.Fatal(err)
		}
		public := result.(map[string]any)["structuredContent"].(map[string]any)["routes"].([]any)
		limits := public[0].(map[string]any)["reference_limits"].(map[string]any)
		byMode := limits["by_mode"].(map[string]any)
		if byMode["text_to_video"].(map[string]any)["total"] != json.Number("0") || byMode["image_to_video"].(map[string]any)["total"] != json.Number("1") || limits["max_bytes"].(map[string]any)["images"] != json.Number("10485760") {
			t.Fatal("effective reference constraints were lost")
		}
		if _, exists := public[1].(map[string]any)["reference_limits"]; exists {
			t.Fatal("missing optional reference limits were invented")
		}
		encoded, _ := json.Marshal(result)
		if strings.Contains(string(encoded), "PRIVATE_BACKEND_CANARY") || strings.Contains(string(encoded), "max_total_bytes") {
			t.Fatal("private or unspecified constraint escaped")
		}
	}
}

func TestDesktopVideoCapabilitiesRejectInvalidDirectory(t *testing.T) {
	cases := map[string]func(map[string]any){
		"missing default":          func(d map[string]any) { d["default_route"] = "absent" },
		"duplicate pair":           func(d map[string]any) { d["routes"] = append(d["routes"].([]any), d["routes"].([]any)[0]) },
		"route URL":                func(d map[string]any) { d["routes"].([]any)[0].(map[string]any)["route"] = "https://backend.invalid" },
		"wrong configuration type": func(d map[string]any) { d["routes"].([]any)[0].(map[string]any)["configured"] = "true" },
		"unknown readiness":        func(d map[string]any) { d["routes"].([]any)[0].(map[string]any)["readiness"] = "accepted" },
		"nested private object": func(d map[string]any) {
			d["routes"].([]any)[0].(map[string]any)["defaults"] = map[string]any{"model": map[string]any{"private": "PRIVATE_BACKEND_CANARY"}}
		},
		"invalid limit":    func(d map[string]any) { d["reference_media_limits"] = map[string]any{"max_file_bytes": true} },
		"empty routes":     func(d map[string]any) { d["routes"] = []any{} },
		"invalid model ID": func(d map[string]any) { d["models"].([]any)[0].(map[string]any)["model"] = "https://backend.invalid" },
		"invalid model route": func(d map[string]any) {
			d["models"].([]any)[1].(map[string]any)["routes"] = []string{"https://backend.invalid"}
		},
		"invalid model state type": func(d map[string]any) { d["models"].([]any)[1].(map[string]any)["can_submit"] = "true" },
		"models object":            func(d map[string]any) { d["models"] = map[string]any{} },
		"invalid postprocess availability": func(d map[string]any) {
			d["postprocess"].(map[string]any)["regenerate_2k"].(map[string]any)["backend_ready"] = "false"
		},
		"null postprocess":         func(d map[string]any) { d["postprocess"] = nil },
		"invalid reference object": func(d map[string]any) { d["routes"].([]any)[0].(map[string]any)["reference_limits"] = []any{} },
		"invalid audio channel":    func(d map[string]any) { d["chunk_import"].(map[string]any)["audio_channels"] = []any{true} },
		"duplicate audio channel":  func(d map[string]any) { d["chunk_import"].(map[string]any)["audio_channels"] = []int{1, 1} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			data := videoCapabilitiesExample()
			mutate(data)
			if _, err := projectDesktopVideoCapabilities(videoCapabilitiesEnvelope(t, data, false, false)); err == nil {
				t.Fatal("invalid capability response accepted")
			}
		})
	}
}

func TestDesktopVideoCapabilitiesErrorRedaction(t *testing.T) {
	data := map[string]any{"error": map[string]any{"code": "runtime_unavailable", "retryable": true, "message": "PRIVATE_BACKEND_CANARY", "details": map[string]any{"token": "PRIVATE_BACKEND_CANARY"}}}
	result, err := projectDesktopVideoCapabilities(videoCapabilitiesEnvelope(t, data, false, true))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "PRIVATE_BACKEND_CANARY") || !strings.Contains(string(raw), "runtime_unavailable") || result.(map[string]any)["isError"] != true {
		t.Fatalf("incorrect public failure: %s", raw)
	}
	data["error"].(map[string]any)["code"] = "https://backend.invalid/private"
	if _, err := projectDesktopVideoCapabilities(videoCapabilitiesEnvelope(t, data, false, true)); err == nil {
		t.Fatal("non-code error detail accepted")
	}
}

func TestDesktopVideoCapabilitiesRejectMalformedEnvelope(t *testing.T) {
	for _, raw := range [][]byte{
		[]byte(`{"content":[],"content":[]}`),
		[]byte(`{"content":[{"type":"image","data":"private"}]}`),
		[]byte(`{"content":[{"type":"text","text":"{\"routes\":[],\"routes\":[]}"}]}`),
		[]byte(`{"content":[],"structuredContent":null}`),
		make([]byte, 1<<20+1),
	} {
		if _, err := projectDesktopVideoCapabilities(raw); err == nil {
			t.Fatal("malformed envelope accepted")
		}
	}
}

func TestDesktopVideoImageGuideCapabilityProjection(t *testing.T) {
	data := videoCapabilitiesExample()
	route := data["routes"].([]any)[0].(map[string]any)
	route["image_guides"] = map[string]any{"schema": "single-frame-v1", "maximum": 8, "index_base": 0, "experimental": true, "gpu_verified": false, "exact_pixel_preservation": false, "hard_geometry_lock": false, "private": "PRIVATE_BACKEND_CANARY"}
	result, err := projectDesktopVideoCapabilities(videoCapabilitiesEnvelope(t, data, false, false))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "PRIVATE_BACKEND_CANARY") {
		t.Fatal("private guide metadata escaped")
	}
	projected := result.(map[string]any)["structuredContent"].(map[string]any)["routes"].([]any)[0].(map[string]any)["image_guides"].(map[string]any)
	if projected["schema"] != "single-frame-v1" || projected["maximum"] != json.Number("8") || projected["index_base"] != json.Number("0") || projected["gpu_verified"] != false || projected["hard_geometry_lock"] != false {
		t.Fatal("guide capability lost or promoted")
	}
	route["image_guides"].(map[string]any)["maximum"] = "8"
	if _, err := projectDesktopVideoCapabilities(videoCapabilitiesEnvelope(t, data, false, false)); err == nil {
		t.Fatal("malformed guide capability accepted")
	}
}
