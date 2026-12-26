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
