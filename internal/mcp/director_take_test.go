package mcp

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
)

const takeTask = "vec-20260101010101-9999"

func takeTools() []ToolDefinition {
	var list []ToolDefinition
	for _, name := range strings.Fields("project.open artifact.read video.status video.result video.create project.commit") {
		list = append(list, ToolDefinition{Name: name, InputSchema: map[string]any{"type": "object"}})
	}
	return list
}

func takeReadArgs() map[string]any {
	return map[string]any{"mode": "text", "access": map[string]any{"project_id": shotProject, "project_revision_id": shotAttempt}, "content_ref": map[string]any{
		"store_id": "01972910-23f5-7045-ad7a-12554f53b711", "artifact_id": "01972910-23f5-7045-ad7a-12554f53b712", "version_id": "01972910-23f5-7045-ad7a-12554f53b713"}}
}

func TestDirectorTakeScopeAndDiscovery(t *testing.T) {
	tools := takeTools()
	for _, tc := range []struct {
		tools         []ToolDefinition
		site, enabled bool
	}{{tools, true, true}, {tools, false, false}, {tools[1:], true, false}, {tools[:1], true, false}} {
		list := LiteCatalog(tc.tools, tc.site)
		props := list[len(list)-1].InputSchema["properties"].(map[string]any)
		if (props[DirectorTake] != nil) != tc.enabled {
			t.Fatal("incorrect reach")
		}
		result, e := DiscoverCatalog(tc.tools, map[string]any{"query": "导演收片"}, tc.site)
		if e != nil {
			t.Fatal(e)
		}
		row := result.(map[string]any)["structuredContent"].(map[string]any)
		text := textOf(row, "workflow")
		if strings.Contains(text, DirectorTake) != tc.enabled {
			t.Fatal(text)
		}
		if tc.enabled {
			for _, s := range []string{"只补挂", "不重投", "实播", "技术岗", "原速连看", "授权内"} {
				if !strings.Contains(text, s) {
					t.Error(s)
				}
			}
		}
		for _, r := range row["tools"].([]any) {
			n := r.(map[string]string)["name"]
			if n == "video.create" || n == "project.commit" {
				t.Fatal(n)
			}
		}
	}
	r, _ := DiscoverCatalog(tools, map[string]any{"query": "出视频"}, true)
	if strings.Contains(fmt.Sprint(r), DirectorTake) {
		t.Fatal("direct flow changed")
	}
	in := takeReadArgs()
	env := map[string]any{"name": "artifact.read", "arguments": in, DirectorTake: takeTask}
	name, _, got, e := UnwrapInvocation(tools, env)
	want, _ := json.Marshal(in)
	if e != nil || name != "artifact.read" || string(got) != string(want) {
		t.Fatal("read changed", e)
	}
	for _, bad := range []map[string]any{
		{"name": "project.commit"}, {"name": "video.create"}, {DirectorTake: "x/y"}, {DirectorTake: 42}, {"preset": natureFrame}, {DirectorExpectation: map[string]any{}},
	} {
		a := maps.Clone(env)
		maps.Copy(a, bad)
		if _, _, _, err := UnwrapInvocation(tools, a); err == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []map[string]any{{"mode": "metadata"}, {"mode": "binary"}, {"content_ref": nil}, {"access": map[string]any{"project_id": shotProject}}, {"access": map[string]any{"project_id": shotProject, "project_revision_id": shotAttempt, "world_draft_id": shotProject}}, {DirectorTake: takeTask}} {
		a := maps.Clone(in)
		maps.Copy(a, bad)
		if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": "artifact.read", "arguments": a, DirectorTake: takeTask}); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestDirectorTakeEvidence(t *testing.T) {
	args := takeReadArgs()
	const run = `"run_ref":{"service_id":"video","run_id":"` + takeTask + `"}`
	const core = `{"key":"S01",` + run
	const missing = core + `,"versions":[{"purpose":"keyframe"},{"purpose":"storyboard"}]}`
	const file = `"01972910-23f5-7045-ad7a-12554f53b714"`
	const doc = `{"schema_version":1,"category":"ai_short_drama","kind":"project-content","overview":"PRIVATE_BODY","ai_short_drama":{"episodes":[{"key":"EP1","scenes":[{"key":"SC1","shots":[%s]}]}]}}`
	for _, tc := range []struct{ name, shots, action string }{
		{"only linked", missing, "check_binding"},
		{"empty results", core + `,"result_file_ids":[]}`, "check_binding"},
		{"other clip", missing + `,{"key":"S02","result_file_ids":[` + file + `]}`, "check_binding"},
		{"existing", core + `,"result_file_ids":[` + file + `],"versions":[{"purpose":"shot_video"}]}`, "verify_candidate"},
		{"inconsistent files", core + `,"versions":[{"purpose":"shot_video"}]}`, "verify_candidate"},
		{"other version", core + `,"versions":[{"purpose":"segment_video"}]}`, "verify_candidate"},
		{"unknown purpose", core + `,"versions":[{"purpose":"something_new"}]}`, "verify_candidate"},
		{"selection", core + `,"selected_result_file_id":` + file + `}`, "verify_candidate"},
		{"ambiguous", missing + "," + missing, ""},
		{"no match", strings.ReplaceAll(missing, takeTask, "other"), ""},
		{"wrong service", strings.ReplaceAll(missing, "video", "image"), ""},
		{"duplicate keys", core + "," + run + "}", ""},
		{"wrong version", missing, ""}, {"wrong hash", missing, ""}, {"error", missing, ""},
		{"other category", missing, ""}, {"broken", missing, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(doc, tc.shots)
			v := maps.Clone(args["content_ref"].(map[string]any))
			if tc.name == "other category" {
				body = strings.ReplaceAll(body, "ai_short_drama", "creative_video")
			}
			if tc.name == "broken" {
				body = body[:len(body)-1]
			}
			v["sha256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
			if tc.name == "wrong version" {
				v["version_id"] = shotAttempt
			}
			if tc.name == "wrong hash" {
				v["sha256"] = strings.Repeat("0", 64)
			}
			reply := map[string]any{"isError": tc.name == "error", "structuredContent": map[string]any{"version": v, "text": body, "mode": "text"}, "content": []any{map[string]any{"type": "text", "text": "PRIVATE_BODY"}}}
			raw, _ := json.Marshal(reply)
			for _, in := range []any{reply, json.RawMessage(raw)} {
				res := DirectorTakeReply(takeTask, args, in).(map[string]any)
				if strings.Contains(fmt.Sprint(res), "PRIVATE_BODY") {
					t.Fatal("body retained")
				}
				if tc.action == "" {
					if res["isError"] != true {
						t.Fatal("unverified", res)
					}
					continue
				}
				row := res["structuredContent"].(map[string]any)["director_handoff"].(map[string]any)
				if row["action"] != tc.action || row["review"] != "pending_playback" || row["scope"] != "document_only" || row["task_id"] != takeTask || row["shot_key"] != "S01" || row["revision"] != shotAttempt || row["playback_url"] != nil {
					t.Fatal(row)
				}
				first := res["content"].([]any)[0].(map[string]any)["text"].(string)
				if !strings.Contains(first, tc.action) {
					t.Fatal(first)
				}
			}
		})
	}
}
