package mcp

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const filmRepairHint = "电影导演受托改片先用 project.skill_guide，role=director-film、stage=review，problem 写“返修：”加本次原话。locked 只带仍有效约束，不混入旧 AI 拍法或检查建议。核对正文后只按 director_next 分题，缺文停。"

const repairPrefix = "返修："
const repairCheck = "按当版原话核改动和保留项。检查建议待另行同意。确实无法兼顾才请工艺专家说明影响与替代，交创作者取舍。返修规则供复核，不挂在 intent 充当采用。只将实际采用项绑定构图、运镜或具体一拍。排演前独立保存整镜预期，对照镜头稿、实际拍号及 prompt_preview，修订变化重读，旧回执停用。照常质检和审批。"

var (
	repairEdit        = regexp.MustCompile(`改(为|成|回|用|固定)|换(为|成|回)|只改|提亮|调亮|调暗|调整|推迟|提前|同意.{0,8}改`)
	repairNote        = regexp.MustCompile(`(检查|复核|审核|质检|专家|审片)(意见|建议)|另建议|另提议`)
	repairKeep        = regexp.MustCompile(`^(保留|保持|沿用|仍按|不动|不能改)|不变$`)
	repairNoOrder     = regexp.MustCompile(`不(要|必|同意|需要|用|许|批准|接受|做|再)|先不|暂不|别(再|改|动|调)|未(批准|同意)|如果|是否|能否|只问|为什么|只想知道|建议|仅供|只讨论`)
	repairReplacement = regexp.MustCompile(`^([a-zA-Z]+[0-9]+[：: ]*)?(.+(?:景|特写|跟拍|机位|镜头))\s*([改换].+)$`)
	repairOldAI       = regexp.MustCompile(`(?i)^AI\s*(旧方案|原方案|旧稿|建议|默认拍法)[:：]\s*(.+)$`)
	repairFollowLock  = regexp.MustCompile(`(^|[；，、; ])(必须|仍须|保持|保留|坚持|要求|仍要|继续|原|中景)*(跟拍|跟随拍摄)(不变|已锁|不能改|必须保留)?($|[；，、; ])`)
	repairView        = regexp.MustCompile(`全景|远景|中景|近景|特写|景别|机位|取景`)
	repairLight       = regexp.MustCompile(`提亮|调亮|调暗|亮度|曝光|灯光|[开关灭]灯|灯.{0,4}(亮|熄|时点|时间|时机)`)
)

// When plan received a mixed amendment, don't use the old method or a
// preserved performance as a new assignment. Read the shared rule first.
func repairRead(problem, locked string) map[string]any {
	p := strings.TrimSpace(problem)
	if !strings.HasPrefix(p, repairPrefix) {
		mixed := strings.ContainsAny(p, "，,。；;") && (strings.Contains(p, "保留") || strings.Contains(p, "不变") || repairNote.MatchString(p))
		if !repairEdit.MatchString(p) || (!mixed && !repairReplacement.MatchString(p)) ||
			filmBrief.MatchString(p) || copying.MatchString(p) || deskStatus.MatchString(p) || strings.HasPrefix(p, "指定") {
			return nil
		}
		p = repairPrefix + p
	}
	if utf8.RuneCountInString(p) > 240 {
		return map[string]any{"action": "unresolved", "reason": "按镜分开原话和保留项，不截断。"}
	}
	return map[string]any{"scope": "repair", "locked": locked, "questions": []map[string]any{
		{"action": "read", "role": "director-film", "stage": "review", "problem": p},
	}, "check": "只读本次返修依据，暂不执行混合候选。"}
}

// A review lookup is not a commission. Only an explicit envelope can
// suggest work. Older Project indexes used the same title without §1.4.
func repairReview(args, data map[string]any) map[string]any {
	problem := textOf(args, "problem")
	if !strings.HasPrefix(problem, repairPrefix) || textOf(args, "project_id") == "" || textOf(args, "revision") == "" {
		return nil
	}
	if utf8.RuneCountInString(problem) > 240 {
		return map[string]any{"action": "unresolved", "reason": "按镜分开原话和保留项，不截断。"}
	}
	method, _ := data["method"].(map[string]any)
	if data["matched"] != true || data["role"] != "director-film" || textOf(data, "version") == "" || textOf(data, "ref") == "" ||
		method["source"] != "skills/_shared/director-project-workflow.md" ||
		!strings.Contains(textOf(method, "text"), "按创作者明确的改片要求返修") || !strings.Contains(textOf(method, "text"), "签收时对照原话") {
		return map[string]any{"action": "unresolved", "reason": "缺少当版导演返修依据，停止派单。"}
	}
	original := strings.TrimSpace(strings.TrimPrefix(problem, repairPrefix))
	locked := textOf(args, "locked")
	next := map[string]any{"scope": "repair", "revision": args["revision"], "project_id": args["project_id"], "check": repairCheck}
	// A reviewer cannot authorize their own change. Accept a later decision
	// as a fresh creator instruction, never infer consent inside a quotation.
	request := repairNote.Split(original, 2)[0]
	if request != original {
		next["check"] = "检查意见另存待定，不能沿用混合候选。" + repairCheck
	}
	var changes []string
	for _, part := range strings.FieldsFunc(request, func(r rune) bool { return strings.ContainsRune("，,。；;\n", r) }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if repairKeep.MatchString(part) || deskLock.MatchString(part) || preservedClause(part) {
			if repairEdit.MatchString(part) && !strings.HasPrefix(part, "保留已") {
				next["action"] = "unresolved"
				next["reason"] = "拆开同一句里的改动和保留项后再查。"
				return next
			}
			if !strings.Contains(locked, part) {
				locked = strings.Trim(locked+"；"+part, "；")
			}
			continue
		}
		changes = append(changes, part)
	}
	next["locked"] = locked
	if len(changes) != 1 || repairNoOrder.MatchString(changes[0]) || utf8.RuneCountInString(locked) > 240 || strings.ContainsAny(request, "?？") ||
		deskStatus.MatchString(request) || copying.MatchString(request) || deskSpecial.MatchString(request) ||
		followUnavailable.MatchString(request) || followRefusal.MatchString(changes[0]) {
		next["action"] = "unresolved"
		next["reason"] = "只按明确委托逐项拆分。先分开原话、保留项与未采纳意见，不能据此扩大返修。"
		return next
	}
	change := changes[0]
	// Compare the target, not the replaced AI choice. Keep the original
	// wording in the caller's review request for the final check.
	if parts := repairReplacement.FindStringSubmatch(change); parts != nil && repairView.MatchString(parts[3]) {
		change = parts[1] + parts[3]
		// Only an explicitly attributed, superseded suggestion may be
		// dropped. Never erase a user constraint based on a shared noun.
		var keep []string
		for _, item := range strings.FieldsFunc(locked, func(r rune) bool { return r == '；' || r == ';' }) {
			old := repairOldAI.FindStringSubmatch(strings.TrimSpace(item))
			if old == nil || !strings.HasSuffix(parts[2], old[2]) {
				keep = append(keep, item)
			}
		}
		locked = strings.Join(keep, "；")
		next["locked"] = locked
	}
	if utf8.RuneCountInString(change) < 2 {
		next["action"] = "unresolved"
		return next
	}
	q := map[string]any{"action": "plan", "stage": "plan", "problem": change}
	next["change"] = change
	view, light := repairView.MatchString(change), repairLight.MatchString(change)
	switch {
	case view && light:
		next["action"] = "unresolved"
		next["reason"] = "按构图和用光分开核对改动与保留项。"
		return next
	case view && !light:
		if strings.Contains(change, "固定") && repairFollowLock.MatchString(locked) {
			next["action"] = "clarify"
			next["reason"] = "核对仍须跟拍与固定机位是否同段同机。确实冲突时再请摄影工艺专家说明取舍。"
			return next
		}
		q["role"], q["stage"], q["action"] = "crew-camera", "frame", "read"
	case light && !view:
		q["role"], q["stage"], q["action"] = "crew-lighting", "frame", "read"
		q["check"] = "核对局部范围、触发和变化方向。缺适用方法不得套用相反方向，仍由单镜按明确原话落实先后。"
		if strings.Contains(change, "提亮") && !strings.Contains(change, "整体") && utf8.RuneCountInString(change+"，核对局部亮度") <= 240 {
			q["problem"] = change + "，核对局部亮度"
		}
	}
	if q["action"] == "read" {
		if strings.Contains(locked, textOf(q, "role")) || strings.Contains(locked, "crew-shot") {
			next["action"] = "unresolved"
			next["reason"] = "原有岗位限制仍生效，不能绕过。"
			return next
		}
		next["check"] = "单镜执行另按 change 加“首尾能否连续完成”查 crew-shot、stage=shoot，沿用同版 locked。创作方法不适用须标缺口。" + textOf(next, "check")
	}
	next["questions"] = []map[string]any{q}
	return next
}
