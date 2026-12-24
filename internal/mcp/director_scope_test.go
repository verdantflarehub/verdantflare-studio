package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestDirectorScopeDiscovery(t *testing.T) {
	tools := []ToolDefinition{{Name: "project.production_read"}, {Name: "project.skill_guide"}, {Name: "project.production_apply"}}
	for name, want := range map[string]string{"导演派单": directorWorkflow, "完整短片": directorWorkflow, "短片前期": directorWorkflow, "镜头排演": rehearsalWorkflow, "自然单镜": ""} {
		for n := 1; n <= 3; n++ {
			res, err := Discover(tools[:n], map[string]any{"query": name})
			if err != nil {
				t.Fatal(err)
			}
			d := res.(map[string]any)["structuredContent"].(map[string]any)
			got, _ := d["workflow"].(string)
			if n < 3 && got != "" || n == 3 && got != want {
				t.Fatal(name, n, got)
			}
		}
	}
	if !strings.Contains(directorWorkflow, "分场剧本") || strings.Contains(directorWorkflow, "duration_seconds") || !strings.Contains(natureWorkflow, "出图前取文") {
		t.Fatal("incorrect stage or timing")
	}
}

func TestDirectorScopeAndTiming(t *testing.T) {
	task := planTask("crew-acting", "board", "crew.acting.listening")
	routine := map[string]any{"role": "crew-shot", "routine": true}
	work := directorPlan("做一部完整短片，从剧本开始。", "关系已定", []any{routine})
	q := planQuestions(t, work, 1)[0]
	if work["action"] != "prepare" || work["locked"] != "关系已定" || q["stage"] != "story" || q["role"] != "director-film" || q["method_id"] != nil {
		t.Fatal(work)
	}
	if n := directorPlan("做一部短片，台词是“我留下”。", "", nil); n["action"] != "prepare" {
		t.Fatal(n)
	}
	if n := directorPlan("保留原表演只改灯光。", "", nil); n["action"] != "clarify" {
		t.Fatal(n)
	}
	for _, ask := range []string{"完整短片里只改一个镜头，听到哨声后才抬眼。", "首图已经锁定，只改听到决定后的反应。"} {
		p := directorPlan(ask, "沿用首帧", []any{task})
		if !strings.Contains(p["timing"].(string), "不能计入首图") || planQuestions(t, p, 1)[0]["stage"] != "board" {
			t.Fatal(p)
		}
	}
	for _, ask := range []string{"首图和镜头稿原样沿用，原样续拍。", "保留原表演，别动眼神。", "照原稿，不改动作。"} {
		if p := directorPlan(ask, "", []any{task}); p["action"] != "reuse" || p["questions"] != nil {
			t.Fatal(p)
		}
	}
	if p := directorPlan("保留原表演，只改灯光。", "", []any{task}); planQuestions(t, p, 1)[0]["role"] != "crew-lighting" {
		t.Fatal(p)
	}
	if p := directorPlan("这里差点意思", "", []any{routine}); p["action"] != "unresolved" {
		t.Fatal(p)
	}
}

func TestDirectorCompositePreservesCause(t *testing.T) {
	task := planTask("crew-acting", "board", "crew.acting.listening")
	for _, tc := range []struct{ prefix, start, cause, result string }{
		{"", "起初要更气馁", "听到留下后才", "惊喜"},
		{"只练一个镜头。", "一开始她想放弃", "听清名字后才", "敢笑"},
		{"首图已定，", "最初留在雨中", "看到灯灭之后才", "回家"},
	} {
		s := tc.prefix + tc.start + "，" + tc.cause + tc.result + "。"
		p := directorPlan(s, "", []any{task})
		qs := planQuestions(t, p, 3)
		for i, q := range qs {
			if q["problem"] != []string{tc.start, tc.cause + tc.result, tc.result}[i] || q["stage"] != "plan" || q["role"] != nil || q["method_id"] != nil {
				t.Fatal(q)
			}
		}
		if qs[2]["condition"] != tc.cause || p["consult"] != nil {
			t.Fatal(p)
		}
		if strings.HasPrefix(s, "首图") && (p["locked"] != "首图已定" || !strings.Contains(p["timing"].(string), "不能计入首图")) {
			t.Fatal(p)
		}
	}
	for _, s := range []string{"只抄台词“起初要更气馁，听到留下后才惊喜。”", "只想找回播放链接。"} {
		if n := directorPlan(s, "", []any{task}); n != nil {
			t.Fatal(n)
		}
	}
	if n := directorPlan("起初她气馁，等宣布之后才放松。", "表演已定", []any{task}); n["action"] != "clarify" {
		t.Fatal(n)
	}
}

func TestDirectorConsultRequiresRecommendation(t *testing.T) {
	for _, tc := range []struct {
		role, stage string
		ok          bool
	}{{"craft-acting", "consult", true}, {"crew-acting", "consult", false}, {"craft-acting", "board", false}} {
		p := directorPlan("听到结果才抬眼，如何取舍？", "", []any{planTask(tc.role, tc.stage, "")})
		if (p["consult"] != nil) != tc.ok {
			t.Fatal(tc, p)
		}
	}
}

func TestDirectorStoryEvidence(t *testing.T) {
	for _, txt := range []string{"scene-examples.md", "01.film-direction.entrypoint.md"} {
		args := map[string]any{"stage": "story", "role": "director-film"}
		d := map[string]any{"role": "director-film", "matched": true, "method": map[string]any{"source": "director-film/references/" + txt}}
		in := map[string]any{"structuredContent": d, "content": []any{map[string]any{"type": "text", "text": "{}"}}}
		out := AddDirectorGuide(args, in).(map[string]any)["structuredContent"].(map[string]any)
		if (out["director_check"] != nil) != (txt == "scene-examples.md") || d["director_check"] != nil {
			t.Fatal(out)
		}
	}
}

func TestDirectorRehearsalCheck(t *testing.T) {
	raw := json.RawMessage(`{"structuredContent":{"phase":"rehearsal","shot":{"schema_version":"vf.shot.nature/1","shot_id":"A","movement":"固定","composition":"近景","beats":[{"id":"B1","start":0,"end":144,"action":"停笔"}]},"used":[{"role":"crew-shot","field":"beats","beat_id":"B1"},{"role":"crew-acting","field":"intent"}],"prompt_preview":"近景 固定 停笔"},"content":[{"type":"text","text":"{}"}]}`)
	var received map[string]any
	if err := json.Unmarshal(raw, &received); err != nil {
		t.Fatal(err)
	}
	d := received["structuredContent"].(map[string]any)
	req := d["shot"].(map[string]any)
	req["decisions"] = d["used"]
	args := map[string]any{"action": "rehearse", "shot": req}
	for _, tc := range []struct {
		old, new           string
		shot, preview, pos bool
	}{
		{"", "", true, true, true}, {"固定 停笔", "固定 低头", true, false, true}, {`"action":"停笔"`, `"action":"低头"`, false, false, true}, {`"beat_id":"B1"`, `"beat_id":"B2"`, true, true, false},
	} {
		test := json.RawMessage(strings.Replace(string(raw), tc.old, tc.new, 1))
		resp := AddRehearsalCheck(args, test).(map[string]any)
		c := resp["structuredContent"].(map[string]any)["director_review"].(map[string]any)
		if c["scope"] != "text_only" || c["preview_matches_text"] != tc.preview || c["shot_matches_request"] != tc.shot || c["positions_match_request"] != tc.pos || c["approved"] != nil {
			t.Fatal(tc, c)
		}
		if tc.pos && !reflect.DeepEqual(c["check_used_indices"], []int{1}) {
			t.Fatal(c)
		}
	}
	for _, bad := range []json.RawMessage{nil, json.RawMessage("{"), json.RawMessage(strings.Replace(string(raw), "rehearsal", "preview", 1)), json.RawMessage(`{"isError":true,"structuredContent":{}` + `}`)} {
		if !reflect.DeepEqual(AddRehearsalCheck(args, bad), bad) {
			t.Fatal("modified unrelated response")
		}
	}
	if r := AddRehearsalCheck(args, json.RawMessage(strings.Replace(string(raw), "crew-acting", "crew-shot", 1))).(map[string]any); r["structuredContent"].(map[string]any)["director_review"].(map[string]any)["execution_role_only"] != true {
		t.Fatal("only single-shot usage was not marked")
	}
	args["action"] = "draft"
	if !reflect.DeepEqual(AddRehearsalCheck(args, raw), raw) {
		t.Fatal("changed formal workflow")
	}
}
