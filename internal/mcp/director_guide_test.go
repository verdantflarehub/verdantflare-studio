package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func planTask(role string, stage any, method string) any {
	return map[string]any{"role": role, "stage": stage, "method_id": method}
}

func planQuestions(t *testing.T, next map[string]any, n int) []map[string]any {
	t.Helper()
	qs, _ := next["questions"].([]map[string]any)
	if len(qs) != n {
		t.Fatalf("wanted %d questions: %v", n, next)
	}
	return qs
}

func TestDirectorDeliversOneQuestion(t *testing.T) {
	for _, tc := range []struct{ problem, role, stage string }{
		{"听完报站再抬眼，别让同伴先发现。", "crew-acting", "board"},
		{"演员转身时灯位不动，哪侧的脸变暗？", "crew-lighting", "frame"},
		{"两人扛箱能不能从通道过？尺寸按现场的。", "crew-set", "frame"},
		{"先按条次记下各版手位，别选片。", "crew-continuity", "review"},
		{"上个镜头尾帧用重了，剪点已定，时间线上能去掉重帧吗？", "crew-videoedit", "review"},
	} {
		t.Run(tc.role, func(t *testing.T) {
			tasks := []any{planTask("crew-shot", "shoot", "crew.shot.reach")}
			next := directorPlan(tc.problem, "构图不动", tasks)
			q := planQuestions(t, next, 1)[0]
			if q["role"] != tc.role || q["stage"] != tc.stage || q["action"] != "read" || q["method_id"] != nil || q["check"] == nil ||
				(q["review_only"] == true) != (tc.stage == "review") || q["problem"] != tc.problem || !strings.Contains(next["locked"].(string), "构图不动") {
				t.Fatal("probe lost the original clause, invented a method, or changed stage", next)
			}
			if tc.role == "crew-videoedit" && !strings.Contains(next["locked"].(string), "剪点已定") {
				t.Fatal(next)
			}
		})
	}
}

func TestDirectorSeparateReplan(t *testing.T) {
	tasks := []any{planTask("crew-acting", "board", "crew.acting.listening")}
	next := directorPlan("固定机位；听完才抬眼；亮面仍要有细节。", "服装不变", tasks)
	qs := planQuestions(t, next, 2)
	if next["locked"] != "服装不变；固定机位" || qs[0]["problem"] != "听完才抬眼" || qs[1]["problem"] != "亮面仍要有细节" {
		t.Fatal(next)
	}
	for _, q := range qs {
		if q["action"] != "plan" || q["stage"] != "plan" || q["method_id"] != nil || q["role"] != nil {
			t.Fatal("cross-question contamination", q)
		}
	}
	same := directorPlan("开头表情要轻；结尾她听见哨声再抬眼", "", tasks)
	for _, q := range planQuestions(t, same, 2) {
		if q["action"] != "plan" || q["method_id"] != nil {
			t.Fatal("reused a different beat", q)
		}
	}
}

func TestDirectorRefusalAndReuse(t *testing.T) {
	good := planTask("crew-acting", "board", "crew.acting.listening")
	for _, tasks := range [][]any{
		{planTask("crew-acting", "frame", "crew.acting.listening")},
		{planTask("crew-acting", "board", "crew.set.blind")},
		{planTask("crew-acting", "board", "")},
		{good, planTask("crew-acting", "board", "crew.acting.reply")},
	} {
		q := planQuestions(t, directorPlan("之前的表情要重来", "", tasks), 1)[0]
		if q["action"] != "clarify" || q["method_id"] != nil {
			t.Fatal(q)
		}
	}
	for _, tc := range []struct {
		problem, locked, want string
		tasks                 []any
	}{
		{"重拍表演", "表演已锁", "clarify", []any{good}},
		{"只做世界重建", "", "special", nil},
		{"核对空间布局", "", "clarify", []any{planTask("crew-set", nil, "crew.set.pose")}},
		{"别调灯，只查她听到铃声才抬眼", "", "read", []any{good}},
		{"她要不要抬眼？", "", "read", []any{good}},
		{"转头时哪侧脸会变暗？", "灯位不变", "read", nil},
	} {
		q := planQuestions(t, directorPlan(tc.problem, tc.locked, tc.tasks), 1)[0]
		if q["action"] != tc.want || (tc.want != "read" && q["method_id"] != nil) {
			t.Fatal(tc, q)
		}
	}
	if p := directorPlan("原样沿用，别改表演。", "", []any{good}); p["action"] != "reuse" || p["questions"] != nil {
		t.Fatal(p)
	}
	for _, q := range []string{"只看进度，不改表演。", "表演已经定了，只想知道这条片子的播放链接。", "指定其他试验，如何跟随目标？"} {
		if p := directorPlan(q, "", []any{good}); p != nil {
			t.Fatal("invented a creative task", p)
		}
	}
	if p := directorPlan("把亮面修一下", strings.Repeat("甲", 241), nil); p["action"] != "clarify" {
		t.Fatal("truncated locks", p)
	}
}

func TestDirectorPlanLiteProjection(t *testing.T) {
	raw := json.RawMessage(`{"isError":false,"structuredContent":{"version":"source","director":"director-film","count":9007199254740993,"tasks":[{"stage":"board","role":"crew-acting","method_id":"crew.acting.listening"},{"stage":"shoot","role":"crew-shot","method_id":"crew.shot.reach"}]},"content":[{"type":"text","text":"{}"},{"type":"text","text":"extra"}]}`)
	args := map[string]any{"problem": "听到名字后才抬眼", "stage": "plan"}
	out, ok := AddDirectorGuide(args, raw).(map[string]any)
	if !ok {
		t.Fatal("no plan")
	}
	data := out["structuredContent"].(map[string]any)
	q := planQuestions(t, data["director_next"].(map[string]any), 1)[0]
	if q["method_id"] != "crew.acting.listening" || q["ref"] != nil || len(data["tasks"].([]any)) != 2 || len(args) != 2 {
		t.Fatal(data)
	}
	content := out["content"].([]any)
	if len(content) != 2 || content[1].(map[string]any)["text"] != "extra" {
		t.Fatal(content)
	}
	encoded, _ := json.Marshal(data)
	if content[0].(map[string]any)["text"] != string(encoded) || !strings.Contains(string(encoded), "9007199254740993") {
		t.Fatal("text client lost structured data")
	}
	for _, other := range []json.RawMessage{nil, json.RawMessage("null"), json.RawMessage("{"), json.RawMessage(strings.Replace(string(raw), "director-film", "director-drama", 1)), json.RawMessage(strings.Replace(string(raw), "false", "true", 1))} {
		if !reflect.DeepEqual(AddDirectorGuide(args, other), other) {
			t.Fatal("out-of-scope rewrite")
		}
	}
	for _, a := range []map[string]any{{"stage": "board"}, {"stage": "plan", "role": "crew-acting"}, {"stage": "plan", "method_id": "crew.acting.reply"}} {
		if !reflect.DeepEqual(AddDirectorGuide(a, raw), raw) {
			t.Fatal("not an open plan")
		}
	}
}

func TestDirectorPreservesDependencies(t *testing.T) {
	// A later operation on the same deliverable is not a new commission.
	q := "导出分轨，再合成一次核对音量。"
	one := planQuestions(t, directorPlan(q, "", []any{planTask("crew-videoedit", "review", "crew.videoedit.stem")}), 1)[0]
	if one["problem"] != q || one["method_id"] != "crew.videoedit.stem" {
		t.Fatal(one)
	}
	// A candidate from a different deliverable must not supply the method ID.
	one = planQuestions(t, directorPlan("画面里的标签跟错了人。", "", []any{planTask("crew-lighting", "frame", "crew.lighting.isolate")}), 1)[0]
	if one["role"] != "crew-videoedit" || one["method_id"] != nil {
		t.Fatal(one)
	}
	// Two equally plausible methods must not be decided by order.
	a, b := planTask("crew-acting", "board", "crew.acting.reply"), planTask("crew-acting", "board", "crew.acting.listening")
	l, r := directorPlan("她的反应不够清楚", "", []any{a, b}), directorPlan("她的反应不够清楚", "", []any{b, a})
	if !reflect.DeepEqual(l, r) || planQuestions(t, l, 1)[0]["action"] != "clarify" {
		t.Fatal(l, r)
	}
}

func TestDirectorKeepsOtherWork(t *testing.T) {
	next := directorPlan("固定机位；听完抬眼；雨声提前进来。", "表情已锁", nil)
	q := planQuestions(t, next, 1)[0]
	if q["action"] != "plan" || !reflect.DeepEqual(next["unresolved"], []string{"雨声提前进来"}) {
		t.Fatal(next)
	}
	if planQuestions(t, directorPlan("这次抬眼提前", "抬眼时点已定", nil), 1)[0]["action"] != "clarify" {
		t.Fatal("overrode approved reaction timing")
	}
	if planQuestions(t, directorPlan("改一下表演的说话速度", "表情已锁", nil), 1)[0]["action"] != "read" {
		t.Fatal("froze unrelated delivery")
	}
	if directorPlan("表演不变，别调灯。", "", nil)["action"] != "reuse" {
		t.Fatal("created work from two locks")
	}
}

func TestDirectorDiscoveryExplainsLimits(t *testing.T) {
	for _, word := range []string{"原话", "locked", "director_next", "例行检查", "无 ref", "ref、field、reason", "used", "prompt_preview", "只核对"} {
		if !strings.Contains(rehearsalWorkflow, word) {
			t.Fatal("missing adoption boundary", word)
		}
	}
}
