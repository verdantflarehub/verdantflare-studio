package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
	"github.com/verdantflarehub/verdantflare-studio/internal/videotitle"
)

// The upstream and credential are server configuration, never caller-controlled.
type VideoConfig struct{ URL, Token string }

var videoRead = regexp.MustCompile(`^/(api/(dashboard|capabilities|model-catalog|mcp/status|models|models/[a-z0-9-]+/instances(/[a-zA-Z0-9._-]+(/gpus/[a-zA-Z0-9._:-]+)?)?|tasks/[a-zA-Z0-9_-]+(/(thumbnail|content))?)|artifacts/[a-zA-Z0-9_-]+/content)$`)
var videoWrite = regexp.MustCompile(`^/api/(tasks|tasks/cleanup|tasks/[a-zA-Z0-9_-]+/(result|title|delete|content-rating)|artifacts/import)$`)
var videoTask = regexp.MustCompile(`^/dashboard/tasks/[a-zA-Z0-9_-]+$`)
var videoFrontendAsset = regexp.MustCompile(`^/dashboard/frontend/assets/[a-zA-Z0-9_-]+\.(js|css)$`)
var videoMemberRead = regexp.MustCompile(`^/api/higgsfield/(projects|capabilities|assets|assets/vfa1_[a-f0-9-]{36}/thumbnail|tasks|tasks/[a-zA-Z0-9_-]+(/(thumbnail|content))?)$`)
var videoMemberWrite = regexp.MustCompile(`^/api/higgsfield/(preflight|tasks|attempt|assets/bind|imports/(prepare|chunk|status|commit)|tasks/[a-zA-Z0-9_-]+/result)$`)
var videoFilmPath = regexp.MustCompile(`^/api/(higgsfield/)?tasks/[a-zA-Z0-9_-]+/content$`)
var videoImmutableMedia = regexp.MustCompile(`^/(api/tasks/[a-zA-Z0-9_-]+/thumbnail|artifacts/[a-zA-Z0-9_-]+/content)$`)

func videoStatic(path string) bool {
	if path == "/dashboard" || videoTask.MatchString(path) || videoFrontendAsset.MatchString(path) {
		return true
	}
	switch path {
	case "/dashboard/frontend/higgsfield-member.js", "/dashboard/frontend/higgsfield-member.css":
		return true
	case "/dashboard/static/model-catalog.js", "/dashboard/static/model-catalog.css", "/dashboard/frontend/model-catalog.js", "/dashboard/frontend/model-catalog.css":
		return true
	case "/dashboard/static/dashboard.css", "/dashboard/static/dashboard.js", "/dashboard/static/resources.js", "/dashboard/static/task-detail.js", "/dashboard/static/studio-embed.js", "/dashboard/static/studio-theme.css":
		return true
	case "/dashboard/frontend/dashboard.css", "/dashboard/frontend/dashboard.js", "/dashboard/frontend/resources.js", "/dashboard/frontend/task-detail.js", "/dashboard/frontend/studio-embed.js", "/dashboard/frontend/studio-theme.css":
		return true
	}
	return false
}
func (s *Server) video(c *gin.Context, cfg VideoConfig) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	path := c.Param("path")
	static := c.Request.Method == "GET" && videoStatic(path)
	isReadMethod := c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead
	film := isReadMethod && videoFilmPath.MatchString(path)
	immutableMedia := isReadMethod && videoImmutableMedia.MatchString(path)
	member := (isReadMethod && videoMemberRead.MatchString(path)) || (c.Request.Method == "POST" && videoMemberWrite.MatchString(path))
	if !static && !member && !film && !immutableMedia && !(c.Request.Method == "GET" && videoRead.MatchString(path)) && !(c.Request.Method == "POST" && videoWrite.MatchString(path)) {
		c.Status(404)
		return
	}
	if strings.Contains(c.Request.URL.EscapedPath(), "%") {
		c.Status(404)
		return
	}
	var principal project.Principal
	if !static {
		if (c.GetHeader("Origin") != "" && c.GetHeader("Origin") != s.origin) || c.GetHeader("Sec-Fetch-Site") == "cross-site" || (c.Request.Method == "POST" && c.GetHeader("Origin") != s.origin) {
			c.Status(403)
			return
		}
		// Never fall back to a browser session for a credentialed API client.
		if len(c.Request.Header.Values("Authorization")) != 0 {
			if immutableMedia || film {
				c.Status(http.StatusGone)
			} else {
				c.Status(http.StatusBadRequest)
			}
			return
		}
		sid, _ := c.Cookie(cookieName)
		token, valid := s.getSession(c.Request.Context(), sid)
		if !valid {
			c.Status(401)
			return
		}
		cachedAuth, hasCached := mcpAuthEntry{}, false
		if immutableMedia && !strings.HasSuffix(path, "/thumbnail") {
			cachedAuth, hasCached = s.getCachedMCPAuth(token)
		}
		if hasCached && cachedAuth.hasPrincipal {
			if !cachedAuth.admin && !member {
				c.Status(403)
				return
			}
			principal = cachedAuth.principal
			principal.RequestID = uuid.Must(uuid.NewV7()).String()
		} else {
			auth := s.station.Call(c.Request.Context(), token, application.Request{Path: "me", Method: "GET"})
			if auth.Status != 200 {
				s.evictCachedMCPAuth(token)
				c.Status(auth.Status)
				return
			}
			var identity struct {
				Roles []string `json:"roles"`
			}
			_ = json.Unmarshal(auth.Data, &identity)
			admin := false
			for _, role := range identity.Roles {
				if role == "admin" {
					admin = true
				}
			}
			if !admin && !member {
				s.setCachedMCPAuth(token, admin, nil)
				c.Status(403)
				return
			}
			var status int
			principal, status = s.station.Principal(c.Request.Context(), token, uuid.Must(uuid.NewV7()).String())
			if status != 200 {
				s.evictCachedMCPAuth(token)
				c.Status(status)
				return
			}
			s.setCachedMCPAuth(token, admin, &principal)
		}
	}
	if path == "/api/artifacts/import" || strings.HasPrefix(path, "/api/higgsfield/imports/") {
		c.JSON(http.StatusGone, gin.H{"error": "artifact_id_required", "code": "ARTIFACT_ID_REQUIRED"})
		return
	}
	upstream, err := url.Parse(cfg.URL)
	if err != nil || upstream.Host == "" || (upstream.Scheme != "http" && upstream.Scheme != "https") || upstream.User != nil || cfg.Token == "" {
		c.Status(503)
		return
	}
	upstream.Path = strings.TrimRight(upstream.Path, "/") + path
	upstream.RawQuery = c.Request.URL.RawQuery
	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, upstream.String(), http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		c.Status(400)
		return
	}
	if !static {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		req.Header.Set("X-User-Id", principal.SubjectID)
		req.Header.Set("X-Organization-Id", principal.OrganizationID)
		req.Header.Set("X-Request-Id", principal.RequestID)
		if c.GetHeader("X-VF-Include-NSFW") == "1" {
			req.Header.Set("X-VF-Include-NSFW", "1")
		}
	}
	if film {
		if s.mcpGateway == nil {
			c.Status(503)
			return
		}
		s.memberFilm(c, req, principal, s.mcpGateway)
		return
	}
	if c.Request.Method == "POST" {
		if path == "/api/tasks" || path == "/api/higgsfield/tasks" || path == "/api/higgsfield/preflight" || path == "/api/higgsfield/assets/bind" || path == "/api/higgsfield/attempt" {
			body, readErr := strictjson.ReadValue(req.Body, 65536)
			if readErr != nil || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || !validVideoRequest(path, body) {
				c.Status(400)
				return
			}
			req.Body = io.NopCloser(bytes.NewReader(body))
			req.ContentLength = int64(len(body))
		}
		if strings.HasSuffix(path, "/title") {
			body, readErr := io.ReadAll(req.Body)
			if readErr != nil || c.Request.URL.RawQuery != "" || !videotitle.ValidBody(body) {
				c.Status(400)
				return
			}
			req.Body = io.NopCloser(bytes.NewReader(body))
			req.ContentLength = int64(len(body))
		}
		if strings.Split(c.GetHeader("Content-Type"), ";")[0] != "application/json" {
			c.Status(415)
			return
		}
		req.Header.Set("Content-Type", "application/json")
	}
	if value := c.GetHeader("Range"); value != "" {
		req.Header.Set("Range", value)
	}
	if immutableMedia {
		if value := c.GetHeader("If-None-Match"); value != "" {
			req.Header.Set("If-None-Match", value)
		}
		if value := c.GetHeader("If-Range"); value != "" {
			req.Header.Set("If-Range", value)
		}
	}
	resp, err := s.proxyClient().Do(req)
	if err != nil {
		c.Status(502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 && !(immutableMedia && resp.StatusCode == http.StatusNotModified) {
		c.Status(502)
		return
	}
	if resp.StatusCode >= 500 {
		// Video owns channel-error sanitization. Preserve its bounded public
		// envelope, never an arbitrary provider response or proxy error page.
		if !static && writeVideoChannelError(c, resp) {
			return
		}
		c.Status(502)
		return
	}
	for _, key := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Content-Disposition", "ETag"} {
		if v := resp.Header.Get(key); v != "" {
			c.Header(key, v)
		}
	}
	if immutableMedia && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent || resp.StatusCode == http.StatusNotModified) {
		if cc := resp.Header.Get("Cache-Control"); strings.Contains(strings.ToLower(cc), "no-store") {
			c.Header("Cache-Control", "private, no-store")
		} else if cc != "" {
			c.Header("Cache-Control", cc)
		} else {
			c.Header("Cache-Control", "private, max-age=2592000, immutable")
		}
	}
	if static {
		// Bind embedding explicitly to the configured Studio origin. Scripts
		// still use the isolated postMessage bridge; the sandbox is unchanged.
		c.Header("Content-Security-Policy", "default-src 'none'; script-src "+s.origin+"; style-src "+s.origin+" 'unsafe-inline'; img-src blob: data:; media-src blob:; connect-src 'none'; frame-ancestors "+s.origin+"; base-uri 'none'; form-action 'none'")
	}
	c.Status(resp.StatusCode)
	if resp.StatusCode == http.StatusNotModified || c.Request.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(c.Writer, resp.Body)
}

// Validate the management form before forwarding its JSON to Video.
// The workflow adapter owns the model-specific parameter schema.
func validVideoRequest(path string, body []byte) bool {
	var args map[string]json.RawMessage
	if json.Unmarshal(body, &args) != nil || args == nil {
		return false
	}
	if path == "/api/higgsfield/assets/bind" || path == "/api/higgsfield/attempt" {
		var fields map[string]string
		if json.Unmarshal(body, &fields) != nil || !project.ValidID(fields["project_id"]) {
			return false
		}
		if path == "/api/higgsfield/attempt" {
			return len(fields) == 2 && len(fields["idempotency_key"]) > 0 && len(fields["idempotency_key"]) <= 128
		}
		id, ok := strings.CutPrefix(fields["artifact_id"], "vfa1_")
		return len(fields) == 3 && ok && project.ValidID(id) && (fields["kind"] == "image" || fields["kind"] == "video")
	}
	for key, value := range args {
		switch key {
		case "project_id", "idempotency_key", "title", "model", "route", "prompt", "duration_seconds", "aspect_ratio", "quality_profile", "mode", "resolution", "channel_account_id":
			if value[0] == '{' || value[0] == '[' {
				return false
			}
		case "postprocess":
			var stages map[string]map[string]string
			if json.Unmarshal(value, &stages) != nil {
				return false
			}
			for stage, params := range stages {
				switch stage {
				case "interpolate":
					if len(params) != 1 || params["profile"] != "rife_2x" {
						return false
					}
				case "regenerate_2k":
					for k, v := range params {
						if !(k == "profile" && v == "open_h3_2k_ic" || k == "grid_mode" && (v == "budget_1440p" || v == "exact_2x")) {
							return false
						}
					}
				default:
					return false
				}
			}
		case "workflow_params":
			if string(value) == "null" {
				continue
			}
			var model string
			var slots map[string]any
			if json.Unmarshal(args["model"], &model) != nil || !strings.HasPrefix(model, "comfyui:") || json.Unmarshal(value, &slots) != nil {
				return false
			}
			for k, v := range slots {
				switch x := v.(type) {
				case bool, float64:
				case string:
					if strings.Contains(x, "://") || strings.HasPrefix(x, "data:") || strings.HasPrefix(x, "art_") {
						return false
					}
				default:
					return false
				}
				switch strings.ToLower(k) {
				case "content_ref", "source_url", "url", "content_base64", "base64", "bytes", "file_path", "download_path":
					return false
				}
			}
		case "references":
			var refs map[string][]map[string]string
			if json.Unmarshal(value, &refs) != nil || refs == nil {
				return false
			}
			for kind, items := range refs {
				if items == nil || kind != "images" && kind != "videos" && kind != "audios" {
					return false
				}
				for _, item := range items {
					id, ok := strings.CutPrefix(item["artifact_id"], "vfa1_")
					if len(item) != 2 || !ok || !project.ValidID(id) || strings.TrimSpace(item["purpose"]) == "" {
						return false
					}
				}
			}
		default:
			return false
		}
	}
	return true
}
