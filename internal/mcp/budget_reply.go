package mcp

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// PublicBudgetReply checks both representations before any domain projection.
// Never return decoder errors or the offending field value to the caller.
func PublicBudgetReply(raw []byte) bool {
	return publicBudgetJSON(raw, true)
}

func publicBudgetJSON(raw []byte, inspectText bool) bool {
	if _, err := strictjson.ReadValue(bytes.NewReader(raw), int64(len(raw))); err != nil {
		return false
	}
	var root map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&root) != nil || root == nil {
		return false
	}
	return publicBudgetFields(root, inspectText)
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
