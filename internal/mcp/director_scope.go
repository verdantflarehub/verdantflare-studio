package mcp

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Scope is the requested deliverable, never a diagnosis or a method ID.
var (
	filmBrief     = regexp.MustCompile(`完整.{0,5}(短片|影片|电影|故事片)|多镜头.{0,4}(短片|故事)|分场剧本|短片前期|从(创意|剧本).{0,8}到成片|(拍|做|制作)一部.{0,9}(短片|影片|电影|故事片)`)
	oneShot       = regexp.MustCompile(`(只|仅)(做|改|练|排|排演|核对|看|修|试|处理|验证|拍).{0,6}(单镜|一镜|个镜头|一拍|这一镜)|不(做|拍|是).{0,4}完整`)
	approvedFrame = regexp.MustCompile(`(沿用|复用|锁定|固定|保留|已有|用原|已选).{0,5}(首图|首帧|起幅)|(首图|首帧|起幅).{0,6}(已锁|已选|已定|已审|不变|不改|别动|沿用|锁定|复用|保留|已生成)`)
	preserved     = regexp.MustCompile(`^(不是要|并非要|保留原|原样保留|原样复用|原样续拍|保持原|沿用原|复用原)`)
	copying       = regexp.MustCompile(`^(只|仅)(要|需|是|帮我)?(照抄|抄|复述|转写|翻译|转录|照录)`)
	// A distinct initial state followed by a contingent change. Keep the
	// condition intact when asking about the triggering event. No synonyms,
	// supplied roles or target methods enter these subqueries.
	arc = regexp.MustCompile(`^((?:起初|起先|最初|一开始|开头|刚开始|最开始|先是|开始时|原本)[^，,；;。！？]{2,})[，,；;。]\s*((?:等|直到|当|听|看|得知|发现|意识到|接到|收到)[^，,；;。！？]{1,}?(?:后才|之后才|以后才|才|之后再|后再))([^，,；;。！？]{2,})[。！？]?$`)
)

func preservedClause(s string) bool {
	return preserved.MatchString(s) || approvedFrame.MatchString(s) && !strings.ContainsAny(s, "，,；;。") && !strings.Contains(s, "只改")
}

func directorPlan(problem, locked string, tasks []any) map[string]any {
	problem = strings.TrimSpace(problem)
	if n := utf8.RuneCountInString(problem); n < 2 || n > 240 || deskStatus.MatchString(problem) || strings.HasPrefix(problem, "指定") || copying.MatchString(problem) {
		return nil
	}
	// Do not silently discard an amendment joined directly to a lock.
	if !strings.ContainsAny(problem, "，,；;") && (preserved.MatchString(problem) || deskReuse.MatchString(problem)) && strings.Contains(problem, "只改") {
		return map[string]any{"action": "clarify", "reason": "在已定条件和调整目标之间先明确边界。"}
	}
	pending, locked := deskParts(problem, locked)
	if utf8.RuneCountInString(locked) > 240 {
		return map[string]any{"action": "clarify", "reason": "分批确认锁定项，不截断。"}
	}
	if filmBrief.MatchString(strings.Join(pending, "。")) && !oneShot.MatchString(problem) {
		return map[string]any{
			"scope": "preparation", "action": "prepare", "locked": locked,
			"check":     "按已有材料先审分场剧本、人物关系、读本估时，再核备料、调度和有声草板。未核实不进入单镜或生成。",
			"questions": []map[string]any{{"action": "read", "stage": "story", "role": "director-film", "problem": "分场剧本怎样审稿，何时可以备料和排分镜？", "check": "核实回文包含本次流程判断，只有相似案例时保留缺口。"}},
		}
	}
	if advice := portraitPlan(problem, locked, pending, tasks); advice != nil {
		return advice
	}
	next := deskPlan(problem, locked, tasks, pending)
	if next != nil && next["action"] != nil {
		return next
	}
	frameLocked := approvedFrame.MatchString(locked) || approvedFrame.MatchString(problem)
	// The sentence can be preceded by a scope or a constraint. Never split
	// quoted lines, drop surrounding instructions or replan the whole prompt.
	if parts := arc.FindStringSubmatch(arcSubject(problem)); parts != nil && !strings.ContainsAny(problem, "“”「」\"") {
		for _, d := range directorDesks {
			if (d.role == "crew-acting" || d.cue.MatchString(parts[0])) && d.lockConflict(parts[0], locked) {
				return map[string]any{"action": "clarify", "reason": "变化涉及已锁内容，先明确可调整范围。"}
			}
		}
		next = map[string]any{"locked": locked, "questions": []map[string]any{
			{"part": "start", "action": "plan", "stage": "plan", "problem": parts[1]},
			{"part": "trigger", "action": "plan", "stage": "plan", "problem": parts[2] + parts[3]},
			{"part": "result", "action": "plan", "stage": "plan", "problem": parts[3], "condition": parts[2]},
		}, "check": "分题只查当版候选，再按完整因果核对。未覆盖的变化逐项保留，不将触发当成结果。"}
	}
	// Project may already have solved a single question outside the five
	// original desks. Never attach a whole-brief ID to a split question.
	if next == nil && len(pending) == 1 {
		next = followProjectCandidate(problem, pending[0], locked, tasks)
		if next != nil && next["action"] != nil {
			return next
		}
	}
	// Consult only on an explicit Project recommendation, without forcing a
	// technique or describing a read as a completed expert review.
	for _, raw := range tasks {
		task, _ := raw.(map[string]any)
		role, _ := task["role"].(string)
		if task["stage"] == "consult" && strings.HasPrefix(role, "craft-") && task["routine"] != true && !preserved.MatchString(problem) {
			if next == nil {
				next = map[string]any{"locked": locked}
			}
			next["consult"] = map[string]any{"stage": "consult", "role": role, "problem": problem, "check": "仅在仍有取舍时读一条。区分建议、弃用与独立会诊。"}
			break
		}
	}
	if next == nil {
		switch {
		case routineOnly(tasks):
			next = map[string]any{"action": "unresolved", "locked": locked, "unresolved": []string{problem}, "reason": "未取得对应创作判断，按未决交付物改问一次。不能据此记作采用。"}
		case frameLocked:
			next = map[string]any{"locked": locked}
		default:
			return nil
		}
	}
	if frameLocked {
		next["timing"] = "已有首图只核兼容，后取意见不能计入首图。若另做新图须在出图前取文。"
	} else {
		next["timing"] = "影响新首图须在出图前取文。只复核的意见留在后期。"
	}
	return next
}

// Strip a scope-only preface, never a story clause or a second request.
func arcSubject(problem string) string {
	i := strings.IndexAny(problem, "，,。；;")
	if i < 0 {
		return problem
	}
	head := strings.TrimSpace(problem[:i])
	if (oneShot.MatchString(head) && strings.HasSuffix(head, "镜头")) || (approvedFrame.MatchString(head) && preservedClause(head)) || deskLock.MatchString(head) {
		return strings.TrimLeft(problem[i:], " ,，；;。")
	}
	return problem
}

func routineOnly(tasks []any) bool {
	for _, r := range tasks {
		t, _ := r.(map[string]any)
		if t["routine"] != true {
			return false
		}
	}
	return true
}
