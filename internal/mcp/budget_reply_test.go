package mcp

import (
	"encoding/json"
	"testing"
)

func TestPublicBudgetReply(t *testing.T) {
	for _, key := range []string{"prompt", "negative_prompt", "account_id", "channel_account_id", "token", "api_key", "password", "access_token", "refresh_token", "authorization", "platform_points", "channelAccountId", "apiKey", "access-token", "negativePrompt", "platformPoints", "refreshToken", "Account-ID", "steps_count"} {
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
	q := budgetTestResult(target)["structuredContent"].(map[string]any)
	block := func(text string) []any { return []any{map[string]any{"type": "text", "text": text}} }
	encoded, _ := json.Marshal(q)
	same := string(encoded)
	q2 := budgetTestResult(target)["structuredContent"].(map[string]any)
	q2["status"] = "estimated"
	q2["items"] = []any{map[string]any{"source": "channel", "amount": "5", "unit": "credits"}}
	changed, _ := json.Marshal(q2)
	for _, tc := range []struct {
		name   string
		result map[string]any
		want   bool
	}{
		{"both", map[string]any{"structuredContent": q, "content": block(same)}, true},
		{"text", map[string]any{"content": block(same)}, true},
		{"wrong target", map[string]any{"structuredContent": map[string]any{"tool": "image.edit"}}, false},
		{"different cost", map[string]any{"structuredContent": q, "content": block(string(changed))}, false},
		{"empty", map[string]any{"content": []any{}}, false},
		{"business error", map[string]any{"isError": true, "content": block("denied")}, true},
		{"structured denial", map[string]any{"isError": true, "structuredContent": map[string]any{"error": map[string]any{"code": "forbidden"}}}, true},
		{"text denial", map[string]any{"isError": true, "content": block(`{"error":{"code":"forbidden"}}`)}, true},
		{"denial and free quote", map[string]any{"isError": true, "structuredContent": q}, false},
		{"denial and priced text", map[string]any{"isError": true, "content": block(string(changed))}, false},
		{"denial and legacy data", map[string]any{"isError": true, "data": q}, false},
		{"denial and direct quote", map[string]any{"isError": true, "tool": target, "basis": q["basis"], "status": "free", "items": []any{}, "points": nil, "reason": nil}, false},
		{"mixed success and error", map[string]any{"structuredContent": q, "error": map[string]any{"code": "forbidden"}}, false},
		{"error with nontext content", map[string]any{"isError": true, "content": []any{map[string]any{"type": "image", "data": "invalid"}}}, false},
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

func TestBudgetQuoteContract(t *testing.T) {
	const target = "speech.create"
	priced := map[string]any{"source": "voice", "unit": "credits", "amount": "0.00"}
	remainder := map[string]any{"source": "voice", "unit": "credits", "amount": nil}
	missing := map[string]any{"source": "other", "unit": nil, "amount": nil}
	for _, tc := range []struct {
		name   string
		fields map[string]any
		want   bool
	}{
		{"zero", map[string]any{"status": "estimated", "items": []any{priced}}, true},
		{"duplicate total", map[string]any{"status": "estimated", "items": []any{priced, priced}}, false},
		{"conflicting totals", map[string]any{"status": "estimated", "items": []any{priced, map[string]any{"source": "voice", "unit": "credits", "amount": "2"}}}, false},
		{"zero subtotal with unknown remainder", map[string]any{"status": "partial", "items": []any{priced, remainder}, "reason": "no rate"}, true},
		{"remainder before subtotal", map[string]any{"status": "partial", "items": []any{remainder, priced}, "reason": "no rate"}, true},
		{"duplicate remainder", map[string]any{"status": "partial", "items": []any{priced, remainder, remainder}, "reason": "no rate"}, false},
		{"duplicate subtotal", map[string]any{"status": "partial", "items": []any{priced, priced, remainder}, "reason": "no rate"}, false},
		{"remainder counted as estimated", map[string]any{"status": "estimated", "items": []any{priced, remainder}}, false},
		{"separate providers", map[string]any{"status": "estimated", "items": []any{priced, map[string]any{"source": "other", "unit": "credits", "amount": "2"}}}, true},
		{"separate units", map[string]any{"status": "estimated", "items": []any{priced, map[string]any{"source": "voice", "unit": "USD", "amount": "2"}}}, true},
		{"mixed", map[string]any{"status": "partial", "items": []any{priced, missing}, "reason": "no rate"}, true},
		{"unknown", map[string]any{"status": "unknown", "items": []any{missing}, "reason": "no rate"}, true},
		{"partial without reason", map[string]any{"status": "partial", "items": []any{priced, missing}}, false},
		{"unknown counted as free", map[string]any{"items": []any{missing}}, false},
		{"free with missing rate", map[string]any{"reason": "rate_unknown"}, false},
		{"free with platform charge", map[string]any{"points": "2"}, false},
		{"free before platform pricing", map[string]any{"points": "0"}, false},
		{"estimate without unit", map[string]any{"status": "estimated", "items": []any{map[string]any{"source": "x", "unit": nil, "amount": "1"}}}, false},
		{"missing amount", map[string]any{"status": "unknown", "items": []any{map[string]any{"source": "x", "unit": nil, "other": nil}}, "reason": "no rate"}, false},
		{"bad timestamp", map[string]any{"estimated_at": "today"}, false},
		{"invalid points", map[string]any{"points": "-1"}, false},
		{"invalid count", map[string]any{"basis": map[string]any{"count": true}}, false},
		{"extra field", map[string]any{"budget_limit": "1"}, false},
	} {
		q := budgetTestResult(target)["structuredContent"].(map[string]any)
		for key, val := range tc.fields {
			q[key] = val
		}
		text, _ := json.Marshal(q)
		for _, result := range []any{q, map[string]any{"data": q}, map[string]any{"structuredContent": q, "content": []any{map[string]any{"type": "text", "text": string(text)}}}} {
			b, _ := json.Marshal(map[string]any{"result": result})
			if BudgetReplyFor(b, target) != tc.want {
				t.Error(tc.name)
			}
		}
	}
}

func TestBudgetErrorMedia(t *testing.T) {
	for _, field := range []string{"input_stream", "output_stream", "audio_bytes", "download_url", "chunk_index", "content_ref", "return_file"} {
		payload := map[string]any{"code": "INVALID_ARGUMENT", "details": []any{map[string]any{field: "private"}}}
		text, _ := json.Marshal(payload)
		for _, result := range []any{
			map[string]any{"isError": true, "structuredContent": payload},
			map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": string(text)}}},
		} {
			raw, _ := json.Marshal(map[string]any{"result": result})
			if BudgetReplyFor(raw, "video.create") {
				t.Errorf("accepted %s", field)
			}
		}
	}
}
