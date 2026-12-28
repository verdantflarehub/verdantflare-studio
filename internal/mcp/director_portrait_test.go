package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDirectorPortraitLookup(t *testing.T) {
	tools := []ToolDefinition{{Name: "project.production_read"}, {Name: "project.skill_guide"}, {Name: "project.production_apply"}, {Name: "video.production_shoot"}}
	for n := 1; n <= len(tools); n++ {
		out, err := Discover(tools[:n], map[string]any{"query": "人物单镜"})
		if err != nil {
			t.Fatal(err)
		}
		data := out.(map[string]any)["structuredContent"].(map[string]any)
		if (data["workflow"] == portraitWorkflow) != (n >= 3) || strings.Contains(portraitText(data["tools"]), "video.production_shoot") {
			t.Fatal(data)
		}
	}
	problem := "一镜里如何让抬眼、别发和极淡的笑有先后，避免同时发生，手要从画面右侧到耳后，不挡眼鼻唇。"
	raw := json.RawMessage(`{"structuredContent":{"version":"v1","director":"director-film","tasks":[{"role":"crew-shot","stage":"shoot","method_id":"crew.shot.reach"}]},"content":[{"type":"text","text":"{}"}]}`)
	out := AddDirectorGuide(map[string]any{"stage": "plan", "problem": problem}, raw).(map[string]any)
	data := out["structuredContent"].(map[string]any)
	advice := data["director_next"].(map[string]any)
	qs := planQuestions(t, advice, 3)
	for i, role := range []string{"crew-character", "crew-acting", "crew-camera"} {
		if qs[i]["role"] != role || qs[i]["method_id"] != nil {
			t.Fatal(qs)
		}
	}
	if advice["consult"].(map[string]any)["action"] != "plan" || data["version"] != "v1" {
		t.Fatal(advice)
	}
	other := "她抬手擦去眉边的雨水，不要遮住眼睛。"
	p := directorPlan(other, "首图已定", []any{planTask("craft-camera", "consult", "")})
	if planQuestions(t, p, 1)[0]["role"] != "crew-camera" || p["consult"].(map[string]any)["role"] != "craft-camera" ||
		!strings.Contains(p["timing"].(string), "不能计入首图") {
		t.Fatal(p)
	}
	if n := directorPlan(other, "表演已定", nil); n["action"] != "clarify" {
		t.Fatal(n)
	}
	// The approved path can describe clearance positively without saying "不挡".
	for _, s := range []string{"指尖沿颧骨把发丝拢到耳后，手始终在眼鼻唇外侧，视线回到镜头。", "抬手时指腹避开双眼，怎样同时交代表情？"} {
		if n := directorPlan(s, "", nil); n["scope"] != "portrait" {
			t.Fatal(s, n)
		}
	}
	for _, s := range []string{"不要抬手挡住眼睛，只调灯光", "只查上次手挡脸的播放链接", "手指触碰书页，眼神看向窗外。", "手指沿杯子外侧滑落，眼神看向门边。", "手指挡住眼睛的实验稿待审批", "一部完整短片，手指不能挡住眼睛。", "只抄台词“她抬手不能挡住眼睛”。"} {
		if n := directorPlan(s, "", nil); n["scope"] == "portrait" {
			t.Fatal(s, n)
		}
	}
}
func portraitText(v any) string { b, _ := json.Marshal(v); return string(b) }
