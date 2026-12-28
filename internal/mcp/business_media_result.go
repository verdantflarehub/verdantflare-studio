package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Image and Video task receipts have stricter projections. This boundary
// also covers operator, budget, capability and submission responses.
func businessMediaTool(name string) bool {
	if strings.HasPrefix(name, "project.") && name != "project.budget" {
		return true
	}
	if strings.HasPrefix(name, "world.") || worldMediaTarget(name) != "" {
		return true
	}
	switch name {
	case "indextts2.synthesize", "cosyvoice3.synthesize", "indextts2.budget", "cosyvoice3.budget":
		return true
	}
	domain, _, _ := strings.Cut(name, ".")
	switch domain {
	case "tryon", "photocraft", "image", "imagegen", "imageedit", "imagemoss", "imagesr", "facefusion",
		"video", "videoh3", "h3charswap", "h3motion", "videolipsync":
		return true
	}
	return musicTool(name)
}

func businessMediaReply(raw json.RawMessage, name string, args map[string]any) (map[string]any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var envelope map[string]any
	if dec.Decode(&envelope) != nil || envelope == nil {
		return nil, false
	}
	if strings.HasPrefix(name, "photocraft.") {
		return photoReply(name, args, envelope)
	}
	failed, present := envelope["isError"]
	if _, ok := failed.(bool); present && !ok {
		return nil, false
	}
	key := "structuredContent"
	data, structured := envelope[key]
	if productionTool(name) && !structured {
		return nil, false
	}
	if !structured {
		if legacy, ok := envelope["data"].(map[string]any); ok {
			key, data, structured = "data", legacy, true
		}
	}
	blocks, hasContent := envelope["content"]
	if !structured && hasContent {
		list, ok := blocks.([]any)
		if !ok {
			return nil, false
		}
		// Some capability peers only send one JSON text block. Never forward
		// independent text, attachments or an unparseable byte stream.
		if len(list) == 1 {
			block, _ := list[0].(map[string]any)
			text, _ := block["text"].(string)
			if block["type"] == "text" && json.Valid([]byte(text)) {
				d := json.NewDecoder(strings.NewReader(text))
				d.UseNumber()
				if d.Decode(&data) != nil {
					return nil, false
				}
				structured = true
			}
		}
		if !structured && len(list) != 0 {
			return nil, false
		}
	}
	if !structured {
		// Legacy operators may return the data object directly.
		if !projectBusinessData(name, envelope, args, failed == true) {
			return nil, false
		}
		if present {
			envelope["isError"] = failed
		}
		if hasContent {
			envelope["content"] = []any{}
		}
	} else {
		obj, ok := data.(map[string]any)
		if !ok || !projectBusinessData(name, obj, args, failed == true) {
			return nil, false
		}
		text, err := json.Marshal(obj)
		if err != nil {
			return nil, false
		}
		envelope = map[string]any{key: obj, "content": []map[string]string{{"type": "text", "text": string(text)}}}
		if present {
			envelope["isError"] = failed
		}
	}
	return envelope, true
}

func projectBusinessData(name string, obj, args map[string]any, failed bool) bool {
	if strings.HasPrefix(name, "project.") && !productionTool(name) {
		if name == "project.drama_rewrite" && !rewriteReceiptMatches(obj, args, failed) {
			return false
		}
		return validProjectReply(obj, 0)
	}
	if name == "music.production_capabilities" {
		// Check declarations before cleanup can remove properties but leave required names.
		if value, present := obj["schemas"]; present {
			schemas, ok := value.(map[string]any)
			if !ok {
				return false
			}
			for operation, schema := range schemas {
				if !mediaTransportSchemaSafe(operation, schema, 0) {
					return false
				}
			}
		}
	}
	if productionTool(name) && !projectProductionData(name, obj, args, failed) {
		return false
	}
	if frame, single := h3ProjectStart(name, args); single {
		return projectH3Start(name, obj, args, frame, failed)
	}
	if musicTaskRead(name) {
		kind := "task"
		if failed {
			kind = "failure"
		} else if name == "music.list" {
			kind = "list"
		} else if name == "music.status" && args["creation_spec"] == true {
			kind = "spec"
		} else if name == "music.status" && args["request_id"] != nil {
			kind = "request"
		}
		if !projectMusicRead(kind, obj) {
			return false
		}
	}
	if name == "h3motion.preflight" {
		projectMotionPreflight(obj, failed)
	}
	if operatorTaskTool(name) {
		projectOperatorTask(name, obj, failed)
	}
	if strings.HasPrefix(name, "world.") && name != "world.reconstruct" && name != "world.budget" {
		return visitWorldFields(name, obj, true, 0)
	}
	video := strings.HasPrefix(name, "video.") || videoOperatorTool(name) && !strings.HasPrefix(name, "tela.")
	scope := businessValues
	if name == "video.capabilities" && !failed {
		scope = videoDirectory
		pruneVideoTransportRequirements(obj, 0)
	}
	if !cleanBusinessFields(obj, musicTool(name), video, 0, scope) {
		return false
	}
	if shotDeliveryTool(name) {
		if failed {
			return shotDeliveryFailure(obj)
		}
		return matchesShotDelivery(name, args, obj)
	}
	if name == "video.capabilities" && !failed {
		return projectVideoReferenceLimits(obj, obj) == nil
	}
	if name == "image.capabilities" && !failed {
		if value, present := obj["import"]; present {
			limits, err := imageReferenceLimits(value)
			if err != nil {
				return false
			}
			obj["import"] = limits
		}
	}
	if name == "music.audio.bind" {
		if failed {
			return projectMusicRead("failure", obj)
		}
		return projectMusicBinding(obj, args)
	}
	var kind string
	switch name {
	case "indextts2.synthesize", "cosyvoice3.synthesize":
		kind = "operator_task"
	case "indextts2.budget", "cosyvoice3.budget":
		kind = "speech.budget"
	default:
		return true
	}
	if failed {
		kind = "failure"
	}
	return projectSpeechFields(kind, obj)
}

// Older Video catalogs duplicate provider schemas in routes and channel
// metadata. Remove required names alongside the corresponding private fields.
func pruneVideoTransportRequirements(value any, depth int) {
	if depth > 64 {
		return // cleanBusinessData rejects over-deep replies.
	}
	switch node := value.(type) {
	case []any:
		for _, v := range node {
			pruneVideoTransportRequirements(v, depth+1)
		}
	case map[string]any:
		// Identify the provider's inline frame before the generic filter
		// removes data and leaves a misleading MIME-only input.
		props, _ := node["properties"].(map[string]any)
		image, _ := props["image"].(map[string]any)
		fields, _ := image["properties"].(map[string]any)
		_, data := fields["data"]
		_, mime := fields["mime_type"]
		if data && mime {
			delete(props, "image")
		}
		if required, ok := node["required"].([]any); ok {
			kept := required[:0]
			for _, v := range required {
				if field, ok := v.(string); ok && (privateMediaField("video.capabilities", field, false) || data && mime && field == "image") {
					continue
				}
				kept = append(kept, v)
			}
			node["required"] = kept
		}
		for _, v := range node {
			pruneVideoTransportRequirements(v, depth+1)
		}
	}
}

func cleanBusinessData(value any, music, video bool, depth int) bool {
	return cleanBusinessFields(value, music, video, depth, businessValues)
}

type businessFieldScope uint8

const (
	businessValues businessFieldScope = iota
	videoDirectory
	videoParameterSchema
	videoParameterProperties
)

func cleanBusinessFields(value any, music, video bool, depth int, scope businessFieldScope) bool {
	if depth > 64 {
		return false
	}
	switch node := value.(type) {
	case []any:
		for _, child := range node {
			if !cleanBusinessFields(child, music, video, depth+1, scope) {
				return false
			}
		}
	case map[string]any:
		mt, _ := node["media_type"].(string)
		if mt == "" {
			mt, _ = node["mimeType"].(string)
		}
		report := music && musicReport(mt)
		for key, child := range node {
			k := strings.ToLower(key)
			s, isText := child.(string)
			if k == "_meta" || k == "content" || k == "structuredcontent" || video && privateVideoBinding(k) {
				delete(node, key)
				continue
			}
			if report && (k == "download_path" || k == "download_url" || k == "uri") {
				// A report link can only use the authenticated, type-checked proxy.
				path := strings.TrimPrefix(s, musicContentPrefix)
				if VideoContentPath(path) {
					node[key] = musicContentPrefix + path
				} else {
					delete(node, key)
				}
				continue
			}
			single, many := mediaIDFields(k, music)
			// A property describes a future argument. Task results still require
			// an actual fixed ID, never a schema object.
			if scope == videoParameterProperties && (single || many) {
				spec, _ := child.(map[string]any)
				if single && !operatorArtifactSchema(child) || many && (spec["type"] != "array" || !operatorArtifactSchema(spec["items"])) {
					return false
				}
				single, many = false, false
			}
			if single {
				if !validMediaID(s) && !(report && k == "artifact_id" && VideoContentPath("/artifacts/"+s+"/content")) {
					delete(node, key)
				}
				continue
			}
			if many {
				ids, ok := child.([]any)
				for _, item := range ids {
					id, _ := item.(string)
					if !validMediaID(id) {
						ok = false
						break
					}
				}
				if !ok {
					delete(node, key)
				}
				continue
			}
			if transportField(k) {
				// Size limits and support flags are metadata, not inline payloads.
				_, number := child.(json.Number)
				_, flag := child.(bool)
				if number && strings.HasSuffix(k, "_bytes") || flag && child == false {
					continue
				}
				if k != "filename" || !isText || strings.ContainsAny(s, "/\\:") {
					delete(node, key)
					continue
				}
			}
			if isText {
				if inlineMedia.MatchString(s) || imageTransport.MatchString(s) && k != "lyrics" && k != "prompt" && k != "text" {
					delete(node, key)
				}
				continue
			}
			next := scope
			switch scope {
			case videoDirectory:
				if key == "parameter_schema" || key == "channel_parameter_schema" {
					next = videoParameterSchema
				}
			case videoParameterSchema:
				if key == "properties" {
					next = videoParameterProperties
				}
			case videoParameterProperties:
				next = videoParameterSchema
			}
			if !cleanBusinessFields(child, music, video, depth+1, next) {
				return false
			}
			if scope == videoDirectory && next == videoParameterSchema && !mediaTransportSchemaSafe("video.capabilities", child, depth+1) {
				return false
			}
		}
	case string:
		return !inlineMedia.MatchString(node) && !imageTransport.MatchString(node)
	}
	return true
}
