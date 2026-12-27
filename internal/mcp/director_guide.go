package mcp

import (
	"maps"
	"regexp"
	"strings"
	"unicode/utf8"
)

// These are deliverables, not a second method index. Project alone supplies
// candidate IDs, entry text, applicability and revision-bound references.
type directorDesk struct {
	role, stage, check string
	cue, freeze        *regexp.Regexp
}

var directorDesks = []directorDesk{
	{"crew-acting", "board", "核对人物所知、触发和可见反应，改动指到具体一拍。", regexp.MustCompile("表演|表情|抬眼|眼神|嘴唇|神情|演员的反应|听[到见].{0,16}反应"), regexp.MustCompile("表演")},
	{"crew-lighting", "frame", "核对光源、受光面和要保住的细节，区分固定光源与人物转动。", regexp.MustCompile("光影|受光|调灯|灯光|曝光|过曝|亮面|光向|变暗|暗处|阴影|亮部"), regexp.MustCompile("调灯|光影方案")},
	{"crew-set", "frame", "分清空间尺寸与反面缺失区域，未有依据不补造实景。", regexp.MustCompile("实景|尺寸|净宽|通道|墙面|一面墙|空间布局|门洞|场景搭建"), regexp.MustCompile("场景布局")},
	{"crew-continuity", "review", "区分逐条记录与相邻镜断点，凭条次或原帧复核。", regexp.MustCompile("场记|条次|接不上|动作重复|对不上的|连续性|穿帮|手位"), regexp.MustCompile("场记")},
	{"crew-videoedit", "review", "核对片源、时间线和已定剪点，不把后期操作写进画面。", regexp.MustCompile("时间线|重帧|字幕标记|标注|标签|剪辑工程|贴片|重连素材"), regexp.MustCompile("时间线")},
}

var (
	deskBoundary = regexp.MustCompile(`[；;。\n]+|另外[，,]?|同时还要|[，,]再请`)
	deskLock     = regexp.MustCompile(`^(先)?(别改|不要改|不改|不用改|别调|不要调|别动|保持原|保留原|不要选|别选|不许改|不用重|不要重|不要做|不做|无需改|不要动|不需要改|别做|不调整|不要再|无需再|不需要再|不用再)|^(固定机位|固定镜头)$|(已定|已锁|不动|不改|不变|别动|已确认|锁定)$`)
	deskSpecial  = regexp.MustCompile("世界重建|重建.{0,4}世界|AAA.{0,5}世界")
	deskReuse    = regexp.MustCompile(`^(原样沿用|原稿不变|原封不动|不改原稿|照原稿|仅重试|只重试)`)
	deskStatus   = regexp.MustCompile(`只(查|看|找回|要|想).{0,24}(进度|播放链接|观看链接|播放地址)|只找回`)
)

// AddDirectorGuide annotates an authorized lite plan or director read. It cannot
// call a tool, issue a ref, approve a shot, or modify the original suggestions.
func AddDirectorGuide(args map[string]any, result any) any {
	isPrepRead := args["stage"] == "story" && args["role"] == "director-film"
	isReview := args["stage"] == "review" && args["role"] == "director-film" && args["method_id"] == nil
	if !isReview && !isPrepRead && (args["stage"] != "plan" || args["role"] != nil || args["method_id"] != nil) {
		return result
	}
	reply := liteReply(result, true)
	data, _ := reply["structuredContent"].(map[string]any)
	if isReview {
		if next := repairReview(args, data); next != nil {
			return directorAdvice(reply, data, "director_next", next, result)
		}
		return result
	}
	if isPrepRead {
		method, _ := data["method"].(map[string]any)
		source, _ := method["source"].(string)
		if data["role"] == "director-film" && data["matched"] == true && strings.HasSuffix(source, "/scene-examples.md") {
			return directorAdvice(reply, data, "director_check", "只取到场景例证，不能代替审稿和备料依据。未覆盖的流程留作缺口。", result)
		}
		return result
	}
	tasks, ok := data["tasks"].([]any)
	version, _ := data["version"].(string)
	if !ok || version == "" || data["director"] != "director-film" || reply["isError"] == true || data["director_next"] != nil {
		return result
	}
	problem, _ := args["problem"].(string)
	locked, _ := args["locked"].(string)
	if next := repairRead(problem, locked); next != nil {
		return directorAdvice(reply, data, "director_next", next, result)
	}
	next := directorPlan(problem, locked, tasks)
	if next == nil {
		return result
	}
	return directorAdvice(reply, data, "director_next", next, result)
}

func directorAdvice(reply, data map[string]any, key string, hint, original any) any {
	if data == nil || reply["isError"] == true || data[key] != nil {
		return original
	}
	out := maps.Clone(data)
	out[key] = hint
	copyReply := maps.Clone(reply)
	if !setLiteContent(copyReply, out) {
		return original
	}
	return copyReply
}

func deskParts(problem, locked string) ([]string, string) {
	// Remove only standalone constraints. A negative quality target such as
	// “别让嘴唇绷得那么紧” remains part of the question.
	var pending []string
	for _, section := range deskBoundary.Split(problem, -1) {
		var parts []string
		for _, chunk := range strings.FieldsFunc(section, func(c rune) bool { return c == '，' || c == ',' }) {
			s := strings.TrimSpace(chunk)
			if s == "" {
				continue
			}
			if deskLock.MatchString(s) || deskReuse.MatchString(s) || preservedClause(s) {
				if !strings.Contains(locked, s) {
					locked = strings.Trim(locked+"；"+s, "；")
				}
				continue
			}
			parts = append(parts, s)
		}
		if len(parts) > 0 {
			pending = append(pending, strings.Join(parts, "，"))
		}
	}
	return pending, locked
}

func deskPlan(problem, locked string, tasks []any, pending []string) map[string]any {
	if len(pending) == 0 {
		for _, desk := range directorDesks {
			if desk.cue.MatchString(locked) || deskReuse.MatchString(strings.TrimSpace(problem)) || approvedFrame.MatchString(locked) {
				return map[string]any{"action": "reuse", "reason": "只有限制条件，沿用原稿。"}
			}
		}
		return nil
	}
	var questions []map[string]any
	var unresolved []string
	for _, q := range pending {
		if deskSpecial.MatchString(q) {
			questions = append(questions, map[string]any{"action": "special", "problem": q, "reason": "先确认专项交件，不套用普通场景入口。"})
			continue
		}
		var candidates []any
		if len(pending) == 1 {
			candidates = tasks
		}
		desk := deskFor(q, candidates)
		if desk == nil {
			unresolved = append(unresolved, q)
			continue
		}
		item := map[string]any{"action": "read", "problem": q, "stage": desk.stage, "role": desk.role, "check": desk.check}
		switch {
		case utf8.RuneCountInString(q) < 2 || desk.lockConflict(q, locked):
			item = map[string]any{"action": "clarify", "problem": q, "reason": "先区分同岗已锁的内容和仍可改的部分。"}
		case len(pending) > 1:
			// A method suggested for the combined prompt may belong to a
			// different clause, including one handled by the very same role.
			item = map[string]any{"action": "plan", "stage": "plan", "problem": q}
		default:
			// Preserve context in a one-question lookup, even when the
			// locked part is also supplied separately to Project.
			item["problem"] = problem
			if preservedClause(problem) {
				item["problem"] = q
			}
			if desk.stage == "review" {
				item["review_only"] = true
			}
			if method, conflict := deskCandidate(*desk, tasks); conflict {
				item = map[string]any{"action": "clarify", "problem": q, "reason": "候选冲突或阶段不符，先确认交付物。"}
			} else if method != "" {
				item["method_id"] = method
			}
		}
		questions = append(questions, item)
	}
	if len(questions) == 0 {
		return nil
	}
	if len(questions) > 5 {
		return map[string]any{"action": "clarify", "reason": "分批确认问题和锁定项，不截断。"}
	}
	out := map[string]any{"locked": locked, "questions": questions}
	if len(unresolved) > 0 {
		out["unresolved"] = unresolved
	}
	return out
}

// A fixed expression need not freeze the voice. A fixed cut does not
// prohibit cleanup. Escalate an explicit scope collision, not the whole desk.
func (d directorDesk) lockConflict(q, locked string) bool {
	if d.freeze.MatchString(locked) {
		return true
	}
	for _, term := range d.cue.FindAllString(locked, -1) {
		if strings.Contains(q, term) {
			return true
		}
	}
	return false
}

// Prefer an unambiguous Project proposal even when the client used unfamiliar
// words. For mixed plans use only explicit deliverable cues, never task order.
func deskFor(q string, tasks []any) *directorDesk {
	var explicit, proposed *directorDesk
	count, proposals := 0, 0
	for i := range directorDesks {
		d := &directorDesks[i]
		if d.cue.MatchString(q) {
			explicit = d
			count++
		}
		for _, raw := range tasks {
			t, _ := raw.(map[string]any)
			if t["role"] == d.role {
				proposed = d
				proposals++
				break
			}
		}
	}
	if count == 1 {
		return explicit
	}
	if proposals == 1 && (count == 0 || proposed.cue.MatchString(q)) {
		return proposed
	}
	return nil
}

func deskCandidate(d directorDesk, tasks []any) (string, bool) {
	var found string
	prefix := strings.Replace(d.role, "-", ".", 1) + "."
	for _, raw := range tasks {
		t, _ := raw.(map[string]any)
		if t["role"] != d.role {
			continue
		}
		id, _ := t["method_id"].(string)
		if t["stage"] != d.stage || !strings.HasPrefix(id, prefix) || len(id) <= len(prefix) || (found != "" && found != id) {
			return "", true
		}
		found = id
	}
	return found, false
}
