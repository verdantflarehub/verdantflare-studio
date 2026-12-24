package mcp

import (
	"maps"
	"strings"
)

// Only check what the returned text can establish. There is no first-frame
// provenance, shot approval, visual evaluation or new Project state here.
func AddRehearsalCheck(args map[string]any, result any) any {
	return ReviewRehearsal(args, nil, result)
}

func ReviewRehearsal(args, expect map[string]any, result any) any {
	reply := liteReply(result, true)
	data, _ := reply["structuredContent"].(map[string]any)
	shot, _ := data["shot"].(map[string]any)
	requested, _ := args["shot"].(map[string]any)
	if args["action"] != "rehearse" || reply["isError"] == true {
		return result
	}
	if requested["schema_version"] != "vf.shot.nature/1" || data["phase"] != "rehearsal" || shot["schema_version"] != "vf.shot.nature/1" || data["director_review"] != nil {
		if expect == nil && data["rehearsal_receipt"] == nil {
			return result
		}
		return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "排演返回不完整或有同名核对结果，停止交稿。"}}}
	}
	check := map[string]any{
		"scope": "text_only",
		"check": "遮住理由，对照原委托逐拍查起势、触发与结果。只有意图、理由或单镜执行记录，不证明创作要求已落实。缺项退回。首图影响、实拍和视觉效果均未核实。",
	}
	// Compare the request with the returned shot, independent of reasons,
	// model interpretation and the two JSON decoders' number representations.
	check["shot_matches_request"] = differentShot(requested, shot) == ""
	// Compare the literal preview with the fields actually compiled by Project.
	// A reason or an intent is not part of that prompt.
	composition, _ := shot["composition"].(string)
	movement, _ := shot["movement"].(string)
	parts := []string{composition, movement}
	beats, _ := shot["beats"].([]any)
	ids := map[string]bool{}
	valid := composition != "" && movement != "" && len(beats) > 0
	for _, row := range beats {
		b, _ := row.(map[string]any)
		id, _ := b["id"].(string)
		action, _ := b["action"].(string)
		valid = valid && id != "" && !ids[id] && action != ""
		parts = append(parts, action)
		ids[id] = true
	}
	check["preview_matches_text"] = valid && strings.Join(parts, " ") == data["prompt_preview"]
	// Point to the existing usage rows instead of copying methods or reasons.
	var unlocated []int
	entries, _ := data["used"].([]any)
	onlyShot := len(entries) > 0
	for i, row := range entries {
		item, _ := row.(map[string]any)
		onlyShot = onlyShot && item["role"] == "crew-shot"
		id, _ := item["beat_id"].(string)
		switch item["field"] {
		case "composition", "movement":
			continue
		case "beats":
			if id != "" && ids[id] {
				continue
			}
		}
		unlocated = append(unlocated, i)
	}
	requests, _ := requested["decisions"].([]any)
	same := len(requests) > 0 && len(requests) == len(entries)
	for i, raw := range requests {
		if !same {
			break
		}
		r, _ := raw.(map[string]any)
		e, _ := entries[i].(map[string]any)
		for _, field := range []string{"role", "field", "beat_id"} {
			left, _ := r[field].(string)
			right, _ := e[field].(string)
			same = same && (field == "beat_id" || left != "") && left == right
		}
	}
	check["positions_match_request"] = same
	if onlyShot {
		check["execution_role_only"] = true
	}
	if len(unlocated) > 0 {
		check["check_used_indices"] = unlocated
	}
	check["independent"] = "not_checked"
	check["next"] = "未提供组稿前的独立依据或旧版仅可核文字。不能报通过。先查“镜头排演”，按原决定核对。"
	if expect != nil {
		if diff := rehearsalDifference(expect, args, data, check); diff != "" {
			check["independent"] = "return"
			check["mismatch"] = diff
			check["next"] = "退回核对预定稿与实际落点，不得用错误稿重建预期或改道提交。"
		} else {
			check["independent"] = "matched_text"
			check["next"] = "仅预定文字与用法相符。保留原排演请求含 decisions，另存顶层 rehearsal_receipt。仅正式委托可在同版 draft 的 arguments 原样带回，另核首图和审批。"
		}
	}
	// Keep the original Project response intact. Never relay a receipt via
	// either representation unless the pre-assembly comparison succeeded.
	if check["independent"] != "matched_text" && data["rehearsal_receipt"] != nil {
		data = maps.Clone(data)
		delete(data, "rehearsal_receipt")
		reply = maps.Clone(reply)
		delete(reply, "content")
		result = map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "无法返回核对结果，停止交稿。"}}}
	}
	return directorAdvice(reply, data, "director_review", check, result)
}
