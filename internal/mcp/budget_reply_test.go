package mcp

import (
	"encoding/json"
	"testing"
)

func TestPublicBudgetReply(t *testing.T) {
	for _, key := range []string{"prompt", "negative_prompt", "account_id", "channel_account_id", "token", "api_key", "password", "access_token", "refresh_token", "authorization", "platform_points", "steps_count"} {
		data := map[string]any{"basis": map[string]any{"steps": []any{[]any{map[string]any{key: 1}}}}, "points": nil}
		raw, _ := json.Marshal(data)
		for _, result := range []any{data, map[string]any{"structuredContent": data}, map[string]any{"content": []any{map[string]any{"type": "text", "text": string(raw)}}}} {
			reply, _ := json.Marshal(map[string]any{"result": result})
			if PublicBudgetReply(reply) != (key == "steps_count") {
				t.Errorf("field %s", key)
			}
		}
	}
	for _, raw := range []string{`{"basis":{"tok\u0065n":"x"}}`, `{"basis":{},"basis":{}}`, `{"content":[{"text":"{bad"}]}`} {
		if PublicBudgetReply([]byte(raw)) {
			t.Error("invalid quote accepted")
		}
	}
}

func TestBudgetReplyFor(t *testing.T) {
	const target = "image.create"
	q := map[string]any{"tool": target, "points": nil, "basis": map[string]any{"count": 1}}
	block := func(text string) []any { return []any{map[string]any{"type": "text", "text": text}} }
	const same = `{"points":null,"basis":{"count":1},"tool":"image.create"}`
	for _, tc := range []struct {
		name   string
		result map[string]any
		want   bool
	}{
		{"both", map[string]any{"structuredContent": q, "content": block(same)}, true},
		{"text", map[string]any{"content": block(same)}, true},
		{"wrong target", map[string]any{"structuredContent": map[string]any{"tool": "image.edit"}}, false},
		{"different cost", map[string]any{"structuredContent": q, "content": block(`{"tool":"image.create","points":"5","basis":{"count":1}}`)}, false},
		{"empty", map[string]any{"content": []any{}}, false},
		{"business error", map[string]any{"isError": true, "content": block("denied")}, true},
		{"private error", map[string]any{"isError": true, "content": block(`{"token":"private"}`)}, false},
	} {
		raw, _ := json.Marshal(map[string]any{"result": tc.result})
		if BudgetReplyFor(raw, target) != tc.want {
			t.Error(tc.name)
		}
	}
}

func budgetTestResult(tool any) map[string]any {
	return map[string]any{"isError": false, "structuredContent": map[string]any{
		"tool": tool, "estimated_at": "2026-12-27T00:00:00Z", "basis": map[string]any{"count": 1},
		"status": "free", "items": []any{}, "points": nil, "reason": nil,
	}}
}

func TestDirectOperatorBudgetReply(t *testing.T) {
	const target = "music3.generate"
	direct := budgetTestResult(target)["structuredContent"].(map[string]any)
	check := func(value any, want bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"result": value})
		if BudgetReplyFor(raw, target) != want {
			t.Error("unexpected operator quote validation")
		}
	}
	check(direct, true)
	check(map[string]any{"data": direct}, true)
	check(map[string]any{"data": direct, "structuredContent": direct}, false)
	check(budgetTestResult("acestep.generate")["structuredContent"], false)
	direct["content"] = []any{}
	check(direct, false)
	delete(direct, "points")
	check(direct, false)
	delete(direct, "content")
	check(direct, false)
}
