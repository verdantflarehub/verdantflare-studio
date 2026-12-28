package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProjectRewriteReceipt(t *testing.T) {
	const (
		pid     = "01955555-0000-7000-8000-000000000001"
		rev     = "01955555-0000-7000-8000-000000000002"
		op      = "01955555-0000-7000-8000-000000000003"
		key     = "draft/" + pid + "/script/"
		excerpt = " 夜深了。\n  火车来了。 "
	)
	draft := map[string]any{"kind": "script_draft", "key": key + "07"}
	shot := map[string]any{"kind": "shot", "key": "SH003", "episode": "E01", "scene": "S02"}
	polish := map[string]any{"kind": "script_polish", "key": key + "07", "excerpt": excerpt}
	for _, tc := range []struct {
		name                string
		requested, returned any
		field               string
		value               any
		want                bool
	}{
		{"draft", draft, draft, "", nil, true},
		{"wrong draft", draft, map[string]string{"kind": "script_draft", "key": key + "06"}, "", nil, false},
		{"wrong kind", draft, map[string]string{"kind": "script_outline", "key": key + "07"}, "", nil, false},
		{"wrong project", draft, draft, "project_id", op, false},
		{"old revision", draft, draft, "revision_id", op, false},
		{"old operation", draft, draft, "operation_id", rev, false},
		{"blank", draft, draft, "text", " \n ", false},
		{"nul", draft, draft, "text", "a\x00b", false},
		{"too large", draft, draft, "text", strings.Repeat("水", (128<<10)/3+1), false},
		{"shot", shot, shot, "", nil, true},
		{"different scene", shot, map[string]string{"kind": "shot", "key": "SH003", "episode": "E01", "scene": "S03"}, "", nil, false},
		{"different episode", shot, map[string]string{"kind": "shot", "key": "SH003", "episode": "E02", "scene": "S02"}, "", nil, false},
		{"literal excerpt", polish, polish, "", nil, true},
		{"trimmed", polish, map[string]string{"kind": "script_polish", "key": key + "07", "excerpt": strings.TrimSpace(excerpt)}, "", nil, false},
		{"whole instead of excerpt", polish, map[string]string{"kind": "script_polish", "key": key + "07"}, "", nil, false},
		{"omitted empty scope", map[string]string{"kind": "material", "key": "A", "episode": "", "scene": ""}, map[string]string{"kind": "material", "key": "A"}, "", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"project_id": pid, "expected_revision_id": rev, "operation_id": op, "target": tc.requested}
			data := map[string]any{"project_id": pid, "revision_id": rev, "operation_id": op, "target": tc.returned, "text": " 新稿\n"}
			if tc.field != "" {
				data[tc.field] = tc.value
			}
			raw, _ := json.Marshal(map[string]any{"structuredContent": data, "content": []map[string]string{{"type": "text", "text": "另一稿"}}, "isError": false})
			got, ok := businessMediaReply(raw, "project.drama_rewrite", args)
			if ok != tc.want || ok && (!sameContent(got["structuredContent"], data) || strings.Contains(got["content"].([]map[string]string)[0]["text"], "另一稿")) {
				t.Fatalf("accepted=%v, want %v", ok, tc.want)
			}
		})
	}
	t.Run("failure", func(t *testing.T) {
		data := map[string]any{"code": "REVISION_CONFLICT", "message": "Project request failed", "request_id": op}
		for _, extra := range []string{"", "text", "target"} {
			if extra != "" {
				data[extra] = "错误内容"
			}
			raw, _ := json.Marshal(map[string]any{"structuredContent": data, "isError": true})
			got, ok := businessMediaReply(raw, "project.drama_rewrite", nil)
			if ok != (extra == "") || ok && (!sameContent(got["structuredContent"], data) || got["isError"] != true) {
				t.Errorf("failure with %q accepted=%v", extra, ok)
			}
			delete(data, extra)
		}
	})
}
