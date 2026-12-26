package mcp

import (
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"
)

const shotProject = "01972910-23f5-7045-ad7a-12554f53b719"
const shotAttempt = "01972911-23f5-7045-ad7a-12554f53b717"

func shotTools() []ToolDefinition {
	var tools []ToolDefinition
	for _, n := range strings.Fields("image.capabilities image.create image.status image.result video.capabilities project.production_read project.skill_guide project.production_apply video.production_shoot") {
		tool := ToolDefinition{Name: n}
		if n == "project.production_apply" || n == "video.production_shoot" {
			tool.Description = "fixed_frame_v1"
		}
		tools = append(tools, tool)
	}
	return tools
}

func TestNaturePreset(t *testing.T) {
	tools := shotTools()
	args := map[string]any{"prompt": "一阵风拂过麦田", "project_id": shotProject}
	envelope := map[string]any{"name": "image.create", "preset": natureFrame, "arguments": args}
	name, result, raw, err := UnwrapInvocation(tools, envelope)
	if err != nil || name != "image.create" || len(args) != 2 {
		t.Fatal("wrong dispatch or changed input", err)
	}
	want := map[string]any{"prompt": args["prompt"], "project_id": shotProject, "engine": "moss-image", "model": "moss-image-sft-int8-convrot", "width": 1344, "height": 768, "aspect_ratio": "16:9", "wait_seconds": 0, "idempotency_key": "vf-nature-frame-" + shotProject}
	encoded, _ := json.Marshal(want)
	if !reflect.DeepEqual(want, result) || string(raw) != string(encoded) {
		t.Fatal("request is not the fixed Image queue request", result)
	}
	_, _, again, err := UnwrapInvocation(tools, envelope)
	if err != nil || string(again) != string(raw) {
		t.Fatal("unstable replay")
	}
	args["project_id"] = shotAttempt
	_, other, _, err := UnwrapInvocation(tools, envelope)
	if err != nil || other["idempotency_key"] == result["idempotency_key"] {
		t.Fatal("project leaked")
	}
	// The original incident began with an unconstrained 1536x864 image.
	args["width"] = 1536
	args["height"] = 864
	if _, _, _, e := UnwrapInvocation(tools, envelope); e != ErrNatureFrame {
		t.Fatal("accepted incompatible dimensions")
	}
	delete(envelope, "preset")
	_, normal, _, e := UnwrapInvocation(tools, envelope)
	if e != nil || !reflect.DeepEqual(normal, args) {
		t.Fatal("changed standalone image")
	}
}

func TestNatureRouteDiscoveryAndScope(t *testing.T) {
	tools := shotTools()
	workflow := func(catalog []ToolDefinition, query string) bool {
		r, e := Discover(catalog, map[string]any{"query": query})
		if e != nil {
			t.Fatal(e)
		}
		return r.(map[string]any)["structuredContent"].(map[string]any)["workflow"] == natureWorkflow
	}
	if !workflow(tools, "自然单镜") || workflow(tools, "出图") || workflow(tools, "不要自然单镜") {
		t.Fatal("wrong recipe scope")
	}
	args := map[string]any{"project_id": shotProject, "prompt": "river"}
	env := map[string]any{"name": "image.create", "preset": natureFrame, "arguments": args}
	for i, tool := range tools {
		if tool.Description == "fixed_frame_v1" {
			old := append([]ToolDefinition{}, tools...)
			old[i].Description = "legacy"
			if workflow(old, "自然单镜") {
				t.Fatal("mixed versions", tool.Name)
			}
		}
		missing := append(append([]ToolDefinition{}, tools[:i]...), tools[i+1:]...)
		_, _, _, err := UnwrapInvocation(missing, env)
		if workflow(missing, "自然单镜") || err == nil {
			t.Fatalf("ignored missing %s", tool.Name)
		}
	}
	for key, val := range map[string]any{"name": "imagemoss.generate", "headers": "other", "preset": "unknown", "arguments": map[string]any{"project_id": "other", "prompt": "river"}} {
		mod := maps.Clone(env)
		mod[key] = val
		if _, _, _, err := UnwrapInvocation(append(tools, ToolDefinition{Name: "imagemoss.generate"}), mod); err == nil {
			t.Fatal(key)
		}
	}
	for _, field := range []string{"channel_account_id", "model", "engine", "idempotency_key", "source_artifact_id"} {
		args[field] = "override"
		if _, _, _, err := UnwrapInvocation(tools, env); err == nil {
			t.Fatal(field)
		}
		delete(args, field)
	}
}

func TestShotCannotFallBackToUncollectedVideo(t *testing.T) {
	args := map[string]any{"idempotency_key": "film-" + shotAttempt, "image_guidance": "reference"}
	for _, n := range []string{"video.create", "video.generate", "videoh3.generate"} {
		if !IsShotFallback(n, args) {
			t.Fatal(n)
		}
	}
	for _, n := range []string{"video.production_shoot", "image.create", "video.status", "video.result"} {
		if IsShotFallback(n, args) {
			t.Fatal(n)
		}
	}
	args["idempotency_key"] = "film-independent"
	if IsShotFallback("video.create", args) {
		t.Fatal("unrelated key")
	}
}

func TestOnlyArchivedAttemptGetsStudioLink(t *testing.T) {
	resource := "https://studio.example.org/mcp"
	args := map[string]any{"action": "status", "project_id": shotProject, "attempt": shotAttempt}
	data := map[string]any{"attempt": shotAttempt, "status": "archived", "project_phase": "archived", "task_id": "vec-example"}
	test := func(resource string, data map[string]any, isError bool, want bool) {
		t.Helper()
		reply := map[string]any{"structuredContent": data, "isError": isError, "content": []any{"original"}}
		AddShotLink(resource, "video.production_shoot", args, reply)
		content := reply["content"].([]any)
		if (len(content) == 2) != want || content[len(content)-1] != "original" {
			t.Fatal(resource, data)
		}
		if want && !strings.Contains(content[0].(map[string]any)["text"].(string), "https://studio.example.org/#/apps/project/projects?project="+shotProject+"&tab=shots&category=creative_video") {
			t.Fatal(content)
		}
	}
	test(resource, data, false, true)
	test(resource, data, true, false)
	test("https://studio.example.org/mcp?x", data, false, false)
	for k, v := range map[string]string{"status": "succeeded", "project_phase": "submitted", "attempt": shotProject, "task_id": ""} {
		d := maps.Clone(data)
		d[k] = v
		test(resource, d, false, false)
	}
}

func TestShotDeliverySurvivesStructuredOrFirstTextOnlyClients(t *testing.T) {
	const origin = "https://studio.example.org/mcp"
	const link = "https://studio.example.org/#/apps/project/projects?project=" + shotProject + "&tab=shots&category=creative_video"
	args := map[string]any{"project_id": shotProject, "attempt": shotAttempt, "action": "status"}
	prod := map[string]any{"phase": "archived", "attempt": shotAttempt, "file_id": shotProject, "task_id": "vec-example"}
	for _, method := range []string{"video.production_shoot", "project.production_read"} {
		data := map[string]any{"project_id": shotProject, "production": prod}
		if method == "video.production_shoot" {
			data = map[string]any{"attempt": shotAttempt, "status": "archived", "project_phase": "archived", "task_id": "vec-example"}
		}
		encoded, _ := json.Marshal(data)
		reply := map[string]any{"structuredContent": data, "content": []any{map[string]any{"type": "text", "text": string(encoded)}, "trailer"}}
		AddShotLink(origin, method, args, reply)
		blocks := reply["content"].([]any)
		if len(blocks) != 2 || blocks[1] != "trailer" || data["playback_url"] != nil {
			t.Fatal(reply)
		}
		structured := reply["structuredContent"].(map[string]any)
		text := blocks[0].(map[string]any)["text"].(string)
		var first map[string]any
		if json.Unmarshal([]byte(text), &first) != nil || !reflect.DeepEqual(first, structured) || first["playback_url"] != link || !strings.Contains(text, link) {
			t.Fatal(text)
		}
		delete(first, "playback_url")
		delete(first, "delivery_instruction")
		if !reflect.DeepEqual(first, data) {
			t.Fatal("native fields changed")
		}
	}
	for key, bad := range map[string]string{"phase": "submitted", "file_id": "", "task_id": "", "attempt": "malformed", "project_id": shotAttempt} {
		p := maps.Clone(prod)
		data := map[string]any{"project_id": shotProject, "production": p}
		if key == "project_id" {
			data[key] = bad
		} else {
			p[key] = bad
		}
		reply := map[string]any{"structuredContent": data}
		AddShotLink(origin, "project.production_read", args, reply)
		if reply["content"] != nil || data["playback_url"] != nil {
			t.Fatal(key)
		}
	}
}

func TestManagedShotReadProjectsLinkWithoutRoundingOrMutatingUnrelatedReceipts(t *testing.T) {
	const name = "project.production_read"
	const origin = "https://studio.example.org/mcp"
	if !Managed(name) {
		t.Fatal("recheck relay representation")
	}
	raw := json.RawMessage(`{"content":[{"type":"text","text":"{}"}],"structuredContent":{"project_id":"` + shotProject + `","epoch":9007199254740993,"empty":null,"production":{"phase":"archived","file_id":"` + shotProject + `","attempt":"` + shotAttempt + `","task_id":"vec-1"}}}`)
	args := map[string]any{"project_id": shotProject}
	res, ok := AddShotLink(origin, name, args, raw).(map[string]any)
	if !ok {
		t.Fatal("archived project read did not get link")
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), `"epoch":9007199254740993`) || !strings.Contains(string(b), `"empty":null`) || !strings.Contains(string(b), `"playback_url":"https://studio.example.org/`) {
		t.Fatal("lost metadata or link")
	}
	for _, other := range []json.RawMessage{
		json.RawMessage(strings.Replace(string(raw), "archived", "approved", 1)),
		json.RawMessage(strings.Replace(string(raw), shotProject, shotAttempt, 1)),
		json.RawMessage(strings.Replace(string(raw), `"content":`, `"isError":true,"content":`, 1)),
		json.RawMessage(`{"structuredContent":null}`),
	} {
		if !reflect.DeepEqual(AddShotLink(origin, name, args, other), other) {
			t.Fatal("rewrote non-delivery response")
		}
	}
}

func TestRehearsalDiscoveryWithoutMedia(t *testing.T) {
	tools := []ToolDefinition{{Name: "project.production_read"}, {Name: "project.skill_guide"}, {Name: "project.production_apply"}}
	for _, q := range []string{"镜头排演", "导演派单"} {
		for n := 2; n <= 3; n++ {
			r, e := Discover(tools[:n], map[string]any{"query": q})
			if e != nil {
				t.Fatal(e)
			}
			data := r.(map[string]any)["structuredContent"].(map[string]any)
			workflow, ok := data["workflow"].(string)
			if ok != (n == 3) || ok && (!strings.Contains(workflow, "stage=plan") || !strings.Contains(workflow, "rehearse") || strings.Contains(workflow, "production_shoot")) {
				t.Fatal("wrong scope", q, n)
			}
		}
	}
	if strings.Contains(natureWorkflow, "crew-camera") || strings.Index(natureWorkflow, "stage=plan") > strings.Index(natureWorkflow, "image.create") || !strings.Contains(natureWorkflow, "360") {
		t.Fatal("forced roles or missing pre-frame direction")
	}
}
