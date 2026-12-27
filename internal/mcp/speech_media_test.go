package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func speechRegistrationTool(name string) ToolDefinition {
	t := ToolDefinition{Name: name}
	if name != "speech.create" && name != "speech.rate_content" {
		return t
	}
	ref := map[string]any{"$ref": "#/$defs/fixed_artifact_id"}
	props := map[string]any{"project_id": map[string]any{"type": "string"}}
	t.InputSchema = map[string]any{"type": "object", "additionalProperties": false, "properties": props,
		"$defs": map[string]any{"fixed_artifact_id": map[string]any{"type": "string", "pattern": "^vfa1_[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"}}}
	if name == "speech.rate_content" {
		props["artifact_id"], props["rating"] = ref, map[string]any{"type": "string"}
		t.InputSchema["required"] = []any{"artifact_id", "project_id", "rating"}
	} else {
		props["voice_profile"], props["script_ref"], props["lexicon_ref"] = ref, ref, ref
		props["emotion_reference"] = map[string]any{"type": "object", "additionalProperties": false, "required": []any{"alpha", "artifact_id"},
			"properties": map[string]any{"alpha": map[string]any{"type": "number"}, "artifact_id": ref}}
	}
	return t
}

func TestSpeechDefinitionTarget(t *testing.T) {
	for _, name := range []string{"speech.create", "speech.rate_content"} {
		valid := speechRegistrationTool(name)
		args := map[string]any{"project_id": desktopArtifactID(), "voice_profile": "vfa1_" + desktopArtifactID()}
		if name == "speech.rate_content" {
			args = map[string]any{"project_id": desktopArtifactID(), "artifact_id": "vfa1_" + desktopArtifactID(), "rating": "general"}
		}
		invoke := map[string]any{"name": name, "arguments": args}
		if _, _, _, err := UnwrapInvocation([]ToolDefinition{valid}, invoke); !fixedSpeechDefinition(valid) || err != nil {
			t.Fatal(name)
		}
		open, legacy, incomplete := speechRegistrationTool(name), speechRegistrationTool(name), speechRegistrationTool(name)
		open.InputSchema["additionalProperties"] = true
		legacy.InputSchema["$defs"].(map[string]any)["fixed_artifact_id"].(map[string]any)["pattern"] = "^art_"
		if name == "speech.create" {
			incomplete.InputSchema["properties"].(map[string]any)["emotion_reference"].(map[string]any)["additionalProperties"] = true
		} else {
			incomplete.InputSchema["required"] = []any{"rating"}
		}
		missing := speechRegistrationTool(name)
		delete(missing.InputSchema, "$defs")
		for _, bad := range []ToolDefinition{{Name: name}, missing, open, legacy, incomplete} {
			if fixedSpeechDefinition(bad) || len(SiteTools([]ToolDefinition{bad})) != 0 {
				t.Fatal("published", name)
			}
			if _, _, _, err := UnwrapInvocation([]ToolDefinition{bad}, invoke); err == nil {
				t.Fatal("invoked", name)
			}
		}
	}
}

func TestSpeechMediaBoundary(t *testing.T) {
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid, task, fixed := desktopArtifactID(), desktopArtifactID(), "vfa1_"+desktopArtifactID()
	t.Setenv("STUDIO_SPEECH_TOKEN", "internal")
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var rpc struct {
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if json.NewDecoder(r.Body).Decode(&rpc) != nil {
			t.Error("request")
			return
		}
		data := map[string]any{"project_id": pid, "task_id": task, "status": "succeeded", "audio_url": "private"}
		if rpc.Params.Name == "speech.result" {
			data["outputs"] = []any{map[string]any{"name": "original.wav", "artifact_id": fixed, "size": 44, "mime": "audio/wav", "sha256": strings.Repeat("a", 64), "download_url": "private"}}
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{
			"isError": false, "content": []any{map[string]any{"type": "audio", "data": "private"}}, "structuredContent": data}})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	reg := ServiceRegistration{Domain: "speech", Endpoint: peer.URL}
	for _, name := range append([]string{"speech.budget"}, desktopSpeechNames...) {
		reg.Tools = append(reg.Tools, speechRegistrationTool(name))
	}
	g.services["speech"] = reg
	tools := g.ListTools()
	if len(tools) != 8 {
		t.Fatal("speech directory", len(tools))
	}
	for _, tool := range reg.Tools {
		name := tool.Name
		for _, key := range []string{"content_base64", "data_b64", "audio_url", "download_path", "return_wav_base64", "original", "chunk_index", "content_ref"} {
			args := map[string]any{"project_id": pid, key: "private"}
			if name == "speech.capabilities" {
				delete(args, "project_id")
			}
			if name == "speech.budget" {
				args = map[string]any{"tool": "speech.create", "arguments": args}
			}
			if _, status, _ := g.CallVerified(t.Context(), name, args, p, ""); status != 400 {
				t.Errorf("%s %s verified: %d", name, key, status)
			}
			if _, status, _ := g.call(t.Context(), name, args, nil); status != 400 {
				t.Errorf("%s %s proxy: %d", name, key, status)
			}
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args}); err == nil {
				t.Errorf("%s %s dynamic", name, key)
			}
		}
	}
	for _, args := range []map[string]any{
		{"voice_profile": map[string]any{"store_id": pid, "version_id": task}}, {"emotion_reference": map[string]any{"artifact_id": fixed, "alpha": 0.5, "content_ref": map[string]any{}}},
		{"world_voice": map[string]any{"asset_id": pid, "version_id": task, "audio_url": "private"}}, {"lexicon_ref": task}, {"script_ref": "art_old"},
		{"emotion_vector": []any{map[string]any{"data_b64": "private"}}},
	} {
		args["project_id"] = pid
		if _, status, _ := g.CallVerified(t.Context(), "speech.create", args, p, pid); status != 400 {
			t.Errorf("nested: %d", status)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("forwarded %d invalid requests", calls.Load())
	}
	t.Log("134 invalid verified/proxy requests rejected, 64 dynamic invocations rejected, zero upstream calls")
	for _, args := range []map[string]any{{"project_id": pid, "voice_profile": fixed, "emotion_reference": map[string]any{"artifact_id": fixed, "alpha": 0.5}, "text": "https://example.invalid/dialogue"}, {"project_id": pid, "world_voice": map[string]any{"asset_id": desktopArtifactID(), "asset_version_id": desktopArtifactID()}}} {
		if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": "speech.create", "arguments": args}); err != nil {
			t.Fatal(err)
		}
		if _, status, err := g.CallVerified(t.Context(), "speech.create", args, p, pid); err != nil || status != 200 {
			t.Fatal(status, err)
		}
	}
	value, status, err := g.CallVerified(t.Context(), "speech.result", map[string]any{"task_id": task, "project_id": pid}, p, pid)
	raw, _ := json.Marshal(value)
	if err != nil || status != 200 || strings.Contains(string(raw), "private") || strings.Count(string(raw), fixed) != 2 || calls.Load() != 3 {
		t.Fatal(status, err, string(raw))
	}
}

func TestSpeechLegacyDirectory(t *testing.T) {
	g := NewGatewayWithClient(nil)
	r := desktopAudioRegistrations(t, "https://speech.invalid/mcp")["speech"]
	g.services["speech"] = r
	names := map[string]bool{}
	for _, tool := range g.ListTools() {
		names[tool.Name] = true
	}
	if names["speech.create"] || names["speech.rate_content"] || !names["speech.list"] {
		t.Fatal(names)
	}
	if got := SiteTools(append([]ToolDefinition(nil), r.Tools...)); len(got) != 5 {
		t.Fatal("site", len(got))
	}
	for _, name := range []string{"speech.create", "speech.rate_content"} {
		out, err := Discover(r.Tools, map[string]any{"name": name, "include_schema": true})
		raw, _ := json.Marshal(out)
		if err != nil || strings.Contains(string(raw), name) {
			t.Fatal("legacy discovery", name, err)
		}
	}
}

func TestSpeechOutputSlots(t *testing.T) {
	if _, ok := speechResult("speech.voices", nil, json.RawMessage(`{"structuredContent":{"voices":[{"path":"https://example.invalid/input.wav"}]}}`)); ok {
		t.Fatal("external voice path")
	}
	if _, ok := speechResult("speech.result", nil, json.RawMessage(`{"content":[{"type":"audio","data":"private"}]}`)); ok {
		t.Fatal("unstructured audio")
	}
	fixed := "vfa1_" + desktopArtifactID()
	clip := map[string]any{"artifact_id": fixed, "name": "original.wav", "size": 45, "mime": "audio/wav", "sha256": strings.Repeat("a", 64)}
	check := func(items []any, want bool) {
		t.Helper()
		args := map[string]any{"project_id": desktopArtifactID(), "task_id": "one"}
		raw, _ := json.Marshal(map[string]any{"structuredContent": map[string]any{"outputs": items, "project_id": args["project_id"], "task_id": "one", "status": "succeeded"}})
		if _, ok := speechResult("speech.result", args, raw); ok != want {
			t.Fatal(items, ok)
		}
	}
	check([]any{clip}, true)
	check([]any{clip, clip}, false)
	clip["name"] = "report.json"
	check([]any{clip}, false)
	clip["mime"] = "application/json"
	check([]any{clip}, true)
	clip["artifact_id"] = desktopArtifactID()
	check([]any{clip}, false)
}

func TestSpeechTransportValues(t *testing.T) {
	pid := desktopArtifactID()
	for _, value := range []string{"data:audio/wav;base64,QUJD", "DATA:audio/wav,%41", "https://example.invalid/a.wav"} {
		for name, args := range map[string]map[string]any{
			"speech.rate_content": {"project_id": pid, "artifact_id": "vfa1_" + desktopArtifactID(), "reasons": []any{"ok", value}},
			"speech.status":       {"project_id": pid, "task_id": value},
		} {
			if validSpeechArguments(name, args) || validSpeechArguments("speech.budget", map[string]any{"tool": name, "arguments": args}) {
				t.Fatalf("%s accepted transport value", name)
			}
		}
		if validSpeechArguments("speech.create", map[string]any{"text": value}) != strings.HasPrefix(value, "https:") {
			t.Fatal("unexpected dialogue filtering")
		}
		raw, _ := json.Marshal(map[string]any{"isError": true, "structuredContent": map[string]any{
			"error": map[string]any{"code": "denied", "message": value},
		}})
		out, ok := speechResult("speech.result", nil, raw)
		if !ok || strings.Contains(string(out), value) || strings.Count(string(out), "denied") != 2 {
			t.Fatalf("unexpected error projection: %s", out)
		}
		if projectSpeechFields("engines", map[string]any{"languages": []any{"en", value}}) ||
			projectSpeechFields("task", map[string]any{"title": value}) {
			t.Fatal("transport value in speech receipt")
		}
	}
}

func TestSpeechOutputScope(t *testing.T) {
	pid := desktopArtifactID()
	for _, name := range []string{"speech.result", "speech.status", "speech.create", "speech.list"} {
		args := map[string]any{"project_id": pid}
		if name == "speech.result" || name == "speech.status" {
			args["task_id"] = "one"
		}
		for _, key := range []string{"tasks", "items"} {
			row := map[string]any{"project_id": pid, "status": "succeeded", "task_id": "one", "outputs": []any{}}
			data := row
			if name == "speech.list" {
				data = map[string]any{key: []any{row}}
			}
			check := func(want bool) {
				t.Helper()
				raw, _ := json.Marshal(map[string]any{"structuredContent": data})
				if _, ok := speechResult(name, args, raw); ok != want {
					t.Fatal(name, key, "output scope", ok)
				}
			}
			check(true)
			row["project_id"] = desktopArtifactID()
			check(false)
			row["project_id"], row["status"] = pid, "running"
			check(false)
			row["status"], row["task_id"] = "succeeded", "other"
			check(args["task_id"] == nil)
			delete(row, "task_id")
			check(false)
			if name != "speech.list" {
				break
			}
		}
	}
}

func TestSpeechResponseProjection(t *testing.T) {
	for name := range speechInputs {
		t.Run(name, func(t *testing.T) {
			for _, failed := range []bool{false, true} {
				data := map[string]any{"content_ref": "private", "audio_url": "private", "chunks": []any{"private"}}
				args := map[string]any{"project_id": desktopArtifactID(), "task_id": "one"}
				if name == "speech.result" {
					data["project_id"], data["task_id"], data["status"], data["outputs"] = args["project_id"], "one", "succeeded", []any{}
				}
				if failed {
					data["error"] = map[string]any{"code": "unavailable", "retryable": true, "data_b64": "private"}
				}
				raw, _ := json.Marshal(map[string]any{"isError": failed, "structuredContent": data, "content": []any{map[string]any{"type": "text", "text": "private"}}})
				out, ok := speechResult(name, args, raw)
				if !ok || strings.Contains(string(out), "private") || failed != strings.Contains(string(out), "unavailable") {
					t.Fatal(string(out))
				}
			}
		})
	}
}

func TestSpeechFixedInputs(t *testing.T) {
	fixed := "vfa1_" + desktopArtifactID()
	pid := desktopArtifactID()
	for name, args := range map[string]map[string]any{
		"speech.create":       {"voice_profile": fixed, "script_ref": fixed, "lexicon_ref": fixed, "emotion_vector": []any{0.1, 0, 0, 0, 0, 0, 0, 0}},
		"speech.rate_content": {"project_id": pid, "artifact_id": fixed, "rating": "general", "reasons": []any{"reviewed"}},
		"speech.budget":       {"tool": "speech.create", "arguments": map[string]any{"project_id": pid, "voice_profile": fixed}},
	} {
		if !validSpeechArguments(name, args) {
			t.Fatal(name)
		}
	}
	for _, args := range []map[string]any{{"artifact_id": fixed}, {"project_id": pid, "artifact_id": pid}, {"project_id": pid, "artifact_id": fixed, "task_id": pid}} {
		if validSpeechArguments("speech.rate_content", args) {
			t.Fatal("legacy rating")
		}
	}
}
