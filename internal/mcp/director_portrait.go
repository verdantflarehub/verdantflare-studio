package mcp

import (
	"regexp"
	"strings"
)

const portraitWorkflow = "先 project.production_read 查当前修订。出图前 project.skill_guide 以 stage=plan 分题传原话和 locked，每题不超过 240 字。先核定脸与起幅的独立依据。同一时刻的重试只是候选。每拍先问观众要看见什么，再按 director_next 取相关方法。专家比较两种走法，导演说明损失、采纳或弃用及退回条件。只把采用的可见变化落到唯一 Shot.yaml 的拍号和字段。逐项核对实际预检、首帧版本和成片。仅锁首帧时其余图只供核对。自然单镜不签发人物镜，普通生成不自动登记阶段。缺正式入口须报缺口，不降级投送。" + decisionTiming

var (
	handMove    = regexp.MustCompile("抬手|伸手|举手|手指|手掌|指尖|指腹|单手|手[^，。；,;]{0,6}(拢|擦|碰|别|抬|举|靠近|经过|到|划过|避开|绕开)")
	faceTarget  = regexp.MustCompile("眉|眼|脸|面颊|颧骨|耳后|五官|嘴唇")
	overlapRisk = regexp.MustCompile("不(能|要|许)?(遮|挡)|避免.{0,4}(遮|挡)|遮住|挡住|挡脸|看不清|同时看清|别挡|(手|指尖|指腹)[^，。；,;]{0,5}(避开|绕开|[在沿])[双两左右]?(眼|眉|脸|五官|面颊|鼻|唇)[鼻唇睛眉口的]{0,4}(外侧|之外|边缘)|[避绕]开[双两左右]?(眼|眉|脸|五官|面颊|鼻|唇)")
	gazeChange  = regexp.MustCompile("抬眼|转眼|视线|目光|眼神|凝视|对视|回望")
)

// A single visibility problem can require different decisions. Keep the user's
// words on the original plan. These are follow-up questions, not method IDs.
func portraitPlan(problem, locked string, pending []string, tasks []any) map[string]any {
	if len(pending) != 1 || followUnavailable.MatchString(problem+" "+locked) || followRefusal.MatchString(strings.NewReplacer("不要遮", "不遮", "不要挡", "不挡").Replace(problem)) || strings.ContainsAny(problem, "“”「」\"") {
		return nil
	}
	q := pending[0]
	if !handMove.MatchString(q) || !faceTarget.MatchString(q) || !overlapRisk.MatchString(q) {
		return nil
	}
	if strings.Contains(locked, "crew-camera") || strings.Contains(locked, "crew-acting") ||
		strings.Contains(locked, "摄影") || strings.Contains(locked, "表演") || strings.Contains(locked, "手位") {
		return map[string]any{"action": "clarify", "reason": "先核对已锁的机位或动作，只调整允许改变的一项。"}
	}
	questions := []map[string]any{}
	read := func(role, stage, ask, check string) {
		questions = append(questions, map[string]any{"action": "read", "role": role, "stage": stage, "problem": ask, "check": check})
	}
	timing := decisionTiming
	if approvedFrame.MatchString(locked) || approvedFrame.MatchString(problem) {
		timing = "保留已审起幅，意见不能计入首图。只检查既有构图能否容纳手势。"
	} else if !followScopes["crew-character"].lock.MatchString(locked) && !strings.Contains(locked, "crew-character") {
		read("crew-character", "frame", "怎样核对人物定脸与动作起幅的差异？", "先核已选人物版本和角度，不能用起幅自己证明身份。")
	}
	if gazeChange.MatchString(q) {
		read("crew-acting", "board", "抬眼或视线移开时，怎样让人看出目光落到哪里？", "说清先看哪里、何时移开、手落后看谁。")
	}
	read("crew-camera", "frame", "手可能挡住面部，怎么查遮挡物的轮廓，保住手势和表情？", "检查动作最大处的空隙，不能只看起幅。")
	next := map[string]any{"scope": "portrait", "locked": locked, "questions": questions, "timing": timing,
		"check": "用原问题核对同版回文。专家给出取舍，采纳写入 Shot.yaml 对应拍与字段，弃用记原因。仅首帧参与时其余画面不算模型输入。"}
	if !strings.Contains(locked, "craft-camera") && !strings.Contains(locked, "机位") && !strings.Contains(locked, "构图") {
		// A missing consultant on the first plan is not a consultation. Replan
		// the tradeoff once, then use only the role returned by Project.
		ask := "手势和表情同框有遮挡冲突，保持构图与改变机位如何取舍？"
		next["consult"] = map[string]any{"action": "plan", "stage": "plan", "problem": ask, "check": "仅在仍有冲突时复问，按返回岗位取文。无推荐则保留未决。"}
		for _, raw := range tasks {
			task, _ := raw.(map[string]any)
			if task["role"] == "craft-camera" && task["stage"] == "consult" && task["routine"] != true {
				next["consult"] = map[string]any{"action": "read", "stage": "consult", "role": "craft-camera", "problem": ask, "check": "比较手路、机位的代价，给出改选条件。取文不是独立审核。"}
				break
			}
		}
	}
	return next
}
