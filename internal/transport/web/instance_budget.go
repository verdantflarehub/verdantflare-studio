package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcprpc"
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
func rejectInstanceCall(w http.ResponseWriter, body []byte) bool {
	var q struct {
		ID     json.RawMessage
		Method string
		Params struct {
			Name      string
			Arguments json.RawMessage
		}
	}
	if json.Unmarshal(body, &q) != nil || q.Method != "tools/call" {
		return false
	}
	if q.Params.Name == "budget" || strings.HasSuffix(q.Params.Name, ".budget") {
		w.WriteHeader(http.StatusNotFound)
		return true
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(q.Params.Arguments, &args) == nil {
		if field := mcp.InstanceControlField(args); field != "" {
			// An RPC identifier is a scalar. Never echo a caller-supplied object.
			if len(q.ID) > 0 && q.ID[0] != '"' && q.ID[0] != '-' && (q.ID[0] < '0' || q.ID[0] > '9') {
				q.ID = nil
			}
			mcprpc.Error(w, mcprpc.Request{ID: q.ID}, http.StatusBadRequest, -32602, mcp.UnsupportedControl(field).Error())
			return true
		}
	}
	return false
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
