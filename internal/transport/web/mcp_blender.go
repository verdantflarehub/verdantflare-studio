package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopoauth"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcprpc"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

func (s *Server) blenderBridgeTarget() (string, string, bool) {
	s.mu.Lock()
	u, ok := s.blenderOrigin()
	s.mu.Unlock()
	token := os.Getenv("STUDIO_BLENDER_SERVICE_TOKEN")
	if !ok || len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return "", "", false
	}
	return u.String(), token, true
}

func (s *Server) blenderBridgeReady(tools []mcp.ToolDefinition) bool {
	if _, _, ok := s.blenderBridgeTarget(); !ok {
		return false
	}
	for _, tool := range tools {
		if mcp.BlenderBridgeTool(tool.Name) {
			return false // Never shadow a registered provider with different semantics.
		}
	}
	return true
}

func (s *Server) withBlenderBridgeTools(tools []mcp.ToolDefinition) []mcp.ToolDefinition {
	ready := s.blenderBridgeReady(tools)
	out := make([]mcp.ToolDefinition, 0, len(tools)+3)
	for _, tool := range tools {
		if !mcp.BlenderBridgeTool(tool.Name) {
			out = append(out, tool)
		}
	}
	if ready {
		out = append(out, mcp.BlenderBridgeTools()...)
	}
	return out
}

func (s *Server) callBlenderBridge(c *gin.Context, request mcprpc.Request, principal project.Principal, name string, raw []byte) {
	reject := func(status int, message string) { mcprpc.Reject(c.Writer, c.Request, request, status, -32603, message) }
	args, err := mcp.BlenderBridgeArguments(name, raw)
	if err != nil {
		mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Invalid Blender tool parameters")
		return
	}
	s.mu.Lock()
	gateway := s.mcpGateway
	s.mu.Unlock()
	var registered []mcp.ToolDefinition
	if gateway != nil {
		registered = gateway.ListTools()
	}
	if !s.blenderBridgeReady(registered) {
		reject(503, "Blender bridge unavailable")
		return
	}
	target, serviceToken, _ := s.blenderBridgeTarget()
	site := desktopoauth.CurrentSiteActor(c.Request.Context())
	var recheck func() int
	if site != nil {
		if site.UserID != principal.SubjectID || site.OrganizationID != principal.OrganizationID {
			reject(403, "Blender identity verification failed")
			return
		}
		recheck = func() int {
			status := site.Recheck(c.Request.Context())
			if status == 401 {
				c.Header("WWW-Authenticate", `Bearer error="invalid_token", resource_metadata="`+s.origin+"/.well-known/oauth-protected-resource"+c.Request.URL.Path+`"`)
			}
			if status == 429 {
				c.Header("Retry-After", "1")
			}
			return status
		}
	} else {
		userToken := c.GetString("verifiedStationToken")
		actor, status := s.station.DashboardActor(c.Request.Context(), userToken, principal.RequestID)
		if status != 200 || actor.UserID != principal.SubjectID || actor.OrganizationID != principal.OrganizationID {
			if status == 200 {
				status = 403
			}
			reject(status, "Blender identity verification failed")
			return
		}
		recheck = func() int {
			current, code := s.station.DashboardActor(c.Request.Context(), userToken, principal.RequestID)
			if code != 200 {
				return code
			}
			if current != actor {
				return 403
			}
			return 200
		}
	}
	guard := func() (int, error) {
		if code := recheck(); code != 200 {
			return code, errors.New("Blender identity verification failed")
		}
		u, token, ok := s.blenderBridgeTarget()
		if !ok || u != target || token != serviceToken {
			return 503, errors.New("Blender service binding changed")
		}
		return 200, nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy, transport.DisableCompression = nil, true
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	exchange := func(path string, payload []byte) ([]byte, int, error) {
		if code, err := guard(); err != nil {
			return nil, code, err
		}
		u, err := url.Parse(target)
		if err != nil || len(payload) > 1<<20 {
			return nil, 400, errors.New("Invalid Blender request")
		}
		u.Path = path
		method := http.MethodPost
		if payload == nil {
			method = http.MethodGet
		}
		r, err := http.NewRequestWithContext(c.Request.Context(), method, u.String(), bytes.NewReader(payload))
		if err != nil {
			return nil, 400, errors.New("Invalid Blender request")
		}
		r.Header.Set("Authorization", "Bearer "+serviceToken)
		r.Header.Set("X-User-Id", principal.SubjectID)
		r.Header.Set("X-Organization-Id", principal.OrganizationID)
		r.Header.Set("X-Request-Id", principal.RequestID)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Accept-Encoding", "identity")
		resp, wireErr := client.Do(r)
		var body []byte
		code := 502
		if resp != nil {
			code = resp.StatusCode
			body, err = io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
			resp.Body.Close()
		}
		// Revalidate even after transport errors; never disclose an already-read
		// result after revocation, a changed provider or a changed Station session.
		if code, guardErr := guard(); guardErr != nil {
			return nil, code, guardErr
		}
		if wireErr != nil || resp == nil || err != nil || len(body) > 4<<20 {
			return nil, 502, errors.New("Blender response unavailable")
		}
		mt, _, mimeErr := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if len(resp.Header.Values("Content-Type")) != 1 || mimeErr != nil || mt != "application/json" || resp.Header.Get("Content-Encoding") != "" {
			return nil, 502, errors.New("Invalid Blender response")
		}
		if _, err := strictjson.ReadValue(bytes.NewReader(body), 4<<20); err != nil {
			return nil, 502, errors.New("Invalid Blender JSON response")
		}
		if code != 200 {
			if code != 400 && code != 401 && code != 403 && code != 404 && code != 409 && code != 503 {
				code = 502
			}
			return nil, code, blenderBridgeRefusal(body)
		}
		return body, 200, nil
	}
	rpc := func(alias, method string, params any) (json.RawMessage, int, error) {
		payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": principal.RequestID, "method": method, "params": params})
		if err != nil {
			return nil, 400, errors.New("Invalid Blender parameters")
		}
		body, code, err := exchange("/internal/mcp/"+alias, payload)
		if err != nil {
			return nil, code, err
		}
		var envelope map[string]json.RawMessage
		if json.Unmarshal(body, &envelope) != nil || len(envelope) != 3 {
			return nil, 502, errors.New("Invalid Blender RPC response")
		}
		var protocol, id string
		if json.Unmarshal(envelope["jsonrpc"], &protocol) != nil || protocol != "2.0" || json.Unmarshal(envelope["id"], &id) != nil || id != principal.RequestID || len(envelope["result"]) == 0 || bytes.Equal(envelope["result"], []byte("null")) {
			return nil, 502, errors.New("Invalid Blender RPC response")
		}
		return envelope["result"], 200, nil
	}
	quote := name == "blender.budget"
	quoteTarget, _ := args["tool"].(string)
	if quote {
		if quoteTarget == "blender.instances" {
			if code, err := guard(); err != nil {
				reject(code, err.Error())
				return
			}
			blenderBridgeResult(c, request, mcp.BlenderDiscoveryQuote(quoteTarget, ""))
			return
		}
		args = args["arguments"].(map[string]any)
	}
	if name == "blender.instances" {
		body, code, err := exchange("/internal/instances", nil)
		if err != nil {
			reject(code, err.Error())
			return
		}
		var list struct {
			SchemaVersion int              `json:"schema_version"`
			Instances     []map[string]any `json:"instances"`
		}
		if json.Unmarshal(body, &list) != nil || list.SchemaVersion != 1 || list.Instances == nil || len(list.Instances) > 256 {
			reject(502, "Invalid Blender instance directory")
			return
		}
		items := make([]map[string]string, 0, len(list.Instances))
		seen := map[string]bool{}
		for _, item := range list.Instances {
			entry := map[string]string{}
			for _, key := range []string{"alias", "instance_id", "name", "project_id", "access", "status"} {
				value, ok := item[key].(string)
				if !ok || value == "" || len(value) > 256 {
					reject(502, "Invalid Blender instance directory")
					return
				}
				entry[key] = value
			}
			if _, err := mcp.BlenderBridgeArguments("blender.tools", mustBridgeJSON(map[string]string{"instance_alias": entry["alias"]})); err != nil || seen[entry["alias"]] || !blenderBridgeID(entry["instance_id"]) || !blenderBridgeID(entry["project_id"]) || (entry["access"] != "read" && entry["access"] != "edit") {
				reject(502, "Invalid Blender instance directory")
				return
			}
			seen[entry["alias"]] = true
			items = append(items, entry)
		}
		blenderBridgeResult(c, request, map[string]any{"instances": items})
		return
	}
	alias := args["instance_alias"].(string)
	initialized, code, err := rpc(alias, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "verdantflare-studio", "version": "1.0.0"}})
	if err != nil {
		reject(code, err.Error())
		return
	}
	var identity struct {
		ServerInfo struct {
			Name, Version string
		} `json:"serverInfo"`
	}
	if json.Unmarshal(initialized, &identity) != nil || identity.ServerInfo.Name != "verdantflare-blender-"+alias {
		reject(502, "Blender instance identity mismatch")
		return
	}
	directory, code, err := rpc(alias, "tools/list", map[string]any{})
	if err != nil {
		reject(code, err.Error())
		return
	}
	tools, err := mcp.BlenderBridgeDirectory(directory, identity.ServerInfo.Version)
	if err != nil {
		reject(502, "Invalid Blender tool directory")
		return
	}
	if quote && quoteTarget == "blender.tools" {
		blenderBridgeResult(c, request, mcp.BlenderDiscoveryQuote(quoteTarget, alias))
		return
	}
	if name == "blender.tools" {
		blenderBridgeResult(c, request, map[string]any{"instance_alias": alias, "tools": tools})
		return
	}
	originalName := args["tool_name"].(string)
	original := mustBridgeJSON(args["arguments"])
	if quote {
		original = mustBridgeJSON(map[string]any{"tool": originalName, "arguments": args["arguments"]})
		originalName = "blender.budget"
	}
	if mcp.BlenderBridgeOriginalArguments(tools, originalName, original) != nil {
		mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Invalid Blender instance tool parameters")
		return
	}
	result, code, err := rpc(alias, "tools/call", map[string]any{"name": originalName, "arguments": json.RawMessage(original)})
	if err != nil {
		reject(code, err.Error())
		return
	}
	if quote {
		result, err = mcp.BlenderQuoteResult(result, args["tool_name"].(string), alias)
		if err != nil {
			reject(502, "Invalid Blender quote")
			return
		}
	}
	var resultShape struct {
		Content []json.RawMessage `json:"content"`
		IsError *bool             `json:"isError"`
	}
	if json.Unmarshal(result, &resultShape) != nil || len(resultShape.Content) == 0 || resultShape.IsError == nil {
		reject(502, "Invalid Blender tool result")
		return
	}
	// Keep the original MCP content and isError, including recoverable business
	// failures. A 200 envelope is never rewritten into a successful operation.
	if site != nil && !*resultShape.IsError {
		site.RecordCall(c.Request.Context())
	}
	c.Status(200)
	mcprpc.Result(c.Writer, request, result)
}

func blenderBridgeID(value string) bool {
	// Existing Blender declarations accept canonical UUIDs of any version.
	// Do not apply Project's newer UUIDv7-only creation contract to this list.
	id, err := uuid.Parse(value)
	return err == nil && id.String() == value
}

func blenderBridgeRefusal(raw []byte) error {
	var body struct {
		Code  string `json:"code"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil {
		for _, value := range []string{body.Code, body.Error.Message} {
			if value == "" || len(value) > 80 {
				continue
			}
			safe := true
			for _, ch := range value {
				if (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && ch != '_' {
					safe = false
				}
			}
			if safe {
				return errors.New(value)
			}
		}
	}
	return errors.New("Blender service refused request")
}

func mustBridgeJSON(value any) []byte {
	data, _ := json.Marshal(value) // Inputs are already bounded JSON values.
	return data
}

func blenderBridgeResult(c *gin.Context, request mcprpc.Request, value any) {
	if site := desktopoauth.CurrentSiteActor(c.Request.Context()); site != nil {
		site.RecordCall(c.Request.Context())
	}
	text := string(mustBridgeJSON(value))
	mcprpc.Result(c.Writer, request, map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": false})
}
