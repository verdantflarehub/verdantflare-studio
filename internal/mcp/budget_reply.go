package mcp

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"time"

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

// Errors can be text or structured, but no representation may also
// advertise a usable quote. Otherwise clients can disagree about approval.
func budgetErrorOnly(result map[string]any) bool {
	hasQuote := func(value any) bool {
		obj, _ := value.(map[string]any)
		switch obj["status"] {
		case "estimated", "partial", "unknown", "free":
			return true
		}
		return false
	}
	if hasQuote(result) || hasQuote(result["structuredContent"]) || hasQuote(result["data"]) {
		return false
	}
	value, present := result["content"]
	if !present {
		return true
	}
	blocks, ok := value.([]any)
	if !ok {
		return false
	}
	for _, item := range blocks {
		block, _ := item.(map[string]any)
		text, ok := block["text"].(string)
		if !ok || block["type"] != "text" {
			return false
		}
		if strings.HasPrefix(strings.TrimSpace(text), "{") && hasQuote(budgetObject([]byte(text))) {
			return false
		}
	}
	return true
}

func budgetResultFor(result map[string]any, target string) bool {
	if flag, present := result["isError"]; present {
		failed, valid := flag.(bool)
		if !valid {
			return false
		}
		if failed {
			return budgetErrorOnly(result)
		}
	}
	if target == "" || result["error"] != nil {
		return false
	}
	var quote map[string]any
	// Independent operators return the seven quote fields directly in
	// JSON-RPC result. Never treat a mixed envelope as a direct quote.
	if _, direct := result["tool"]; direct {
		return validBudgetQuote(result, target)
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
	return validBudgetQuote(quote, target)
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
	case string:
		return !inlineMedia.MatchString(node)
	case map[string]any:
		if projectAttachment(node) {
			return false
		}
		for key, child := range node {
			k := strings.ToLower(key)
			// Preserve MCP content blocks and legacy data envelopes, checking their children below.
			if k != "content" && k != "data" && transportField(k) {
				if _, count := child.(json.Number); !count || !strings.HasSuffix(k, "_bytes") {
					return false
				}
			}
			switch compactMediaKey(k) {
			case "prompt", "negativeprompt", "accountid", "channelaccountid", "token", "apikey", "password", "accesstoken", "refreshtoken", "authorization", "platformpoints":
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

var budgetAmount = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
var budgetTool = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// Apply the same public contract to direct operator results and MCP blocks.
// Preserve decimal strings and source-specific units without converting costs.
func validBudgetQuote(q map[string]any, target string) bool {
	if len(q) != 7 || q["tool"] != target || !budgetTool.MatchString(target) || strings.HasSuffix(target, ".budget") {
		return false
	}
	at, _ := q["estimated_at"].(string)
	if _, err := time.Parse(time.RFC3339Nano, at); err != nil || !strings.HasSuffix(at, "Z") || strings.Contains(at, ",") {
		return false
	}
	basis, _ := q["basis"].(map[string]any)
	count, _ := basis["count"].(json.Number)
	if n, err := count.Int64(); err != nil || n < 1 {
		return false
	}
	points, ok := q["points"]
	if !ok || !budgetDecimalOrNull(points) {
		return false
	}
	reason, ok := q["reason"]
	if !ok || !budgetTextOrNull(reason) {
		return false
	}
	items, ok := q["items"].([]any)
	if !ok {
		return false
	}
	known := 0
	type chargeKey struct {
		source, unit string
		unpriced     bool
	}
	seen := make(map[chargeKey]bool)
	for _, item := range items {
		row, _ := item.(map[string]any)
		source, hasSource := row["source"]
		unit, hasUnit := row["unit"]
		amount, hasAmount := row["amount"]
		if len(row) != 3 || !hasSource || !hasUnit || !hasAmount || !budgetTextOrNull(source) || !budgetTextOrNull(unit) || !budgetDecimalOrNull(amount) {
			return false
		}
		// A partial quote may pair one subtotal with one unpriced remainder
		// in the same unit. Neither row may occur twice.
		if source != nil && unit != nil {
			key := chargeKey{source.(string), unit.(string), amount == nil}
			if seen[key] {
				return false
			}
			seen[key] = true
		}
		if amount != nil {
			if unit == nil {
				return false
			}
			known++
		}
	}
	switch q["status"] {
	case "estimated":
		return known > 0 && known == len(items)
	case "partial":
		return reason != nil && known > 0 && known < len(items)
	case "unknown":
		return reason != nil && known == 0 && len(items) > 0
	case "free":
		return len(items) == 0 && reason == nil && points == nil
	}
	return false
}

func budgetTextOrNull(v any) bool {
	s, _ := v.(string)
	return v == nil || strings.TrimSpace(s) != ""
}

func budgetDecimalOrNull(v any) bool {
	s, _ := v.(string)
	return v == nil || budgetAmount.MatchString(s)
}
