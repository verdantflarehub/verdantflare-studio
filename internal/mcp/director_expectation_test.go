package mcp

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

func rehearsalCatalog() []ToolDefinition {
	tools := shotTools()
	for i := range tools {
		if tools[i].Name == "project.production_apply" {
			tools[i].InputSchema = map[string]any{"properties": map[string]any{"rehearsal_receipt": map[string]any{"type": "string"}}}
		}
	}
	return tools
}

func TestDirectorRehearsalDiscovery(t *testing.T) {
	for _, tc := range []struct {
		label       string
		tools       []ToolDefinition
		site, ready bool
	}{
		{"site", rehearsalCatalog(), true, true}, {"legacy", shotTools(), true, false}, {"other", rehearsalCatalog(), false, false}, {"partial", rehearsalCatalog()[:len(shotTools())-2], true, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			catalog := LiteCatalog(tc.tools, tc.site)
			props := catalog[len(catalog)-1].InputSchema["properties"].(map[string]any)
			if (props[DirectorExpectation] != nil) != tc.ready {
				t.Fatal("expectation advertised outside site capability")
			}
			if tc.label != "partial" {
				exact, err := DiscoverCatalog(tc.tools, map[string]any{"name": "project.production_apply"}, tc.site)
				if err != nil {
					t.Fatal(err)
				}
				data := exact.(map[string]any)["structuredContent"].(map[string]any)
				if (data["workflow"] != nil) != tc.ready {
					t.Fatal("wrong exact-name instructions")
				}
			}
			for _, query := range []string{"自然单镜", "镜头排演", "导演派单", "出图"} {
				d, e := DiscoverCatalog(tc.tools, map[string]any{"query": query}, tc.site)
				if e != nil {
					t.Fatal(e)
				}
				data := d.(map[string]any)["structuredContent"].(map[string]any)
				workflow, _ := data["workflow"].(string)
				extended := tc.ready && (query == "自然单镜" || query == "镜头排演")
				for _, key := range []string{DirectorExpectation, "rehearsal_receipt", "matched_text", "selected"} {
					if strings.Contains(workflow, key) != extended {
						t.Fatal(query, key)
					}
				}
				if extended && query == "自然单镜" && (!strings.Contains(workflow, "input_digest") || !strings.Contains(workflow, "arguments 顶层") || strings.Contains(workflow, "video.shot_generate")) {
					t.Fatal("invalid handoff")
				}
			}
		})
	}
}

func TestDirectorExpectationEnvelope(t *testing.T) {
	tools := rehearsalCatalog()
	args, pre, _ := rehearsalSample()
	env := map[string]any{"name": "project.production_apply", "arguments": args, DirectorExpectation: pre}
	name, inner, raw, e := UnwrapInvocation(tools, env)
	if e != nil || name != "project.production_apply" || !sameContent(inner, args) || strings.Contains(string(raw), "selected") || strings.Contains(string(raw), DirectorExpectation) {
		t.Fatal("Studio metadata reached Project")
	}
	for _, bad := range []map[string]any{
		{"name": "project.skill_guide"}, {"arguments": map[string]any{"action": "rehearse", DirectorExpectation: pre}}, {"arguments": map[string]any{"action": "draft"}}, {"arguments": map[string]any{"action": "approve"}}, {"preset": natureFrame}, {"extra": true}, {DirectorExpectation: nil}, {DirectorExpectation: map[string]any{}},
	} {
		x := maps.Clone(env)
		maps.Copy(x, bad)
		if _, _, _, e := UnwrapInvocation(tools, x); e == nil {
			t.Fatal("unsafe envelope", bad)
		}
	}
	if _, _, _, e := UnwrapInvocation(shotTools(), env); e == nil {
		t.Fatal("legacy service accepted comparison")
	}
	delete(env, DirectorExpectation)
	if _, _, _, e := UnwrapInvocation(shotTools(), env); e != nil {
		t.Fatal("legacy request rejected")
	}
}

func rehearsalSample() (map[string]any, map[string]any, map[string]any) {
	pre := map[string]any{"project_id": shotProject, "expected_revision_id": shotAttempt, "skill_version": "v",
		"shot": map[string]any{"schema_version": "vf.shot.nature/1", "shot_id": "s", "duration_seconds": 6, "intent": "交接", "composition": "双手同框，不加字幕。", "movement": "固定。",
			"beats": []any{map[string]any{"id": "B1", "start": 0, "end": 48, "action": "给方独持。"}, map[string]any{"id": "B2", "start": 48, "end": 144, "action": "对方握牢后才松手。"}}},
		"selected": []any{map[string]any{"role": "crew-shot", "method_id": "crew.shot.reach", "source": "shot.md", "sha256": strings.Repeat("1", 64), "field": "beats", "beat_id": "B1"},
			map[string]any{"role": "crew-props", "method_id": "crew.props.transfer", "source": "props.md", "sha256": strings.Repeat("2", 64), "field": "beats", "beat_id": "B2"}}}
	actual := map[string]any{"phase": "rehearsal", "rehearsal_receipt": "opaque-example", "shot": pre["shot"], "used": pre["selected"], "prompt_preview": "双手同框，不加字幕。 固定。 给方独持。 对方握牢后才松手。", "planned_frames": 144, "skill_version": "v"}
	raw, _ := json.Marshal(actual)
	actual = nil
	_ = json.Unmarshal(raw, &actual)
	decisions := []any{}
	for _, u := range actual["used"].([]any) {
		item := u.(map[string]any)
		decisions = append(decisions, map[string]any{"role": item["role"], "beat_id": item["beat_id"], "field": "beats", "reason": "核对动作", "ref": "fixture"})
	}
	requested := maps.Clone(actual["shot"].(map[string]any))
	delete(requested, "duration_seconds") // historical six seconds
	requested["decisions"] = decisions
	args := map[string]any{"project_id": shotProject, "expected_revision_id": shotAttempt, "shot": requested, "action": "rehearse"}
	return args, pre, actual
}

func TestDirectorIndependentReadback(t *testing.T) {
	for _, tc := range []struct{ change, problem string }{
		{"same", ""}, {"missing", "rehearsal_receipt"}, {"opposite", "B2"}, {"retime", "B1"}, {"wrong_beat", "B2"}, {"omitted", "composition"}, {"movement", "movement"}, {"frame_count", "planned_frames"},
		{"project", "project_id"}, {"revision", "expected_revision_id"}, {"version", "skill_version"}, {"preview", "prompt_preview"}, {"source", "selected[1]"}, {"digest", "selected[1]"}, {"method", "selected[1]"}, {"unlocated", "used"}, {"intent_only", "used"}, {"no_selection", "selected"}, {"missing_basis", "not_checked"}, {"old", "not_checked"},
	} {
		t.Run(tc.change, func(t *testing.T) {
			args, pre, d := rehearsalSample()
			shot := d["shot"].(map[string]any)
			beats := shot["beats"].([]any)
			b2 := beats[1].(map[string]any)
			used := d["used"].([]any)[1].(map[string]any)
			req := args["shot"].(map[string]any)
			switch tc.change {
			case "old":
				delete(d, "rehearsal_receipt")
				pre = nil
			case "missing_basis":
				pre = nil
			case "missing":
				delete(d, "rehearsal_receipt")
			case "opposite":
				b2["action"] = "她先松手。"
				d["prompt_preview"] = "双手同框，不加字幕。 固定。 给方独持。 她先松手。"
			case "retime":
				beats[0].(map[string]any)["end"] = 36
				b2["start"] = 36
			case "wrong_beat":
				b2["id"] = "B1"
			case "omitted":
				shot["composition"] = "双手同框。"
				req["composition"] = shot["composition"]
				d["prompt_preview"] = "双手同框。 固定。 给方独持。 对方握牢后才松手。"
			case "movement":
				shot["movement"] = "推近。"
			case "frame_count":
				d["planned_frames"] = 150
			case "project":
				pre["project_id"] = "other"
			case "revision":
				pre["expected_revision_id"] = "older"
			case "version":
				pre["skill_version"] = "older"
			case "preview":
				d["prompt_preview"] = "missing"
			case "source":
				used["source"] = "other.md"
			case "digest":
				used["sha256"] = strings.Repeat("3", 64)
			case "method":
				used["method_id"] = "crew.props.other"
			case "unlocated":
				used["beat_id"] = "B9"
			case "intent_only":
				for _, row := range []map[string]any{used, req["decisions"].([]any)[1].(map[string]any)} {
					delete(row, "beat_id")
					row["field"] = "intent"
				}
			case "no_selection":
				pre["selected"] = []any{}
			}
			data, _ := json.Marshal(d)
			raw, _ := json.Marshal(map[string]any{"structuredContent": d, "content": []any{map[string]any{"type": "text", "text": string(data)}}})
			reply := ReviewRehearsal(args, pre, json.RawMessage(raw)).(map[string]any)
			got := reply["structuredContent"].(map[string]any)
			status := got["director_review"].(map[string]any)
			text := reply["content"].([]any)[0].(map[string]any)["text"].(string)
			var both any
			if json.Unmarshal([]byte(text), &both) != nil || !sameContent(got, both) || status["approved"] != nil || status["scope"] != "text_only" {
				t.Fatal("invalid scope or split reply")
			}
			if tc.change == "opposite" && (status["positions_match_request"] != true || status["preview_matches_text"] != true || status["shot_matches_request"] != true) {
				t.Fatal("test must reproduce historical blind spot")
			}
			if tc.problem == "" {
				if status["independent"] != "matched_text" || got["rehearsal_receipt"] != "opaque-example" {
					t.Fatal(status)
				}
			} else {
				if strings.Contains(text, "opaque-example") || got["rehearsal_receipt"] != nil {
					t.Fatal("receipt leaked on mismatch")
				}
				if tc.problem == "not_checked" {
					if status["independent"] != "not_checked" {
						t.Fatal(status)
					}
				} else if status["independent"] != "return" || status["mismatch"] != tc.problem {
					t.Fatal(status)
				}
			}
		})
	}
}
