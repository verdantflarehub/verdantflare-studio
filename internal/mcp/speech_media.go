package mcp

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// Match the public Speech contract. The service still validates required
// fields and synthesis parameters. A quote may omit the submission key.
var speechInputs = map[string][]string{
	"speech.capabilities": {},
	"speech.voices":       {"project_id", "revision_id"},
	"speech.create":       {"project_id", "revision_id", "idempotency_key", "utterance_id", "voice_profile", "world_voice", "text", "engine", "language", "emotion_vector", "emotion_text", "emotion_reference", "lexicon_ref", "shot_window_seconds", "script_ref"},
	"speech.list":         {"project_id", "status", "limit", "offset"},
	"speech.status":       {"project_id", "task_id", "idempotency_key"},
	"speech.result":       {"project_id", "task_id"},
	"speech.rate_content": {"project_id", "artifact_id", "rating", "reason", "reasons", "rubric_version", "evaluator_model"},
	"speech.budget":       {"tool", "arguments"},
}

// Check the advertised inputs, not unused historical schemas in $defs.
// The desktop directory digest is verified before removing old definitions.
func fixedSpeechDefinition(t ToolDefinition) bool {
	domain, _, _ := strings.Cut(t.Name, ".")
	if domain == "speech" || domain == "indextts2" || domain == "cosyvoice3" {
		defs, _ := t.InputSchema["$defs"].(map[string]any)
		refs := speechSchemaRefs{defs: defs, seen: make(map[string]bool)}
		if !checkMediaSchema(t.Name, t.InputSchema, 0, true, &refs) {
			return false
		}
	}
	if t.Name == "indextts2.synthesize" || t.Name == "cosyvoice3.synthesize" {
		props, _ := t.InputSchema["properties"].(map[string]any)
		for key, schema := range props {
			if !speechOperatorField(t.Name, key) {
				return false
			}
			switch key {
			case "voice_profile", "lexicon_ref", "script_ref":
				if !operatorArtifactSchema(schema) {
					return false
				}
			case "emotion_reference":
				ref, _ := schema.(map[string]any)
				fields, _ := ref["properties"].(map[string]any)
				if len(fields) != 2 || fields["alpha"] == nil || !operatorArtifactSchema(fields["artifact_id"]) {
					return false
				}
			}
		}
		return true
	}
	if !strings.HasPrefix(t.Name, "speech.") {
		return true
	}
	fields, known := speechInputs[t.Name]
	if !known {
		return false
	}
	props, _ := t.InputSchema["properties"].(map[string]any)
	for key := range props {
		if !slices.Contains(fields, key) {
			return false
		}
	}
	if t.Name == "speech.create" || t.Name == "speech.rate_content" {
		defs, _ := t.InputSchema["$defs"].(map[string]any)
		if t.InputSchema["type"] != "object" || t.InputSchema["additionalProperties"] != false ||
			!operatorArtifactSchema(defs["fixed_artifact_id"]) {
			return false
		}
	}
	fixed := func(value any) bool {
		schema, _ := value.(map[string]any)
		return schema["$ref"] == "#/$defs/fixed_artifact_id"
	}
	switch t.Name {
	case "speech.create":
		emotion, _ := props["emotion_reference"].(map[string]any)
		nested, _ := emotion["properties"].(map[string]any)
		return fixed(props["voice_profile"]) && fixed(props["lexicon_ref"]) && fixed(props["script_ref"]) &&
			emotion["type"] == "object" && emotion["additionalProperties"] == false &&
			schemaStringSet(emotion["required"], "artifact_id", "alpha") &&
			fixed(nested["artifact_id"]) && len(nested) == 2 && nested["alpha"] != nil
	case "speech.rate_content":
		return fixed(props["artifact_id"]) && props["project_id"] != nil && props["rating"] != nil &&
			schemaStringSet(t.InputSchema["required"], "project_id", "artifact_id", "rating")
	}
	return true
}

func operatorArtifactSchema(value any) bool {
	schema, _ := value.(map[string]any)
	return schema["type"] == "string" && schema["pattern"] == `^vfa1_[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`
}

func speechOperatorField(name, key string) bool {
	switch key {
	case "request_id":
		return true
	case "emotion_reference", "emotion_vector":
		return name == "indextts2.synthesize"
	}
	return slices.Contains(speechInputs["speech.create"], key)
}

func validSpeechArguments(name string, args map[string]any) bool {
	switch name {
	case "indextts2.budget", "cosyvoice3.budget":
		target := strings.TrimSuffix(name, ".budget") + ".synthesize"
		nested, _ := args["arguments"].(map[string]any)
		return len(args) == 2 && args["tool"] == target && nested != nil && validSpeechArguments(target, nested)
	case "indextts2.synthesize", "cosyvoice3.synthesize":
		_, world := args["world_voice"]
		_, profile := args["voice_profile"]
		if world && profile {
			return false
		}
		for key := range args {
			if !speechOperatorField(name, key) {
				return false
			}
		}
		return validSpeechValues(args)
	}
	if !strings.HasPrefix(name, "speech.") {
		return true
	}
	fields, known := speechInputs[name]
	if !known {
		return false
	}
	if name == "speech.budget" {
		target, _ := args["tool"].(string)
		nested, ok := args["arguments"].(map[string]any)
		return len(args) == 2 && ok && nested != nil && target != "speech.budget" && strings.HasPrefix(target, "speech.") && validSpeechArguments(target, nested)
	}
	if name == "speech.rate_content" {
		pid, _ := args["project_id"].(string)
		if !project.ValidID(pid) || args["artifact_id"] == nil {
			return false
		}
	}
	for key := range args {
		if !slices.Contains(fields, key) {
			return false
		}
	}
	return validSpeechValues(args)
}

var speechMediaURI = regexp.MustCompile(`(?i)data:\s*(?:audio|image|video)/[^,\s]+,`)

func validSpeechText(text string, dialogue bool) bool {
	return !inlineMedia.MatchString(text) && !speechMediaURI.MatchString(text) &&
		(dialogue || !imageTransport.MatchString(text))
}

func validSpeechValues(args map[string]any) bool {
	for key, value := range args {
		if text, ok := value.(string); ok && !validSpeechText(text, key == "text") {
			return false
		}
		switch key {
		case "voice_profile", "lexicon_ref", "script_ref", "artifact_id":
			id, _ := value.(string)
			if !validMediaID(id) {
				return false
			}
		case "world_voice":
			if !speechWorldVoice(value) {
				return false
			}
		case "emotion_reference":
			ref, _ := value.(map[string]any)
			id, _ := ref["artifact_id"].(string)
			if len(ref) != 2 || !validMediaID(id) || !speechNumber(ref["alpha"]) {
				return false
			}
		case "emotion_vector", "reasons":
			if _, ok := value.(string); key == "reasons" && ok {
				continue
			}
			list, ok := value.([]any)
			if !ok {
				return false
			}
			for _, entry := range list {
				text, str := entry.(string)
				if key == "reasons" && (!str || !validSpeechText(text, false)) || key == "emotion_vector" && !speechNumber(entry) {
					return false
				}
			}
		default:
			switch value.(type) {
			case nil, string, json.Number, float64, int, int64:
			default:
				return false
			}
		}
	}
	return true
}

func speechWorldVoice(value any) bool {
	ref, _ := value.(map[string]any)
	asset, _ := ref["asset_id"].(string)
	if !project.ValidID(asset) || len(ref) < 2 {
		return false
	}
	version := ""
	for key, v := range ref {
		if key == "asset_id" {
			continue
		}
		id, _ := v.(string)
		if (key != "version_id" && key != "asset_version_id") || !project.ValidID(id) || (version != "" && version != id) {
			return false
		}
		version = id
	}
	return true
}

func speechNumber(v any) bool {
	switch v.(type) {
	case json.Number, float64, int, int64:
		return true
	}
	return false
}

// Project only typed business fields. Rebuild text from the same data so an
// upstream content block cannot independently supply an audio stream.
var speechProfilePath = regexp.MustCompile(`^speech/voices/[a-z0-9][a-z0-9_-]{0,63}/profile\.json$`)

var speechFields = map[string][]string{
	"operator_task":       strings.Fields("task_id project_id idempotency_key status operator_app_id tool created_at artifact_id"),
	"task":                strings.Fields("task_id project_id status phase created_at updated_at service_version runtime_task_id project_archive candidate_state listening_review review title review_note timings voice_source error outputs model_manifest_sha256"),
	"speech.voices":       strings.Fields("project_id revision_id voices"),
	"speech.list":         strings.Fields("items tasks total limit offset"),
	"speech.rate_content": strings.Fields("project_id task_id artifact_id status rating previous_rating source rubric_version evaluator_model reasons reason rated_at rated_by human_cleared ignored"),
	"speech.budget":       strings.Fields("tool estimated_at basis status items reason points"),
	"speech.capabilities": strings.Fields("service_version engines content_rating operators"),
	"operators":           strings.Fields("app_id capabilities"),
	"engines":             strings.Fields("engine ready model_manifest_sha256 languages max_text_chars reference_audio emotion_inputs unsupported"),
	"reference_audio":     strings.Fields("min_seconds max_seconds max_bytes sample_rates_hz channels"),
	"content_rating":      strings.Fields("supported tool rubric_version ratings mcp_clear_supported"),
	"basis":               strings.Fields("count engine language characters segments candidates voice_source shot_window_seconds"),
	"cost":                strings.Fields("source unit amount"),
	"voices":              strings.Fields("voice_source world_voice reference_sha256 path voice_profile profile_sha256 schema_version voice_id label engine model_manifest_sha256 reference candidate_state listening_review compatible error"),
	"voice_source":        strings.Fields("kind world_voice reference_sha256 voice_profile profile_sha256"),
	"reference":           strings.Fields("artifact_id sha256"),
	"outputs":             strings.Fields("name artifact_id sha256 size mime"),
	"timings":             strings.Fields("queue_seconds load_seconds inference_seconds"),
	"failure":             strings.Fields("error deprecated_alias canonical_tool"),
	"error":               strings.Fields("code error_code message retryable field retrying recovery_required"),
}

func projectSpeechFields(kind string, data map[string]any) bool {
	for key, v := range data {
		if !slices.Contains(speechFields[kind], key) {
			delete(data, key)
			continue
		}
		if text, ok := v.(string); ok && !validSpeechText(text, false) {
			if kind == "error" && key == "message" {
				delete(data, key)
				continue
			}
			return false
		}
		switch key {
		case "path":
			path, _ := v.(string)
			if !speechProfilePath.MatchString(path) {
				return false
			}
		case "artifact_id", "voice_profile":
			id, _ := v.(string)
			if !validMediaID(id) {
				return false
			}
		case "world_voice":
			if !speechWorldVoice(v) {
				return false
			}
		case "items", "tasks", "outputs", "voices", "engines", "operators":
			child := key
			if key == "tasks" || key == "items" {
				child = "task"
			}
			if kind == "speech.budget" {
				child = "cost"
			}
			list, ok := v.([]any)
			if !ok {
				return false
			}
			slots := map[string]bool{}
			for _, item := range list {
				obj, ok := item.(map[string]any)
				if !ok || !projectSpeechFields(child, obj) {
					return false
				}
				if key == "outputs" {
					name, _ := obj["name"].(string)
					if slots[name] {
						return false
					}
					slots[name] = true
				}
			}
		case "reference", "reference_audio", "timings", "content_rating", "basis":
			obj, ok := v.(map[string]any)
			if !ok || !projectSpeechFields(key, obj) {
				return false
			}
		case "languages", "emotion_inputs", "unsupported", "sample_rates_hz", "ratings", "reasons", "capabilities":
			list, ok := v.([]any)
			if !ok {
				return false
			}
			for _, item := range list {
				switch entry := item.(type) {
				case string:
					if !validSpeechText(entry, false) {
						return false
					}
				case json.Number:
				default:
					return false
				}
			}
		default:
			switch val := v.(type) {
			case map[string]any:
				if speechFields[key] == nil || !projectSpeechFields(key, val) {
					return false
				}
			case []any:
				return false
			}
		}
	}
	if kind == "outputs" || kind == "reference" {
		sha, _ := data["sha256"].(string)
		if data["artifact_id"] == nil || !projectTransferSHA(sha) {
			return false
		}
		if kind == "outputs" {
			size, _ := data["size"].(json.Number)
			n, err := size.Int64()
			name, _ := data["name"].(string)
			mime, _ := data["mime"].(string)
			audio := (name == "original.wav" || name == "editing.wav") && (mime == "audio/wav" || mime == "audio/x-wav")
			report := (name == "report.json" || name == "generation.json") && mime == "application/json"
			if err != nil || n <= 0 || (!audio && !report) {
				return false
			}
		}
	}
	return true
}

// Speech can return the same output slots on create, status and both list
// aliases. Filtered results may legitimately have an empty outputs array.
func speechOutputsMatch(name string, args, data map[string]any) bool {
	matches := func(row map[string]any) bool {
		if _, present := row["outputs"]; !present {
			return name != "speech.result"
		}
		task, _ := row["task_id"].(string)
		pid, _ := row["project_id"].(string)
		return row["status"] == "succeeded" && task != "" && project.ValidID(pid) &&
			(name == "speech.list" && args["project_id"] == nil || args["project_id"] == pid) &&
			(name != "speech.result" && args["task_id"] == nil || args["task_id"] == task)
	}
	if name == "speech.list" {
		for _, key := range []string{"tasks", "items"} {
			rows, _ := data[key].([]any)
			for _, item := range rows {
				row, _ := item.(map[string]any)
				if !matches(row) {
					return false
				}
			}
		}
		return true
	}
	return matches(data)
}

func speechResult(name string, args map[string]any, raw json.RawMessage) (json.RawMessage, bool) {
	var wrapper struct {
		Failed  bool              `json:"isError"`
		Data    map[string]any    `json:"structuredContent"`
		Content []json.RawMessage `json:"content"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&wrapper) != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || (wrapper.Data == nil && len(wrapper.Content) != 0) {
		return nil, false
	}
	kind := name
	if wrapper.Failed {
		kind = "failure"
	} else if kind == "speech.create" || kind == "speech.status" || kind == "speech.result" {
		kind = "task"
	}
	if !projectSpeechFields(kind, wrapper.Data) || !wrapper.Failed && !speechOutputsMatch(name, args, wrapper.Data) {
		return nil, false
	}
	out := map[string]any{"isError": wrapper.Failed}
	if wrapper.Data != nil {
		text, err := json.Marshal(wrapper.Data)
		if err != nil {
			return nil, false
		}
		out["structuredContent"] = wrapper.Data
		out["content"] = []map[string]string{{"type": "text", "text": string(text)}}
	}
	b, err := json.Marshal(out)
	return b, err == nil
}
