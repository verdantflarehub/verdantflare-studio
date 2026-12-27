package web

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopoauth"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcprpc"
)

const resourcesBudgetTool = "resources.budget"

func resourcesBudgetDefinition() mcp.ToolDefinition {
	return mcp.ToolDefinition{Name: resourcesBudgetTool, Description: "查询数据库授权修复的预计消耗，不执行修复或连接目标数据库。", InputSchema: map[string]any{
		"type": "object", "required": []string{"tool", "arguments"}, "additionalProperties": false,
		"properties": map[string]any{"tool": map[string]any{"type": "string", "enum": []string{databaseRepairTool}}, "arguments": map[string]any{"type": "object"}}}}
}

func removedResourceControl(args map[string]any) string {
	for _, key := range []string{"budget_limit", "budget_unit", "price_ceiling", "budget_per_call", "total_budget", "points", "platform_points", "budget", "quote_id", "approval", "approved", "approval_id", "budget_approved"} {
		if _, ok := args[key]; ok {
			return key
		}
	}
	return ""
}

func (s *Server) resourcesBudget(c *gin.Context, request mcprpc.Request, args map[string]any) {
	reject := func(status int, message string) { mcprpc.Reject(c.Writer, c.Request, request, status, -32602, message) }
	if args["tool"] != databaseRepairTool {
		reject(404, "tool_not_found")
		return
	}
	inner, _ := args["arguments"].(map[string]any)
	if field := removedResourceControl(inner); field != "" {
		reject(400, "unsupported_parameter: arguments."+field)
		return
	}
	app, _ := inner["appId"].(string)
	if len(args) != 2 || len(inner) != 1 || strings.TrimSpace(app) == "" || strings.TrimSpace(app) != app {
		reject(400, "invalid_argument: arguments.appId")
		return
	}
	ctx := c.Request.Context()
	actor := desktopoauth.CurrentSiteActor(ctx)
	if actor != nil {
		// The site grant has no Station token. Recheck it without invoking the repair RPC.
		if actor.RepairDatabase == nil || actor.Recheck(ctx) != 200 {
			reject(403, "Tool unavailable")
			return
		}
	} else {
		token := c.GetString("verifiedStationToken")
		if token == "" {
			reject(403, "Tool unavailable")
			return
		}
		// A nil payload selects the organization-scoped GET, never the repair POST.
		out := s.databaseAccess.DatabaseAccess(ctx, token, nil)
		if out.Status == 401 || out.Status == 403 {
			reject(403, "Tool unavailable")
			return
		}
		var rows []struct {
			AppID     string `json:"appId"`
			Installed bool   `json:"installed"`
		}
		if out.Status != 200 || json.Unmarshal(out.Data, &rows) != nil {
			reject(503, "Installation metadata unavailable")
			return
		}
		found := false
		for _, row := range rows {
			if row.Installed && row.AppID == app {
				found = true
				break
			}
		}
		if !found {
			reject(404, "Application unavailable")
			return
		}
	}
	// This is not a repair readiness check. Do not disclose grant or installation details.
	result := map[string]any{"tool": databaseRepairTool, "estimated_at": time.Now().UTC().Format(time.RFC3339Nano),
		"basis": map[string]any{"count": 1, "operation": "database_repair"}, "status": "unknown", "reason": "rate_unknown",
		"items": []any{map[string]any{"source": "resources", "unit": nil, "amount": nil}}, "points": nil}
	data, _ := json.Marshal(result)
	if actor != nil {
		actor.RecordCall(ctx)
	}
	mcprpc.Result(c.Writer, request, map[string]any{"isError": false, "structuredContent": result, "content": []any{map[string]any{"type": "text", "text": string(data)}}})
}
