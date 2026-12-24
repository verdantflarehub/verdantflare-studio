package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// The pre-assembly copy belongs to Studio, not Project. It is supplied by
// the director, not a server assertion of chronology or creative approval.
const DirectorExpectation = "director_expectation"

func rehearsalProofAvailable(tools []ToolDefinition) bool {
	for _, t := range tools {
		if t.Name == "project.production_apply" {
			props, _ := t.InputSchema["properties"].(map[string]any)
			receipt, _ := props["rehearsal_receipt"].(map[string]any)
			return receipt["type"] == "string" && rehearsalAvailable(tools)
		}
	}
	return false
}

func validExpectation(pre map[string]any) bool {
	shot, _ := pre["shot"].(map[string]any)
	sel, _ := pre["selected"].([]any)
	return len(pre) == 5 && textOf(pre, "project_id") != "" && textOf(pre, "expected_revision_id") != "" &&
		textOf(pre, "skill_version") != "" && shot["schema_version"] == "vf.shot.nature/1" && len(sel) > 0 && len(sel) <= 10
}

func textOf(m map[string]any, k string) string {
	s, _ := m[k].(string)
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return s
}

// Compare JSON integers from the request and the raw Project relay without
// accepting fractional frame boundaries, numeric strings or nulls.
func frameNumber(v any) int {
	b, err := json.Marshal(v)
	var n int
	if err != nil || v == nil || json.Unmarshal(b, &n) != nil {
		return -1
	}
	return n
}

func sameContent(a, b any) bool {
	x, e := json.Marshal(a)
	y, f := json.Marshal(b)
	return e == nil && f == nil && bytes.Equal(x, y)
}

func rehearsalDuration(shot map[string]any) any {
	if v, ok := shot["duration_seconds"]; ok {
		return v
	}
	return 6
}

// Compare against a complete, independently retained *text* shot. Do not
// silently ignore an unsupported restriction (e.g. an extra sound field).
func differentShot(want, got map[string]any) string {
	for _, key := range []string{"schema_version", "shot_id", "composition", "movement"} {
		if textOf(want, key) == "" || want[key] != got[key] {
			return key
		}
	}
	if !sameContent(rehearsalDuration(want), rehearsalDuration(got)) {
		return "duration_seconds"
	}
	before, _ := want["beats"].([]any)
	after, _ := got["beats"].([]any)
	if len(before) < 1 || len(before) > 6 || len(before) != len(after) {
		return "beats"
	}
	for i, v := range before {
		if !sameContent(v, after[i]) {
			return fmt.Sprintf("B%d", i+1)
		}
	}
	if !sameContent(want["intent"], got["intent"]) {
		return "intent"
	}
	return ""
}

func checkPlannedShot(pre, shot map[string]any, planned any) string {
	if pre["schema_version"] != "vf.shot.nature/1" {
		return "schema_version"
	}
	if textOf(pre, "intent") == "" {
		return "intent"
	}
	if diff := differentShot(pre, shot); diff != "" {
		return diff
	}
	for k := range pre {
		switch k {
		case "schema_version", "shot_id", "duration_seconds", "intent", "composition", "movement", "beats":
		default:
			return "shot"
		}
	}
	seconds := frameNumber(rehearsalDuration(pre))
	if seconds < 4 || seconds > 15 || frameNumber(planned) != seconds*24 {
		return "planned_frames"
	}
	cursor := 0
	beats := pre["beats"].([]any)
	for i, v := range beats {
		b, _ := v.(map[string]any)
		id := fmt.Sprintf("B%d", i+1)
		frame := frameNumber(b["end"])
		if len(b) != 4 || b["id"] != id || textOf(b, "action") == "" || frameNumber(b["start"]) != cursor || frame <= cursor || frame > seconds*24 {
			return id
		}
		cursor = frame
	}
	if cursor != seconds*24 {
		return "planned_frames"
	}
	return ""
}

// Selectors come from the original guide responses. The Project service
// resolves each ref, so body hashes and positions must agree with used.
func checkSelection(want, used map[string]any) bool {
	for _, key := range []string{"role", "source", "sha256", "field"} {
		if textOf(want, key) == "" || want[key] != used[key] {
			return false
		}
	}
	if !sameContent(want["beat_id"], used["beat_id"]) {
		return false
	}
	switch want["field"] {
	case "beats":
		if textOf(want, "beat_id") == "" {
			return false
		}
	case "composition", "movement":
		if want["beat_id"] != nil {
			return false
		}
	default:
		return false
	}
	if id := textOf(want, "method_id"); id != "" {
		return id == used["method_id"]
	}
	title := textOf(want, "title")
	return want["method_id"] == nil && used["method_id"] == nil && title != "" && title != "岗位职责" && title == used["title"] && !strings.Contains(textOf(want, "source"), "/methods/")
}

func rehearsalDifference(expect, args, data, check map[string]any) string {
	for _, k := range []string{"project_id", "expected_revision_id"} {
		if textOf(expect, k) == "" || expect[k] != args[k] {
			return k
		}
	}
	if textOf(expect, "skill_version") == "" || expect["skill_version"] != data["skill_version"] {
		return "skill_version"
	}
	pre, _ := expect["shot"].(map[string]any)
	shot, _ := data["shot"].(map[string]any)
	if diff := checkPlannedShot(pre, shot, data["planned_frames"]); diff != "" {
		return diff
	}
	if check["shot_matches_request"] != true {
		return "shot"
	}
	if check["preview_matches_text"] != true {
		return "prompt_preview"
	}
	if check["positions_match_request"] != true || check["check_used_indices"] != nil {
		return "used"
	}
	selected, _ := expect["selected"].([]any)
	used, _ := data["used"].([]any)
	if len(selected) == 0 || len(selected) != len(used) || len(selected) > 10 {
		return "selected"
	}
	for i, raw := range selected {
		planned, _ := raw.(map[string]any)
		returned, _ := used[i].(map[string]any)
		if !checkSelection(planned, returned) {
			return fmt.Sprintf("selected[%d]", i)
		}
	}
	if textOf(data, "rehearsal_receipt") == "" {
		return "rehearsal_receipt"
	}
	return ""
}
