package web

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
)

// The upstream and credential are server configuration, never caller-controlled.
type ImageConfig struct{ URL, Token string }

var imageRead = regexp.MustCompile(`^/(api/(tasks|tasks/[a-zA-Z0-9_-]+|tasks/stats|mcp/status|sr/(status|tasks|tasks/[a-zA-Z0-9_-]+))|artifacts/[a-zA-Z0-9_-]+/(content|thumbnail))$`)
var imageWrite = regexp.MustCompile(`^/api/(tasks|tasks/cleanup|tasks/[a-zA-Z0-9_-]+/(title|delete|content-rating)|artifacts/upload|sr/(tasks|upload))$`)
var imageContent = regexp.MustCompile(`^/artifacts/art-[0-9a-f]{16}/content$`)
var imageImmutableMedia = regexp.MustCompile(`^/artifacts/[a-zA-Z0-9_-]+/(content|thumbnail)$`)
var imageSrTaskStatic = regexp.MustCompile(`^/(?:image/)?sr/tasks/[a-zA-Z0-9_-]+$`)

func imageStatic(path string) bool {
	if path == "/dashboard" || path == "/dashboard/" || path == "/image/dashboard" || path == "/image/dashboard/" {
		return true
	}
	if path == "/sr" || path == "/sr/" || path == "/sr/new" || path == "/image/sr" || path == "/image/sr/" || path == "/image/sr/new" || imageSrTaskStatic.MatchString(path) {
		return true
	}
	switch path {
	case "/dashboard/static/dashboard.css", "/dashboard/static/dashboard.js",
		"/sr/static/sr.css", "/sr/static/sr.js",
		"/image/sr/static/sr.css", "/image/sr/static/sr.js":
		return true
	}
	return false
}

func (s *Server) EnableImage(r *gin.Engine, cfg ImageConfig) {
	if cfg.URL == "" {
		return
	}
	s.mu.Lock()
	s.imageConfig = cfg
	s.mu.Unlock()
	r.Any("/apps/image/*path", func(c *gin.Context) { s.image(c, cfg) })
	r.Any("/studio/apps/image/*path", func(c *gin.Context) { s.image(c, cfg) })
}

func (s *Server) image(c *gin.Context, cfg ImageConfig) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	path := c.Param("path")
	static := c.Request.Method == "GET" && imageStatic(path)
	immutableMedia := (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) && imageImmutableMedia.MatchString(path)
	if !static && !immutableMedia && !(c.Request.Method == "GET" && imageRead.MatchString(path)) && !(c.Request.Method == "POST" && imageWrite.MatchString(path)) {
		c.Status(404)
		return
	}
	if strings.Contains(c.Request.URL.EscapedPath(), "%") {
		c.Status(404)
		return
	}
	if !static {
		if (c.GetHeader("Origin") != "" && c.GetHeader("Origin") != s.origin) || c.GetHeader("Sec-Fetch-Site") == "cross-site" || (c.Request.Method == "POST" && c.GetHeader("Origin") != s.origin) {
			c.Status(403)
			return
		}
		var token string
		isBearer := c.GetHeader("Authorization") != ""
		if isBearer {
			// Existing admin content access may use the caller's MCP identity.
			// Do not extend Bearer access to dashboard APIs or writes.
			r := c.Request
			if r.Method != http.MethodGet || !imageContent.MatchString(path) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.Header.Get("Content-Encoding") != "" || len(r.Header.Values("Range")) > 1 {
				c.Status(400)
				return
			}
			if c.GetHeader("Sec-Fetch-Site") == "same-site" {
				c.Status(403)
				return
			}
			if _, valid := s.authenticateMCP(c); !valid {
				return
			}
			token = c.GetString("verifiedStationToken")
		} else {
			sid, _ := c.Cookie(cookieName)
			var valid bool
			token, valid = s.getSession(c.Request.Context(), sid)
			if !valid {
				c.Status(401)
				return
			}
		}
		cachedAuth, hasCached := mcpAuthEntry{}, false
		if immutableMedia && !isBearer {
			cachedAuth, hasCached = s.getCachedMCPAuth(token)
		}
		if hasCached {
			if !cachedAuth.admin {
				c.Status(403)
				return
			}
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
			s.setCachedMCPAuth(token, admin, nil)
			if !admin {
				c.Status(403)
				return
			}
		}
	}
	upstream, err := url.Parse(cfg.URL)
	if err != nil || upstream.Host == "" || (upstream.Scheme != "http" && upstream.Scheme != "https") || upstream.User != nil || cfg.Token == "" {
		c.Status(503)
		return
	}
	upstream.Path = strings.TrimRight(upstream.Path, "/") + path
	upstream.RawQuery = c.Request.URL.RawQuery
	maxBody := int64(1 << 20)
	if c.Request.Method == "POST" && path == "/api/sr/upload" {
		maxBody = 20 << 20
	}
	if c.Request.ContentLength > maxBody {
		c.Status(http.StatusRequestEntityTooLarge)
		return
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, upstream.String(), http.MaxBytesReader(c.Writer, c.Request.Body, maxBody))
	if err != nil {
		c.Status(400)
		return
	}
	if !static {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		if c.GetHeader("Authorization") == "" && c.GetHeader("X-VF-Include-NSFW") == "1" {
			req.Header.Set("X-VF-Include-NSFW", "1")
		}
	}
	if c.Request.Method == "POST" {
		contentType := c.GetHeader("Content-Type")
		mediaType, params, parseErr := mime.ParseMediaType(contentType)
		valid := parseErr == nil && mediaType == "application/json"
		if path == "/api/artifacts/upload" || path == "/api/sr/upload" {
			valid = parseErr == nil && mediaType == "multipart/form-data" && params["boundary"] != ""
		}
		if !valid {
			c.Status(415)
			return
		}
		req.Header.Set("Content-Type", contentType)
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
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		c.Status(502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 && !(immutableMedia && resp.StatusCode == http.StatusNotModified) {
		c.Status(502)
		return
	}
	if resp.StatusCode >= 500 {
		c.Status(502)
		return
	}
	if immutableMedia && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		mediaType, _, mimeErr := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if mimeErr != nil || (mediaType != "image/png" && mediaType != "image/jpeg" && mediaType != "image/webp") {
			c.Status(502)
			return
		}
	}
	for _, key := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Content-Disposition", "ETag"} {
		if v := resp.Header.Get(key); v != "" {
			c.Header(key, v)
		}
	}
	if immutableMedia && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent || resp.StatusCode == http.StatusNotModified) {
		if cc := resp.Header.Get("Cache-Control"); cc != "" && !strings.Contains(cc, "no-store") {
			c.Header("Cache-Control", cc)
		} else {
			c.Header("Cache-Control", "private, max-age=2592000, immutable")
		}
	}
	if static {
		c.Header("Content-Security-Policy", "default-src 'none'; script-src "+s.origin+" 'unsafe-inline'; style-src "+s.origin+" 'unsafe-inline'; img-src blob: data: https://images.unsplash.com; media-src blob:; connect-src 'none'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'")
	}
	c.Status(resp.StatusCode)
	if resp.StatusCode == http.StatusNotModified || c.Request.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(c.Writer, resp.Body)
}
