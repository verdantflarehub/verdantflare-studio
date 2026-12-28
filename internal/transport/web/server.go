package web

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/appstatehints"
	"github.com/verdantflarehub/verdantflare-studio/internal/buildinfo"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	clientv3 "go.etcd.io/etcd/client/v3"
)

const cookieName = "vf_studio_session"
const defaultSessionTTL = 72 * time.Hour
const defaultSessionMaxAge = int(defaultSessionTTL / time.Second) // 259200 (3 days)
const sessionEtcdPrefix = "/verdantflare/studio/sessions/"
const mcpAuthCacheTTL = 15 * time.Second

type session struct {
	token   string
	expires time.Time
}

type mcpAuthEntry struct {
	admin        bool
	principal    project.Principal
	hasPrincipal bool
	expires      time.Time
}

type Server struct {
	databaseAccess  databaseProvider
	upgrades        upgradeProvider
	station         *application.Station
	origin          string
	secure          bool
	mu              sync.Mutex
	sessions        map[string]session
	mcpAuthCache    map[string]mcpAuthEntry
	mcpProxyClient  *http.Client
	etcd            *clientv3.Client
	appStateHints   func(context.Context, appcenter.Scope) (<-chan appstatehints.RefreshEvent, error)
	mcpGateway      *mcp.Gateway
	blenderEndpoint func() (string, bool)
	comfyuiEndpoint func() (string, bool)
	imageConfig     ImageConfig
	videoConfig     VideoConfig
}

func newMCPProxyClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 64
	transport.MaxIdleConnsPerHost = 16
	transport.IdleConnTimeout = 90 * time.Second
	return &http.Client{
		Timeout:   90 * time.Second,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (s *Server) proxyClient() *http.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mcpProxyClient == nil {
		s.mcpProxyClient = newMCPProxyClient()
	}
	return s.mcpProxyClient
}

func (s *Server) getCachedMCPAuth(token string) (mcpAuthEntry, bool) {
	if token == "" {
		return mcpAuthEntry{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mcpAuthCache == nil {
		return mcpAuthEntry{}, false
	}
	entry, ok := s.mcpAuthCache[token]
	if !ok || !entry.expires.After(time.Now()) {
		delete(s.mcpAuthCache, token)
		return mcpAuthEntry{}, false
	}
	return entry, true
}

func (s *Server) setCachedMCPAuth(token string, admin bool, principal *project.Principal) {
	if token == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mcpAuthCache == nil {
		s.mcpAuthCache = map[string]mcpAuthEntry{}
	}
	entry := s.mcpAuthCache[token]
	entry.admin = admin
	if principal != nil {
		entry.principal = *principal
		entry.hasPrincipal = true
	}
	entry.expires = time.Now().Add(mcpAuthCacheTTL)
	s.mcpAuthCache[token] = entry
}

func (s *Server) evictCachedMCPAuth(token string) {
	if token == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.mcpAuthCache, token)
}

func (s *Server) SetEtcdClient(cli *clientv3.Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.etcd = cli
}

func (s *Server) getSession(ctx context.Context, sid string) (string, bool) {
	if sid == "" {
		return "", false
	}
	s.mu.Lock()
	now := time.Now()
	ss, ok := s.sessions[sid]
	if ok && ss.expires.After(now) && ss.token != "" {
		s.mu.Unlock()
		return ss.token, true
	}
	s.mu.Unlock()

	if s.etcd != nil {
		getCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		resp, err := s.etcd.Get(getCtx, sessionEtcdPrefix+sid)
		if err == nil && len(resp.Kvs) > 0 {
			tok := string(resp.Kvs[0].Value)
			if tok != "" {
				s.mu.Lock()
				s.sessions[sid] = session{tok, time.Now().Add(defaultSessionTTL)}
				s.mu.Unlock()
				return tok, true
			}
		}
	}
	return "", false
}

func (s *Server) saveSession(ctx context.Context, sid, token string) {
	s.mu.Lock()
	s.sessions[sid] = session{token, time.Now().Add(defaultSessionTTL)}
	s.mu.Unlock()

	if s.etcd != nil {
		go func() {
			leaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			lease, err := s.etcd.Grant(leaseCtx, int64(defaultSessionMaxAge))
			putCtx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer pcancel()
			if err == nil {
				_, _ = s.etcd.Put(putCtx, sessionEtcdPrefix+sid, token, clientv3.WithLease(lease.ID))
			} else {
				_, _ = s.etcd.Put(putCtx, sessionEtcdPrefix+sid, token)
			}
		}()
	}
}

func (s *Server) deleteSession(ctx context.Context, sid string) {
	if sid == "" {
		return
	}
	s.mu.Lock()
	if ss, ok := s.sessions[sid]; ok && ss.token != "" {
		delete(s.mcpAuthCache, ss.token)
	}
	delete(s.sessions, sid)
	s.mu.Unlock()

	if s.etcd != nil {
		go func() {
			delCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = s.etcd.Delete(delCtx, sessionEtcdPrefix+sid)
		}()
	}
}

func New(station *application.Station, origin string, assets fs.FS, video ...VideoConfig) *gin.Engine {
	engine, _ := NewServer(station, origin, assets, video...)
	return engine
}

func NewServer(station *application.Station, origin string, assets fs.FS, video ...VideoConfig) (*gin.Engine, *Server) {
	s := &Server{station: station, origin: origin, secure: strings.HasPrefix(origin, "https://"), sessions: map[string]session{}}
	r := gin.New()
	r.Use(requestRecovery(slog.Default()))
	r.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok", "service": "verdantflare-studio", "entrypoint": "gin", "version": buildinfo.Version, "revision": buildinfo.Revision})
	})
	r.POST("/mcp", s.mcpHandler)
	r.POST("/studio/mcp", s.mcpHandler)
	r.POST("/studio/mcp/portable-v1", func(c *gin.Context) {
		if len(c.Request.Header.Values("X-VF-MCP-Tool-Names")) == 0 {
			c.Request.Header.Set("X-VF-MCP-Tool-Names", mcp.PortableToolNameProfile)
		}
		s.mcpHandler(c)
	})
	r.GET("/studio/local-members/v1", s.localMembers)
	r.POST("/studio/local-members/v1", s.localMembers)
	r.POST("/studio/local-members/v1/:member_id/:member_action", s.localMembers)
	r.POST("/studio/member-activation/v1", s.localMembers)
	r.GET("/studio/mcp-credentials/v1", s.mcpCredentials)
	r.POST("/studio/mcp-credentials/v1", s.mcpCredentials)
	r.POST("/studio/mcp-credentials/v1/:credential_id/revoke", s.mcpCredentials)
	r.POST("/studio/mcp-credentials/v1/:credential_id/probe", s.mcpCredentials)
	r.POST("/studio/mcp-credentials/v1/:credential_id/secret", s.mcpCredentials)
	r.DELETE("/studio/mcp-credentials/v1/:credential_id", s.mcpCredentials)
	r.POST("/studio/account/password/v1", s.accountPassword)
	r.GET("/studio/server-settings/v1", s.serverSettings)
	r.PUT("/studio/server-settings/v1", s.serverSettings)
	r.Any("/mcp/:instance_alias", s.instanceMCP)
	r.GET("/studio/apps/blender/instances", s.blenderInstances)
	r.POST("/studio/apps/blender/instances", s.blenderManagement)
	r.POST("/studio/apps/blender/instances/:instance_alias/start", s.blenderManagement)
	r.POST("/studio/apps/blender/instances/:instance_alias/stop", s.blenderManagement)
	r.POST("/studio/apps/blender/instances/:instance_alias/destroy", s.blenderManagement)
	r.POST("/studio/apps/blender/instance-projects", s.blenderManagement)
	r.POST("/studio/apps/blender/instance-source", s.blenderManagement)
	r.POST("/studio/apps/blender/instance-project-create", s.blenderManagement)
	r.GET("/studio/apps/blender/instance-options", s.blenderManagement)
	r.GET("/studio/apps/blender/instance-operations/:operation_id", s.blenderManagement)
	r.GET("/studio/apps/comfyui/instances", s.comfyuiInstances)
	r.POST("/studio/apps/comfyui/:instance_alias/editor/:action", s.comfyuiEditor)
	r.GET("/apps/comfyui/static/*path", s.comfyuiStatic)
	r.POST("/studio/apps/blender/:instance_alias/:action", s.blenderGUIControl)
	r.GET("/apps/blender/:instance_alias/:editing_session_id/*path", s.blenderDesktop)
	r.GET("/apps/google-flow/desktop", func(c *gin.Context) { c.Redirect(http.StatusTemporaryRedirect, "/apps/google-flow/desktop/") })
	r.GET("/apps/google-flow/desktop/*path", s.googleFlowDesktop)
	r.GET("/apps/midjourney/desktop", func(c *gin.Context) { c.Redirect(http.StatusTemporaryRedirect, "/apps/midjourney/desktop/") })
	r.GET("/apps/midjourney/desktop/*path", s.midjourneyDesktop)
	r.GET("/apps/muse/desktop", func(c *gin.Context) { c.Redirect(http.StatusTemporaryRedirect, "/apps/muse/desktop/") })
	r.GET("/apps/muse/desktop/*path", s.kasmDesktopProxy("muse", "STUDIO_MUSE_DESKTOP_ORIGIN", "/v1/desktop", "STUDIO_APP_MUSE_TOKEN"))
	r.GET("/artifacts/:artifact_id/content", s.videoContent)
	r.GET("/mcp-content/music/artifacts/:artifact_id/content", s.musicContent)
	r.Any("/v2/artifacts/*path", s.artifactTransfer)
	r.Any("/api/*path", s.api)
	r.Any("/studio/api/*path", s.api)
	if len(video) > 0 {
		s.videoConfig = video[0]
		r.Any("/apps/video/*path", func(c *gin.Context) { s.video(c, video[0]) })
		r.Any("/studio/apps/video/*path", func(c *gin.Context) { s.video(c, video[0]) })
	}
	rootFiles := http.FileServer(http.FS(assets))
	studioFiles := http.StripPrefix("/studio/", rootFiles)

	// 1. Immutable hashed static assets: 7-day cache
	serveAssets := func(h http.Handler) gin.HandlerFunc {
		return func(c *gin.Context) {
			c.Header("Cache-Control", "public, max-age=604800, immutable")
			c.Header("X-Content-Type-Options", "nosniff")
			h.ServeHTTP(c.Writer, c.Request)
		}
	}
	r.GET("/assets/*path", serveAssets(rootFiles))
	r.GET("/studio/assets/*path", serveAssets(studioFiles))

	// 2. Zero-cache for HTML entrypoint and redirect routes
	serveIndex := func(c *gin.Context) {
		c.Header("Cache-Control", "no-cache, no-store, must-revalidate")
		c.Header("Pragma", "no-cache")
		c.Header("Expires", "0")
		c.Header("X-Content-Type-Options", "nosniff")
		data, err := fs.ReadFile(assets, "index.html")
		if err != nil {
			c.String(http.StatusInternalServerError, "Internal Server Error")
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", data)
	}

	r.GET("/", serveIndex)
	r.GET("/index.html", serveIndex)
	r.GET("/studio", func(c *gin.Context) { c.Redirect(http.StatusMovedPermanently, "/") })
	r.GET("/studio/", func(c *gin.Context) { c.Redirect(http.StatusMovedPermanently, "/") })
	return r, s
}
func (s *Server) api(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	if c.Request.Method != "GET" && c.GetHeader("Origin") != s.origin {
		c.JSON(403, gin.H{"code": "PERMISSION_DENIED"})
		return
	}
	path := strings.TrimPrefix(c.Param("path"), "/")
	if strings.HasPrefix(path, "image/styles/") {
		action := strings.TrimPrefix(path, "image/styles/")
		if c.Request.Method != "POST" || (action != "list" && action != "get" && action != "create" && action != "update") {
			c.AbortWithStatus(404)
			return
		}
		if c.Request.URL.RawQuery != "" || c.GetHeader("Authorization") != "" || c.GetHeader("X-User-Id") != "" || c.GetHeader("X-Organization-Id") != "" || c.GetHeader("Origin") == "" || c.GetHeader("X-Style-Request") != "1" {
			c.AbortWithStatus(403)
			return
		}
		s.mu.Lock()
		cfg := s.imageConfig
		s.mu.Unlock()
		s.proxyImage(c, cfg, "/internal/styles/"+action, true)
		return
	}
	if strings.HasPrefix(path, "v1/content-ratings/") {
		s.handleContentRatingAction(c, path)
		return
	}
	var body []byte
	if c.Request.Method == "POST" || c.Request.Method == "PUT" {
		if path != "logout" && strings.Split(c.GetHeader("Content-Type"), ";")[0] != "application/json" {
			c.JSON(400, gin.H{"code": "INVALID_ARGUMENT"})
			return
		}
		var err error
		body, err = io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16384))
		if err != nil {
			c.JSON(413, gin.H{"code": "INVALID_ARGUMENT"})
			return
		}
	}
	sid, _ := c.Cookie(cookieName)
	token, _ := s.getSession(c.Request.Context(), sid)
	if path == "resources/workspaces/release" && c.Request.Method == "POST" {
		if blocked := s.guardComfyUIWorkspaceRelease(c.Request.Context(), token, body); blocked != nil {
			c.Header("X-Request-ID", blocked.RequestID)
			c.Data(blocked.Status, "application/json", blocked.Data)
			return
		}
	}
	out := s.station.Call(c.Request.Context(), token, application.Request{Path: path, Method: c.Request.Method, Body: body})
	if path == "resources/workspaces" && c.Request.Method == "GET" && out.Status == 200 {
		out.Data = s.enrichWorkspaces(c.Request.Context(), token, out.Data)
	}
	c.Header("X-Request-ID", out.RequestID)
	if path == "login" && out.Status == 201 {
		if sid != "" {
			s.deleteSession(c.Request.Context(), sid)
		}
		s.mu.Lock()
		if len(s.sessions) >= 10000 {
			s.mu.Unlock()
			c.JSON(503, gin.H{"code": "SERVICE_UNAVAILABLE"})
			return
		}
		s.mu.Unlock()
		sid = application.ID()
		s.saveSession(c.Request.Context(), sid, out.Token)
		http.SetCookie(c.Writer, &http.Cookie{Name: cookieName, Value: sid, Path: "/", HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode, MaxAge: defaultSessionMaxAge})
		http.SetCookie(c.Writer, &http.Cookie{Name: cookieName, Value: "", Path: "/studio", HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	}
	if path == "logout" || out.Status == 401 {
		if sid != "" {
			s.deleteSession(c.Request.Context(), sid)
		}
		s.station.ForgetIdentity(token)
		s.evictCachedMCPAuth(token)
		http.SetCookie(c.Writer, &http.Cookie{Name: cookieName, Value: "", Path: "/", HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode, MaxAge: -1})
		http.SetCookie(c.Writer, &http.Cookie{Name: cookieName, Value: "", Path: "/studio", HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	}
	if out.Status == 204 {
		c.Status(204)
		return
	}
	c.Data(out.Status, "application/json", out.Data)
}
