package mcp

import (
	"strings"
	"testing"
)

func TestNatureSequence(t *testing.T) {
	catalog := shotTools()
	props := map[string]any{"rehearsal_receipt": map[string]any{"type": "string"}}
	for i, tool := range catalog {
		if tool.Name == "project.production_apply" {
			catalog[i].InputSchema = map[string]any{"properties": props}
		}
	}
	workflow := func(q string, tools []ToolDefinition) string {
		t.Helper()
		r, err := DiscoverCatalog(tools, map[string]any{"query": q}, true)
		if err != nil {
			t.Fatal(err)
		}
		v, _ := r.(map[string]any)["structuredContent"].(map[string]any)["workflow"].(string)
		return v
	}
	if workflow("自然多镜", catalog) != "" {
		t.Fatal("old project advertised multi-shot")
	}
	for _, k := range []string{"sequence", "clips", "edit_decision"} {
		props[k] = map[string]any{}
	}
	if !strings.Contains(workflow("电影导演", catalog), "自然多镜") || !strings.Contains(workflow("自然多镜", catalog), "take_key") || workflow("自然多镜", catalog[1:]) != "" {
		t.Fatal("incorrect capability check")
	}
	frame := func(shot string) string {
		args := map[string]any{"project_id": shotProject, "prompt": "白色贝壳", "shot_id": shot}
		_, frame, _, err := UnwrapInvocation(catalog, map[string]any{"name": "image.create", "arguments": args, "preset": natureFrame})
		if err != nil || frame["shot_id"] != nil {
			t.Fatal(err)
		}
		return frame["idempotency_key"].(string)
	}
	if frame("S01") == frame("S02") || frame("S02") != frame("S02") {
		t.Fatal("incorrect frame replay")
	}
	cut := map[string]any{"edit_id": shotAttempt, "file_id": shotProject, "timeline_file_id": shotProject}
	data := map[string]any{"project_id": shotProject, "revision": shotAttempt, "production": map[string]any{"phase": "cut", "cut": cut}}
	link := func() string {
		reply := map[string]any{"structuredContent": data}
		AddShotLink("https://studio.example.org/mcp", "project.production_read", map[string]any{"project_id": shotProject}, reply)
		url, _ := reply["structuredContent"].(map[string]any)["playback_url"].(string)
		return url
	}
	if link() != "" {
		t.Fatal("linked unarchived output")
	}
	cut["artifact_id"] = shotAttempt
	if link() != "" {
		t.Fatal("linked bare version")
	}
	cut["artifact_id"] = "vfa1_" + shotAttempt
	if !strings.Contains(link(), "tab=delivery") || !strings.Contains(link(), "package="+shotAttempt) {
		t.Fatal("missing package link")
	}
	cut["edit_id"] = "invalid&foo=bar"
	if link() != "" {
		t.Fatal("invalid link")
	}
}
