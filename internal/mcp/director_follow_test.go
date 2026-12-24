package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestDirectorFollowProjectStages(t *testing.T) {
	// Novel suffixes deliberately have no corresponding Studio method table.
	for _, tc := range []struct{ role, stage string }{
		{"crew-story", "story"}, {"crew-storyboard", "board"}, {"crew-character", "frame"},
		{"crew-sound", "board"}, {"crew-shot", "shoot"}, {"crew-editing", "review"},
	} {
		t.Run(tc.role, func(t *testing.T) {
			id := strings.Replace(tc.role, "-", ".", 1) + ".new_action"
			task := planTask(tc.role, tc.stage, id)
			routine := map[string]any{"role": "crew-shot", "stage": "shoot", "routine": true, "method_id": "crew.shot.reach"}
			original := "不改机位，这里该怎么处理？"
			for _, tasks := range [][]any{{task, routine}, {routine, task}, {task, task}} {
				r := directorPlan(original, "服装已定", tasks)
				q := planQuestions(t, r, 1)[0]
				if r["locked"] != "服装已定；不改机位" || q["problem"] != original || q["method_id"] != id || q["role"] != tc.role || q["stage"] != tc.stage || q["action"] != "read" || (q["review_only"] == true) != (tc.stage == "review") || q["ref"] != nil {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestDirectorFollowDoesNotPromoteAmbiguity(t *testing.T) {
	a, b := planTask("crew-story", "story", "crew.story.one"), planTask("crew-character", "frame", "crew.character.two")
	for _, row := range [][]any{
		{a, b}, {b, a}, {a, planTask("crew-story", "story", "crew.story.other")},
		{planTask("crew-story", "board", "crew.story.one")}, {planTask("crew-story", nil, "crew.story.one")},
		{planTask("crew-story", "story", "crew.storyboard.one")}, {planTask("crew-story", "story", "")},
		{planTask("crew-story", "story", "crew.story../file")}, {map[string]any{"role": "crew-story", "stage": "story", "method_id": "crew.story.one", "routine": true}},
		{planTask("crew-storyboard", "review", "crew.storyboard.any")},
		{planTask("crew-happywanmotion", "board", "crew.happywanmotion.any")},
		{planTask("crew-magimotion", "board", "crew.magimotion.any")},
		{nil, a}, {map[string]any{}, a}, {planTask("crew-camera", "frame", "crew.camera.one")},
	} {
		if n := directorPlan("这里该补什么依据？", "", row); n["questions"] != nil {
			t.Fatal(row, n)
		}
	}
	for _, lock := range []string{"剧情已锁", "crew-story", "crew.story.one", "仅供试验", "待审批", "已处理", "待确认"} {
		if n := directorPlan("这里该补什么依据？", lock, []any{a}); n["questions"] != nil {
			t.Fatal(n)
		}
	}
}

func TestDirectorFollowKeepsApprovalAndScope(t *testing.T) {
	sound := planTask("crew-sound", "board", "crew.sound.source")
	for _, msg := range []string{"只想看播放链接。", "画外声不变，原样续拍。", "本次不要派单，先听见脚步再回头。", "只抄台词“画外声”。", "指定试验材料。", "这项未过审。", "请拒用画外声。", "列出测试答案。", "画外声已锁，能改变声音位置吗？", "一段先处理。另一段也要处理。"} {
		if n := directorPlan(msg, "", []any{sound}); n["questions"] != nil {
			t.Fatal(msg, n)
		}
	}
	lab := directorPlan("她在实验室里先听见响动，声源在哪边？", "", []any{sound})
	if q := planQuestions(t, lab, 1)[0]; q["role"] != "crew-sound" {
		t.Fatal(q)
	}
	special := directorPlan("只做三维世界重建。", "", []any{sound})
	if q := planQuestions(t, special, 1)[0]; q["action"] != "special" || q["method_id"] != nil {
		t.Fatal(q)
	}
	prep := directorPlan("从剧本做一部完整短片。", "", []any{sound})
	if prep["action"] != "prepare" || planQuestions(t, prep, 1)[0]["role"] != "director-film" {
		t.Fatal(prep)
	}
	mixed := directorPlan("起初站着，听到呼唤后才转身。", "", []any{sound})
	for _, q := range planQuestions(t, mixed, 3) {
		if q["action"] != "plan" || q["method_id"] != nil {
			t.Fatal(q)
		}
	}
	desk := directorPlan("听见之后才抬眼", "", []any{sound, planTask("crew-acting", "board", "crew.acting.listening")})
	if q := planQuestions(t, desk, 1)[0]; q["role"] != "crew-acting" {
		t.Fatal(q)
	}
	if d := directorPlan("代理素材回套后和原片不同步。", "", []any{planTask("crew-editing", "review", "crew.editing.hold")}); d["action"] != "clarify" {
		t.Fatal(d)
	}
}

func TestDirectorFollowOnlyLiteOpenPlan(t *testing.T) {
	raw := json.RawMessage(`{"structuredContent":{"version":"v1","director":"director-film","tasks":[{"role":"crew-editing","stage":"review","method_id":"crew.editing.new_action"}]},"content":[{"type":"text","text":"{}"}]}`)
	args := map[string]any{"stage": "plan", "problem": "应该把停顿留多久？"}
	out := AddDirectorGuide(args, raw).(map[string]any)
	data := out["structuredContent"].(map[string]any)
	q := planQuestions(t, data["director_next"].(map[string]any), 1)[0]
	if q["method_id"] != "crew.editing.new_action" || q["review_only"] != true || len(args) != 2 || data["version"] != "v1" {
		t.Fatal(data)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(out["content"].([]any)[0].(map[string]any)["text"].(string)), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded["tasks"].([]any)) != 1 || decoded["director_next"] == nil {
		t.Fatal(decoded)
	}
	for _, extra := range []map[string]any{{"role": "crew-editing", "stage": "plan"}, {"stage": "review"}, {"method_id": "crew.editing.new_action", "stage": "plan"}} {
		extra["problem"] = args["problem"]
		if !reflect.DeepEqual(AddDirectorGuide(extra, raw), raw) {
			t.Fatal(extra)
		}
	}
}

func TestDirectorFollowAdditionalStagesAndLocks(t *testing.T) {
	// Validate the role boundary without encoding a target method or a
	// natural-language route. Project owns the relationship to the entry.
	for _, tc := range []struct{ role, stage, locked string }{
		{"crew-screenwriting", "story", "剧本已锁"},
		{"crew-directing", "board", "机位已锁"},
		{"crew-storyboard", "frame", "首帧已锁"},
		{"crew-style", "frame", "色调已锁"},
		{"crew-props", "frame", "道具已锁"},
		{"crew-costume", "frame", "服装已锁"},
		{"crew-dialogue", "story", "重音已锁"},
		{"crew-choreography", "board", "动作已锁"},
	} {
		t.Run(tc.role, func(t *testing.T) {
			id := strings.Replace(tc.role, "-", ".", 1) + ".new_action"
			tasks := []any{planTask(tc.role, tc.stage, id)}
			const q = "这里该怎么处理？"
			r := directorPlan(q, "原词不改", tasks)
			item := planQuestions(t, r, 1)[0]
			if r["locked"] != "原词不改" || item["stage"] != tc.stage || item["role"] != tc.role || item["method_id"] != id || item["problem"] != q || item["action"] != "read" {
				t.Fatal(r)
			}
			if n := directorPlan(q, tc.locked, tasks); n["action"] != "clarify" || n["questions"] != nil {
				t.Fatal(n)
			}
		})
	}
}
