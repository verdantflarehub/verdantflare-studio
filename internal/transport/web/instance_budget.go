package web

import (
	"encoding/json"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

// Instance proxies relay the original bytes, outside Gateway.callPinned.
func validInstanceReply(body, data []byte) bool {
	var req struct {
		Method string
		Params struct {
			Name      string
			Arguments struct{ Tool string }
		}
	}
	if json.Unmarshal(body, &req) != nil || req.Method != "tools/call" || !strings.HasSuffix(req.Params.Name, ".budget") {
		return true
	}
	return mcp.BudgetReplyFor(data, req.Params.Arguments.Tool)
}

// Instance endpoints belong to auxiliary services, never to a main MCP.
func instanceBudgetCall(body []byte) bool {
	var q struct {
		Method string
		Params struct{ Name string }
	}
	if json.Unmarshal(body, &q) != nil {
		return false
	}
	return q.Method == "tools/call" && (q.Params.Name == "budget" || strings.HasSuffix(q.Params.Name, ".budget"))
}

func instanceDirectory(body, data []byte) ([]byte, error) {
	var q struct{ Method string }
	if json.Unmarshal(body, &q) != nil || q.Method != "tools/list" || len(data) == 0 {
		return data, nil
	}
	var rpc, result map[string]json.RawMessage
	if err := json.Unmarshal(data, &rpc); err != nil {
		return nil, err
	}
	if rpc["result"] == nil {
		return data, nil
	}
	if err := json.Unmarshal(rpc["result"], &result); err != nil {
		return nil, err
	}
	if result["tools"] == nil {
		return data, nil
	}
	var tools []json.RawMessage
	if err := json.Unmarshal(result["tools"], &tools); err != nil {
		return nil, err
	}
	kept := tools[:0]
	for _, raw := range tools {
		var t struct{ Name string }
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, err
		}
		if t.Name != "budget" && !strings.HasSuffix(t.Name, ".budget") {
			kept = append(kept, raw)
		}
	}
	if len(kept) == len(tools) {
		return data, nil
	}
	result["tools"], _ = json.Marshal(kept)
	rpc["result"], _ = json.Marshal(result)
	return json.Marshal(rpc)
}
