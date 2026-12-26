package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

const mcpCredentialsRoot = "/studio/mcp-credentials/v1"

// mcpCredentials is the same-origin browser facade for the caller's own MCP
// keys: list, create, revoke, probe and logical delete. Every action maps to a
// single Core route; headers each action does not use are rejected.
func (s *Server) mcpCredentials(c *gin.Context) {
	r := c.Request
	token, ok := s.settingsGuard(c, r.Method == http.MethodGet)
	if !ok {
		return
	}
	id := c.Param("credential_id")
	if id != "" && !project.ValidID(id) {
		settingsFail(c, 400, "INVALID_ARGUMENT")
		return
	}
	key, revision := r.Header.Get("Idempotency-Key"), r.Header.Get("If-Match")
	hasKey, hasRevision := len(r.Header.Values("Idempotency-Key")) != 0, len(r.Header.Values("If-Match")) != 0
	route := c.FullPath()
	var action, after string
	var body []byte
	switch {
	case r.Method == http.MethodGet && route == mcpCredentialsRoot:
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(q) > 1 || hasKey || hasRevision || !emptyBody(r) {
			settingsFail(c, 400, "INVALID_ARGUMENT")
			return
		}
		if len(q) > 0 {
			v := q["after"]
			if len(v) != 1 || !project.ValidID(v[0]) {
				settingsFail(c, 400, "INVALID_ARGUMENT")
				return
			}
			after = v[0]
		}
		action = application.MCPCredentialList
	case r.Method == http.MethodPost && route == mcpCredentialsRoot:
		var in struct {
			Label    string  `json:"label"`
			ClientID *string `json:"client_id,omitempty"`
			TTLDays  int     `json:"ttl_days"`
		}
		// An omitted client_id stays omitted so Core applies its "mcp"
		// default; an explicit empty string is a client error.
		if hasRevision || !jsonBody(r, &in) || (in.ClientID != nil && *in.ClientID == "") {
			settingsFail(c, 400, "INVALID_ARGUMENT")
			return
		}
		body, _ = json.Marshal(in)
		action = application.MCPCredentialCreate
	case r.Method == http.MethodPost && (strings.HasSuffix(route, "/revoke") || strings.HasSuffix(route, "/probe") || strings.HasSuffix(route, "/secret")):
		action = application.MCPCredentialRevoke
		if strings.HasSuffix(route, "/probe") {
			action = application.MCPCredentialProbe
		} else if strings.HasSuffix(route, "/secret") {
			action = application.MCPCredentialSecret
		}
		if hasKey || ((action == application.MCPCredentialProbe || action == application.MCPCredentialSecret) && hasRevision) || (action == application.MCPCredentialRevoke && revision == "") || !jsonBody(r, &struct{}{}) {
			settingsFail(c, 400, "INVALID_ARGUMENT")
			return
		}
		body = []byte("{}")
	case r.Method == http.MethodDelete && id != "":
		if hasKey || revision == "" || !emptyBody(r) {
			settingsFail(c, 400, "INVALID_ARGUMENT")
			return
		}
		action = application.MCPCredentialDelete
	default:
		settingsFail(c, 405, "METHOD_NOT_ALLOWED")
		return
	}
	if action == application.MCPCredentialProbe {
		s.mcpCredentialProbe(c, token, id)
		return
	}
	settingsReply(c, s.station.MCPCredentials(r.Context(), token, action, id, key, revision, after, body))
}

// mcpCredentialProbe verifies the credential in Core, then counts the tool
// directory exactly as tools/list on POST /mcp assembles it (gateway tools
// plus ready Blender bridge tools). Without a gateway it never claims ok.
func (s *Server) mcpCredentialProbe(c *gin.Context, token, id string) {
	verified, out := s.station.MCPCredentialProbe(c.Request.Context(), token, id)
	if out.Status != 200 {
		settingsReply(c, out)
		return
	}
	s.mu.Lock()
	gateway := s.mcpGateway
	s.mu.Unlock()
	if gateway == nil {
		settingsFail(c, 503, "SERVICE_UNAVAILABLE")
		return
	}
	tools := s.mcpToolDirectory(gateway)
	count := len(tools)
	if count > 0 {
		count = len(mcp.LiteTools(tools))
	}
	data, _ := json.Marshal(struct {
		OK           bool   `json:"ok"`
		Status       string `json:"status"`
		CredentialID string `json:"credential_id"`
		ExpiresAt    string `json:"expires_at"`
		ToolsCount   int    `json:"tools_count"`
	}{true, "active", verified.CredentialID, verified.ExpiresAt, count})
	c.Header("X-Request-ID", out.RequestID)
	c.Data(200, "application/json", data)
}

// mcpToolDirectory is the canonical tools/list directory for a gateway.
func (s *Server) mcpToolDirectory(gateway *mcp.Gateway) []mcp.ToolDefinition {
	tools := []mcp.ToolDefinition{}
	if gateway != nil {
		tools = gateway.ListTools()
	}
	if s.databaseAccess != nil {
		tools = append(tools, resourcesBudgetDefinition(), mcp.ToolDefinition{Name: databaseRepairTool, Description: "给已安装应用补授或修复自身数据库读写权限，保留数据并验证连接。", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"appId": map[string]any{"type": "string", "minLength": 1}}, "required": []string{"appId"}, "additionalProperties": false}})
	}
	return s.withBlenderBridgeTools(tools)
}
