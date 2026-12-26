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
