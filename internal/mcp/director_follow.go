package mcp

import (
	"regexp"
	"slices"
	"strings"
)

// These are the permitted follow-up stages and lock scopes, not a routing
// index. They never propose a role or a method absent from this Project plan.
type followScope struct {
	stages []string
	lock   *regexp.Regexp
}

func readingScope(lock string, stages ...string) followScope {
	return followScope{stages, regexp.MustCompile(lock)}
}

var followScopes = map[string]followScope{
	"crew-story":         readingScope("故事|剧情|剧本|动机|因果", "story"),
	"crew-screenwriting": readingScope("剧本|编剧|场次|剧作|情节|剧本改写", "story"),
	"crew-dialogue":      readingScope("读法|读音|发音|念法|重音|语气|台词指导|对白表演", "story"),
	"crew-directing":     readingScope("调度|机位|角度|覆盖|补拍|镜头方案", "board"),
	"crew-storyboard":    readingScope("分镜|揭示|揭晓|信息顺序|关键帧|首图|首帧", "board", "frame"),
	"crew-character":     readingScope("角色|人物造型|定脸|脸型|身份", "frame"),
	"crew-style":         readingScope("风格|基调|色调|主色|配色|色彩|颗粒", "frame"),
	"crew-props":         readingScope("道具|持有|交接|余量|液位", "frame"),
	"crew-costume":       readingScope("服装|衣着|衣袖|造型|衣物|服饰", "frame"),
	"crew-choreography":  readingScope("编舞|舞步|舞蹈|队形|动作|节拍", "board"),
	"crew-sound":         readingScope("声音|声场|声源|画外声|音效", "board"),
	"crew-shot":          readingScope("单镜|镜头稿|首图|首帧|起势|动作", "shoot"),
	"crew-editing":       readingScope("剪辑|剪点|切点|时间线|成片", "review"),
}

var (
	followUnavailable = regexp.MustCompile(`((仅|只|供|用于|指定|做个|做次|一次)(作|做|供|是|用于)?(试验|实验)|(试验|实验)(稿|版|用|任务|阶段|材料|限定|[，,。；;]|$)|测试题|测试答案|答案库|试题|不派单|不要派单|无需派单|未过审|未批准|未授权|待审批|待审核|待确认|尚未确认|等确认|先不执行|已(经)?(解决|处理|修好)|无需再改|不再处理|按原稿|原样沿用|原样续拍|只抄|只复述|只翻译|专项交付)`)
	followRefusal     = regexp.MustCompile(`(^|[，,；;。！？])\s*(请|本次|这次)?(不用|不要|拒用|排除|不必|禁止|无需|不许|别再|不再|不改|别改|不做|不需要|不是要|并非要)`)
	mediaRelink       = regexp.MustCompile(`(代理素材|代理文件|代理剪辑|低清|离线副本|代理片).{0,36}(替换|重连|换回|回套|原片|原档|母版)|(换回|重连|回套|替换).{0,12}(原片|源片|源素材|原档|母版)`)
	followMethod      = regexp.MustCompile(`^crew\.[a-z0-9_-]+\.[a-z0-9_-]+$`)
)

// Only annotate an open, single-question plan. The client still has to read
// the candidate using the same revision and validate what Project returns.
func followProjectCandidate(problem, question, locked string, tasks []any) map[string]any {
	if followUnavailable.MatchString(problem) || followRefusal.MatchString(question) || followUnavailable.MatchString(locked) || deskReuse.MatchString(problem) {
		return nil
	}
	var role, stage, id string
	var conflict, inScope bool
	for _, raw := range tasks {
		task, ok := raw.(map[string]any)
		if !ok {
			return nil
		}
		r, _ := task["role"].(string)
		s, _ := task["stage"].(string)
		m, _ := task["method_id"].(string)
		routine, valid := task["routine"].(bool)
		if r == "" || (!valid && task["routine"] != nil) {
			return nil
		}
		if routine || (s == "consult" && strings.HasPrefix(r, "craft-")) {
			continue
		}
		_, eligible := followScopes[r]
		inScope = inScope || eligible
		if role != "" && (r != role || s != stage || m != id) {
			conflict = true
		}
		role, stage, id = r, s, m
	}
	if !inScope {
		return nil
	}
	if conflict {
		return map[string]any{"action": "clarify", "reason": "有多个不同的候选，先分清本次交付，再逐项取文。"}
	}
	scope := followScopes[role]
	if !slices.Contains(scope.stages, stage) || !followMethod.MatchString(id) || !strings.HasPrefix(id, strings.Replace(role, "-", ".", 1)+".") {
		return map[string]any{"action": "clarify", "reason": "候选岗位、阶段或编号不符，先核对交付。"}
	}
	// Reconforming proxy media is a timeline operation, not a decision
	// about narrative timing. Do not substitute a different method here.
	if role == "crew-editing" && mediaRelink.MatchString(question) {
		return map[string]any{"action": "clarify", "reason": "先核对素材重连和时间线，确认是否还涉及剪点取舍。"}
	}
	if strings.Contains(locked, role) || strings.Contains(locked, id) || scope.lock.MatchString(locked) {
		return map[string]any{"action": "clarify", "reason": "先核实已锁的范围，不能凭候选改变已审决定。"}
	}
	item := map[string]any{"action": "read", "problem": problem, "role": role, "stage": stage, "method_id": id,
		"check": "只取这道题。核实入口、适用情形与原话一致，未取得同版引用不计采用。"}
	if stage == "review" {
		item["review_only"] = true
	}
	return map[string]any{"locked": locked, "questions": []map[string]any{item}}
}
