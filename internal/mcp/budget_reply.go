package mcp

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// PublicBudgetReply checks both representations before any domain projection.
// Never return decoder errors or the offending field value to the caller.
func PublicBudgetReply(raw []byte) bool {
	return publicBudgetJSON(raw, true)
}

// BudgetReplyFor binds the JSON-RPC response to the actual dispatched
// operation. Either MCP representation can be used by a client.
func BudgetReplyFor(raw []byte, target string) bool {
	root := budgetObject(raw)
	if root == nil || !publicBudgetFields(root, true) {
		return false
	}
	if root["error"] != nil {
		_, hasResult := root["result"]
		return !hasResult
	}
	result, ok := root["result"].(map[string]any)
	if !ok {
		return false
	}
	return budgetResultFor(result, target)
}

func budgetResultFor(result map[string]any, target string) bool {
	if flag, present := result["isError"]; present {
		failed, valid := flag.(bool)
		if !valid {
			return false
		}
		if failed {
			return true
		}
	}
	if target == "" {
		return false
	}
	var quote map[string]any
	// Independent operators return the seven quote fields directly in
	// JSON-RPC result. Never treat a mixed envelope as a direct quote.
	if _, direct := result["tool"]; direct {
		if result["tool"] != target || len(result) != 7 {
			return false
		}
		for _, key := range []string{"estimated_at", "basis", "status", "items", "reason", "points"} {
			if _, present := result[key]; !present {
				return false
			}
		}
		return true
	}
	for _, key := range []string{"structuredContent", "data"} {
		if value, present := result[key]; present {
			if quote != nil {
				return false
			}
			quote, _ = value.(map[string]any)
			if quote["tool"] != target {
				return false
			}
		}
	}
	if value, present := result["content"]; present {
		blocks, ok := value.([]any)
		if !ok {
			return false
		}
		for _, item := range blocks {
			block, _ := item.(map[string]any)
			text, _ := block["text"].(string)
			if block["type"] != "text" {
				return false
			}
			other := budgetObject([]byte(text))
			if other["tool"] != target || quote != nil && !reflect.DeepEqual(quote, other) {
				return false
			}
			quote = other
		}
	}
	return quote != nil
}

func publicBudgetJSON(raw []byte, inspectText bool) bool {
	root := budgetObject(raw)
	return root != nil && publicBudgetFields(root, inspectText)
}

func budgetObject(raw []byte) map[string]any {
	if _, err := strictjson.ReadValue(bytes.NewReader(raw), int64(len(raw))); err != nil {
		return nil
	}
	var root map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&root) != nil || root == nil {
		return nil
	}
	return root
}

func publicBudgetFields(value any, inspectText bool) bool {
	switch node := value.(type) {
	case map[string]any:
		for key, child := range node {
			switch strings.ToLower(key) {
			case "prompt", "negative_prompt", "account_id", "channel_account_id", "token", "api_key", "password", "access_token", "refresh_token", "authorization", "platform_points":
				return false
			case "content":
				if inspectText {
					blocks, _ := child.([]any)
					for _, item := range blocks {
						block, _ := item.(map[string]any)
						text, _ := block["text"].(string)
						text = strings.TrimSpace(text)
						if (strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")) && !publicBudgetJSON([]byte(text), false) {
							return false
						}
					}
				}
			}
			if !publicBudgetFields(child, inspectText) {
				return false
			}
		}
	case []any:
		for _, child := range node {
			if !publicBudgetFields(child, inspectText) {
				return false
			}
		}
	}
	return true
}

// Independent operator controls use JSON-RPC directly. Convert their checked
// quote to a tools/call result before domain-specific projection. Preserve
// the original JSON number tokens and decimal strings in both views.
func operatorBudgetResult(raw json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || string(fields["isError"]) == "true" {
		return raw
	}
	quote := fields["data"]
	if fields["tool"] != nil {
		quote = raw
	}
	if quote == nil {
		return raw
	}
	out, _ := json.Marshal(map[string]any{"structuredContent": quote, "isError": false,
		"content": []map[string]string{{"type": "text", "text": string(quote)}}})
	return out
}
