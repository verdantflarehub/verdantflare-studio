package web

import (
	"encoding/json"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopoauth"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcprpc"
)

const databaseRepairTool = "resources.repair_app_database"

func (s *Server) SetMCPGateway(gw *mcp.Gateway) { s.mu.Lock(); defer s.mu.Unlock(); s.mcpGateway = gw }

func (s *Server) mcpHandler(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	// Unconditionally strip X-VF-Include-NSFW on MCP routes so MCP never exposes NSFW content.
	c.Request.Header.Del("X-VF-Include-NSFW")
	var empty mcprpc.Request
	mt, _, e := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if e != nil || mt != "application/json" || c.Request.URL.RawQuery != "" || c.GetHeader("Content-Encoding") != "" {
		mcprpc.Reject(c.Writer, c.Request, empty, 400, -32600, "Invalid request")
		return
	}
	principal, ok := s.authenticateMCP(c)
	if !ok {
		return
	}
	request, e := mcprpc.Decode(c.Request.Body)
	if e != nil {
		mcprpc.Reject(c.Writer, c.Request, empty, 400, -32700, "Invalid JSON-RPC request")
		return
	}
	s.mu.Lock()
	gateway := s.mcpGateway
	s.mu.Unlock()
	actor := desktopoauth.CurrentSiteActor(c.Request.Context())
	directoryTools := func() []mcp.ToolDefinition {
		tools := s.mcpToolDirectory(gateway)
		if actor != nil {
			return mcp.SiteTools(tools)
		}
		if s.upgrades != nil && c.GetBool("verifiedAppManager") && c.GetString("verifiedStationToken") != "" {
			tools = append(tools, upgradeTool())
		}
		return tools
	}
	modern, valid := mcp.DirectoryVersion(c.Request.Header.Values(mcp.DirectoryHeader))
	if !valid {
		mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Unsupported directory version")
		return
	}
	profiles := c.Request.Header.Values("X-VF-MCP-Tool-Names")
	if len(profiles) > 1 || (len(profiles) == 1 && profiles[0] != mcp.PortableToolNameProfile) {
		mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Unsupported tool-name profile")
		return
	}
	portable := len(profiles) == 1
	standard := c.Request.URL.Path == "/mcp" && !portable
	catalog := c.Request.Header.Values("X-VF-MCP-Tool-Catalog")
	if len(catalog) > 1 || len(catalog) == 1 && (!standard || catalog[0] != "full") {
		mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Unsupported tool catalog")
		return
	}
	lite := standard && len(catalog) == 0
	var directory mcp.PortableToolDirectory
	var meta map[string]any
	instructions := mcp.CreationModes + "\n" + mcp.ProjectArchiveInstructions
	if lite {
		instructions += " Use studio.discover_tools to find additional Studio tools and exact schemas, then studio.invoke_tool with name and arguments. Check before running writes or paid operations."
	}
	if portable {
		directory, e = mcp.PortableTools(mcp.BusinessDirectory(mcp.WithDirectorMarker(directoryTools()), modern))
		if e != nil {
			mcprpc.Reject(c.Writer, c.Request, request, 503, -32001, "Tool-name profile unavailable")
			return
		}
		meta = map[string]any{mcp.ToolNameProfileKey: mcp.PortableToolNameProfile}
		instructions += "\nUse the loaded tool marked 'VF canonical tool: <canonical name>.' when a skill names that canonical operation. Never guess aliases or change arguments."
	}
	if mcprpc.CommonWithMetadata(c.Writer, request, "verdantflare-studio", "0.1.0", instructions, meta) {
		return
	}
	switch request.Method {
	case "tools/list":
		if len(request.ID) == 0 {
			mcprpc.Reject(c.Writer, c.Request, request, 400, -32600, "Request ID required")
			return
		}
		tools := mcp.WithDirectorMarker(directoryTools())
		if lite && len(tools) > 0 {
			tools = mcp.LiteCatalog(tools, actor != nil)
		}
		if portable {
			mcprpc.Result(c.Writer, request, map[string]any{"tools": directory.Tools, "_meta": map[string]any{mcp.ToolNameProfileKey: mcp.PortableToolNameProfile, mcp.ToolNameDigestKey: directory.Digest}})
			return
		}
		mcprpc.Result(c.Writer, request, map[string]any{"tools": mcp.BusinessDirectory(tools, modern)})
	case "tools/call":
		name, args, raw, e := request.Call()
		if e != nil {
			mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Invalid tool parameters")
			return
		}
		if portable {
			canonical, ok := directory.Canonical[name]
			if !ok {
				mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Unknown tool name for selected profile")
				return
			}
			name = canonical
		}
		var expectation map[string]any
		var directorTake string
		if standard && (name == mcp.DiscoverTools || name == mcp.InvokeTool) {
			catalog := mcp.SiteTools(directoryTools())
			if actor == nil && s.upgrades != nil && c.GetBool("verifiedAppManager") && c.GetString("verifiedStationToken") != "" {
				catalog = append(catalog, upgradeTool())
			}
			if name == mcp.DiscoverTools {
				result, err := mcp.DiscoverCatalog(mcp.BusinessDirectory(mcp.WithDirectorMarker(catalog), modern), args, lite && actor != nil)
				if err != nil {
					mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Invalid discovery filters")
					return
				}
				if actor != nil {
					actor.RecordCall(c.Request.Context())
				}
				mcprpc.Result(c.Writer, request, result)
				return
			}
			if take, present := args[mcp.DirectorTake]; present {
				if !lite || actor == nil {
					mcprpc.Reject(c.Writer, c.Request, request, 403, -32602, "Director handoff requires the Studio site entry")
					return
				}
				directorTake, _ = take.(string)
			}
			if pre, present := args[mcp.DirectorExpectation]; present {
				if !lite || actor == nil {
					mcprpc.Reject(c.Writer, c.Request, request, 403, -32602, "Director comparison requires the Studio site entry")
					return
				}
				expectation, _ = pre.(map[string]any)
			}
			name, args, raw, e = mcp.UnwrapInvocation(catalog, args)
			if e == mcp.ErrBudgetTargetNotFound {
				mcprpc.Reject(c.Writer, c.Request, request, 404, -32602, e.Error())
				return
			}
			_, unsupported := e.(mcp.UnsupportedControl)
			if unsupported || e == mcp.ErrNatureFrame || e == mcp.ErrInvalidMediaArguments {
				mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, e.Error())
				return
			}
			if e != nil {
				mcprpc.Reject(c.Writer, c.Request, request, 403, -32602, "Tool unavailable or malformed invocation")
				return
			}
		} else if mcp.IsBusinessAlias(name) {
			name = mcp.ResolveBusinessName(name, directoryTools())
			if name == "" {
				mcprpc.Reject(c.Writer, c.Request, request, 403, -32602, "Tool unavailable")
				return
			}
		} else if !portable && mcp.IsMusicRename(name) {
			name = mcp.ResolveMusicName(name, directoryTools())
			if name == "" {
				mcprpc.Reject(c.Writer, c.Request, request, 403, -32602, "Tool unavailable")
				return
			}
		}
		if !mcp.PublicTool(name) {
			mcprpc.Reject(c.Writer, c.Request, request, 404, -32602, "tool_not_found")
			return
		}
		if actor != nil {
			found := false
			visible := directoryTools()
			for _, tool := range visible {
				if name == tool.Name {
					found = true
					break
				}
			}
			if found && !mcp.BudgetTargetVisible(visible, name, args) {
				mcprpc.Reject(c.Writer, c.Request, request, 404, -32602, mcp.ErrBudgetTargetNotFound.Error())
				return
			}
			if !found {
				mcprpc.Reject(c.Writer, c.Request, request, 403, -32602, "Tool unavailable")
				return
			}
		}
		// GetHeader would make an explicitly empty project indistinguishable
		// from an absent header. Check after resolving portable/lite names.
		if (name == "project.creation_space" || mcp.HasMediaScope(name, args)) && len(c.Request.Header.Values("X-Project-Id")) != 0 {
			mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Unexpected project header")
			return
		}
		if name == databaseRepairTool && s.databaseAccess == nil {
			mcprpc.Reject(c.Writer, c.Request, request, 403, -32602, "Tool unavailable")
			return
		}
		if field := mcp.BudgetControlField(name, args); field != "" {
			mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, mcp.UnsupportedControl(field).Error())
			return
		}
		usage := mcp.DirectorMarker(request.Params, name, args)
		defer func() { usage.Record(c.Request.Context(), principal, name, c.Writer.Status()) }()
		if mcp.IsShotFallback(name, args) {
			mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "Reserved shot key: use video.production_shoot for the original attempt. Do not change the key or use reference fallback.")
			return
		}
		if name == upgradeName {
			if actor != nil || s.upgrades == nil || !c.GetBool("verifiedAppManager") || c.GetString("verifiedStationToken") == "" {
				mcprpc.Reject(c.Writer, c.Request, request, 403, -32602, "Station management permission required")
				return
			}
			result := callUpgrade(c.Request.Context(), s.upgrades, c.GetString("verifiedStationToken"), raw)
			mcprpc.Result(c.Writer, request, result)
			return
		}
		if name == databaseRepairTool && s.databaseAccess != nil {
			app, ok := args["appId"].(string)
			if !ok || app == "" || len(args) != 1 {
				mcprpc.Reject(c.Writer, c.Request, request, 400, -32602, "appId required")
				return
			}
			var data []byte
			var code int
			if actor != nil {
				if actor.RepairDatabase != nil {
					data, code, _ = actor.RepairDatabase(c.Request.Context(), app)
				}
			} else {
				input, _ := json.Marshal(map[string]string{"appId": app})
				out := s.databaseAccess.DatabaseAccess(c.Request.Context(), c.GetString("verifiedStationToken"), input)
				data, code = out.Data, out.Status
			}
			var result struct {
				Status  string `json:"status"`
				Message string `json:"message"`
				AppID   string `json:"appId"`
			}
			_ = json.Unmarshal(data, &result)
			failed := code != 200 || result.Status != "verified" || result.AppID != app
			message := "数据库读写已验证 " + app
			if failed {
				message = result.Message
				if message == "" {
					message = "数据库授权或读写验证失败"
				}
			}
			if !failed && actor != nil {
				actor.RecordCall(c.Request.Context())
			}
			mcprpc.Result(c.Writer, request, map[string]any{"isError": failed, "content": []any{map[string]any{"type": "text", "text": message}}})
			return
		}
		if mcp.BlenderBridgeTool(name) {
			s.callBlenderBridge(c, request, principal, name, raw)
			return
		}
		if gateway == nil {
			mcprpc.Reject(c.Writer, c.Request, request, 503, -32001, "Service discovery unavailable")
			return
		}
		var responseWindow time.Duration
		switch name {
		case "music.generate", "music3.generate", "acestep.generate", "uvr5.separate", "rvc.convert", "yue2.generate", "worldmirror.reconstruct", "world3dgs.reconstruct", "worlddlss5.enhance", "videolipsync.sync", "tela.render", "h3charswap.swap", "h3motion.transfer", "videoh3.generate", "videoh3.regenerate2k", "videoh3.interpolate", "videoh3.depth":
			responseWindow = mcp.MusicGenerateTimeout + time.Minute
		case "image.faceswap", "facefusion.swap":
			responseWindow = mcp.ImageFaceSwapTimeout + 30*time.Second
		case "image.upscale", "imagesr.upscale", "imagemoss.generate", "indextts2.synthesize", "cosyvoice3.synthesize":
			responseWindow = mcp.ImageWaitTimeout + 30*time.Second
		}
		if responseWindow > 0 {
			if http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(responseWindow)) != nil {
				mcprpc.Reject(c.Writer, c.Request, request, 503, -32001, "Long-running response unavailable")
				return
			}
		}
		ctx := mcp.WithProjectAuthority(c.Request.Context(), principal, c.GetBool("verifiedOrgAdmin"))
		if actor != nil {
			ctx = mcp.WithSiteOAuth(ctx)
		}
		result, status, e := usage.DispatchProject(name, args, func(op string, data map[string]any) (any, int, error) {
			return gateway.CallVerified(ctx, op, data, principal, c.GetHeader("X-Project-Id"))
		})
		if e != nil {
			mcprpc.Reject(c.Writer, c.Request, request, status, -32603, e.Error())
			return
		}
		if status == 200 && application.TryonResultTool(name) {
			result = application.FilterTryonMCPResults(c.Request.Context(), principal, name, args, result, gateway, s.readMCPImageResult)
		}
		if actor != nil && status == 200 {
			body, _ := result.(map[string]any)
			if failed, present := body["isError"]; !present || failed == false {
				if lite && name == "project.list" && args["include_creation_groups"] == true {
					result = usage.WithCreateHint(result, directoryTools())
				}
				if lite && (name == "video.production_shoot" || name == "project.production_read" || name == "video.status" || name == "video.result") {
					result = mcp.AddShotLink(actor.Resource, name, args, result)
				} else if lite && name == "project.skill_guide" {
					result = mcp.AddDirectorGuide(args, result)
				} else if lite && name == "project.production_apply" && args["action"] == "rehearse" {
					result = mcp.ReviewRehearsal(args, expectation, result)
				}
				actor.RecordCall(ctx)
			}
		}
		if directorTake != "" && name == "artifact.read" {
			result = mcp.DirectorTakeReply(directorTake, args, result)
		}
		c.Status(status)
		mcprpc.Result(c.Writer, request, result)
	default:
		mcprpc.Reject(c.Writer, c.Request, request, 404, -32601, "Method not found")
	}
}
