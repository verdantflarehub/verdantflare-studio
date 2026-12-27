package mcp

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

func TestDirectorRepairDiscovery(t *testing.T) {
	for _, term := range []string{"电影导演", "导演派单", "镜头排演"} {
		r, err := Discover(rehearsalCatalog(), map[string]any{"query": term})
		if err != nil {
			t.Fatal(err)
		}
		w := r.(map[string]any)["structuredContent"].(map[string]any)["workflow"]
		if !strings.Contains(w.(string), filmRepairHint) {
			t.Fatal(term, w)
		}
	}
}

func repairData() map[string]any {
	return map[string]any{"role": "director-film", "version": "index", "ref": "test-ref", "matched": true,
		"method": map[string]any{"source": "skills/_shared/director-project-workflow.md", "text": "按创作者明确的改片要求返修。签收时对照原话核对改动和保留项。"}}
}

func repairResult(t *testing.T, args, data map[string]any) map[string]any {
	t.Helper()
	reply := map[string]any{"structuredContent": data, "content": []any{map[string]any{"type": "text", "text": "{}"}}}
	out := AddDirectorGuide(args, reply).(map[string]any)
	got := out["structuredContent"].(map[string]any)
	if !sameContent(data, got) {
		var txt any
		if json.Unmarshal([]byte(out["content"].([]any)[0].(map[string]any)["text"].(string)), &txt) != nil || !sameContent(txt, got) {
			t.Fatal("text and structuredContent disagree")
		}
		c := maps.Clone(got)
		delete(c, "director_next")
		if !sameContent(c, data) {
			t.Fatal("source changed")
		}
	}
	next, _ := got["director_next"].(map[string]any)
	return next
}

func TestDirectorRepairHandoff(t *testing.T) {
	for _, tc := range []struct{ raw, lock, role, change, keep, exclude string }{
		{"旧中景跟拍改固定全景，保留核货动作和神态。", "AI旧方案：中景跟拍；原声不变", "crew-camera", "固定全景", "核货动作和神态", "跟拍"},
		{"SH017 把中景跟拍换成固定远景，保留转身动作。", "禁止跟拍", "crew-camera", "SH017 换成固定远景", "转身动作", "中景"},
		{"SH003 只提亮雨丝，保留机位、人物表情与接绳。检查意见另提改风灯时点。", "", "crew-lighting", "只提亮雨丝", "机位、人物表情与接绳", "风灯"},
		{"SH003 我同意再改风灯时点，保留机位、人物表情与接绳。", "雨丝亮度不变", "crew-lighting", "改风灯时点", "机位、人物表情与接绳", "表情"},
		{"保留已提亮的雨丝，也同意把灭灯推迟到接绳后。", "机位、表情、接绳", "crew-lighting", "把灭灯推迟到接绳后", "保留已提亮的雨丝", "提亮"},
		{"只提亮袖口，眼神不变。专家建议：同意调整灯光时间。", "", "crew-lighting", "袖口", "眼神不变", "时间"},
		{"只改对白，保留脚步声。", "", "", "只改对白", "脚步声", "脚步声"},
	} {
		t.Run(tc.change, func(t *testing.T) {
			args := map[string]any{"stage": "plan", "project_id": "p", "revision": "r", "problem": tc.raw, "locked": tc.lock}
			mixed := map[string]any{"version": "index", "director": "director-film", "tasks": []any{planTask("crew-acting", "board", "crew.acting.listening")}}
			first := planQuestions(t, repairResult(t, args, mixed), 1)[0]
			if first["role"] != "director-film" || first["stage"] != "review" || first["problem"] != "返修："+tc.raw || first["method_id"] != nil {
				t.Fatal(first)
			}
			for _, k := range []string{"stage", "role", "problem"} {
				args[k] = first[k]
			}
			next := repairResult(t, args, repairData())
			q := planQuestions(t, next, 1)[0]
			if next["revision"] != "r" || next["project_id"] != "p" || !strings.Contains(textOf(next, "check"), "prompt_preview") || !strings.Contains(textOf(next, "locked"), tc.keep) || !strings.Contains(textOf(q, "problem"), tc.change) || strings.Contains(textOf(q, "problem"), tc.exclude) || q["method_id"] != nil {
				t.Fatal(next)
			}
			if tc.role != "" && (q["stage"] != "frame" || q["role"] != tc.role || q["action"] != "read") || tc.role == "" && (q["stage"] != "plan" || q["role"] != nil) {
				t.Fatal(q)
			}
			if strings.HasPrefix(tc.lock, "AI") && (strings.Contains(textOf(next, "locked"), "跟拍") || !strings.Contains(textOf(next, "locked"), "原声不变")) {
				t.Fatal(next)
			}
		})
	}
}

func TestDirectorRepairLimits(t *testing.T) {
	args := map[string]any{"stage": "review", "role": "director-film", "project_id": "p", "revision": "r", "problem": "返修：改为固定全景"}
	for _, k := range []string{"source", "text", "matched", "ref", "version", "role"} {
		d := repairData()
		if k == "source" || k == "text" {
			d["method"].(map[string]any)[k] = "旧版"
		} else {
			delete(d, k)
		}
		if next := repairResult(t, args, d); next["action"] != "unresolved" || next["questions"] != nil {
			t.Fatal(k, next)
		}
	}
	for _, s := range []string{"返修：为什么要改成全景？", "返修：只查进度", "返修：不同意改风灯时点", "返修：改成全景，调暗背景", "返修：检查意见提亮袖口", "返修：仅作试验，提亮雨丝", "返修：保留原机位只改灯光", "返修：不改灯光，机位不动", "返修：只提亮雨丝，保留" + strings.Repeat("甲", 235)} {
		args["problem"] = s
		if next := repairResult(t, args, repairData()); next["questions"] != nil {
			t.Fatal(s, next)
		}
	}
	args["problem"] = "返修：改固定全景"
	args["locked"] = "crew-camera"
	if next := repairResult(t, args, repairData()); next["questions"] != nil {
		t.Fatal(next)
	}
	args["locked"] = "必须保留跟拍"
	if next := repairResult(t, args, repairData()); next["action"] != "clarify" || next["questions"] != nil {
		t.Fatal(next)
	}
	args["problem"] = "按创作者明确的改片要求返修，如何保留未涉及的约束？"
	if next := repairResult(t, args, repairData()); next != nil {
		t.Fatal("rule lookup is not a commission")
	}
}

func TestDirectorRepairLateRehearsal(t *testing.T) {
	for _, tc := range []struct{ key, want string }{{"current", ""}, {"revision", "expected_revision_id"}, {"change", "composition"}, {"keep", "B1"}} {
		t.Run(tc.key, func(t *testing.T) {
			args, pre, data := rehearsalSample()
			planned := pre["shot"].(map[string]any)
			planned["composition"] = "原机位只提亮雨丝。"
			planned["beats"].([]any)[0].(map[string]any)["action"] = "他皱眉接绳后灯亮。"
			raw, _ := json.Marshal(planned)
			var draft map[string]any
			if err := json.Unmarshal(raw, &draft); err != nil {
				t.Fatal(err)
			}
			switch tc.key {
			case "revision":
				pre["expected_revision_id"] = "newer"
			case "change":
				draft["composition"] = "整场提亮。"
			case "keep":
				draft["beats"].([]any)[0].(map[string]any)["action"] = "灯先亮，他皱眉接绳。"
			}
			data["shot"] = draft
			beats := draft["beats"].([]any)
			data["prompt_preview"] = strings.Join([]string{textOf(draft, "composition"), textOf(draft, "movement"), textOf(beats[0].(map[string]any), "action"), textOf(beats[1].(map[string]any), "action")}, " ")
			req := maps.Clone(draft)
			req["decisions"] = args["shot"].(map[string]any)["decisions"]
			args["shot"] = req
			reply := ReviewRehearsal(args, pre, map[string]any{"structuredContent": data, "content": []any{map[string]any{"type": "text", "text": "{}"}}}).(map[string]any)
			got := reply["structuredContent"].(map[string]any)
			status := got["director_review"].(map[string]any)
			if status["preview_matches_text"] != true || status["shot_matches_request"] != true || textOf(status, "mismatch") != tc.want || (got["rehearsal_receipt"] != nil) != (tc.want == "") {
				t.Fatal(status)
			}
		})
	}
}
