package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
)

const (
	defaultGoogleFlowManagementOrigin = "http://google-flow-channel.verdantflare-app.svc.cluster.local:8001"
	defaultGoogleFlowWebRTCOrigin     = "http://google-flow-channel.verdantflare-app.svc.cluster.local:48083"
)

var googleFlowRecheckInterval = 5 * time.Second

func googleFlowOrigin(envKey, fallback string) (*url.URL, bool) {
	raw := strings.TrimSpace(os.Getenv(envKey))
	if raw == "" {
		raw = fallback
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
		return nil, false
	}
	u.Path = ""
	return u, true
}

func (s *Server) googleFlowManagementRequest(ctx context.Context, actor dashboard.Actor, requestID, method, path string) (int, http.Header, []byte, error) {
	u, ok := googleFlowOrigin("STUDIO_GOOGLE_FLOW_ORIGIN", defaultGoogleFlowManagementOrigin)
	token := strings.TrimSpace(os.Getenv("STUDIO_APP_GOOGLE_FLOW_TOKEN"))
	return desktopManagementRequest(ctx, actor, requestID, method, path, u, ok, token)
}

func desktopManagementRequest(ctx context.Context, actor dashboard.Actor, requestID, method, path string, origin *url.URL, ok bool, token string) (int, http.Header, []byte, error) {
	if !ok || token == "" {
		return 0, nil, nil, errors.New("desktop service unavailable")
	}
	u := *origin
	u.Path = path
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-User-Id", actor.UserID)
	req.Header.Set("X-Organization-Id", actor.OrganizationID)
	req.Header.Set("X-Station-Id", actor.StationID)
	req.Header.Set("X-Request-Id", requestID)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header.Clone(), body, nil
}

func (s *Server) googleFlowGUICheck(ctx context.Context, actor dashboard.Actor, requestID string) error {
	status, _, body, err := s.googleFlowManagementRequest(ctx, actor, requestID, http.MethodGet, "/desktop")
	return desktopStatus(status, body, err)
}

func desktopStatus(status int, body []byte, err error) error {
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return errors.New("google flow desktop unavailable")
	}
	var result struct {
		Open bool `json:"open"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return errors.New("google flow desktop status invalid")
	}
	if !result.Open {
		return errors.New("google flow desktop closed")
	}
	return nil
}

func filterGoogleFlowTurnResponse(raw []byte) ([]byte, error) {
	var parsed struct {
		ExpiresAt  any `json:"expires_at,omitempty"`
		IceServers []struct {
			URLs       []string `json:"urls"`
			Username   string   `json:"username,omitempty"`
			Credential string   `json:"credential,omitempty"`
		} `json:"iceServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	type safeServer struct {
		URLs       []string `json:"urls"`
		Username   string   `json:"username,omitempty"`
		Credential string   `json:"credential,omitempty"`
	}
	servers := make([]safeServer, 0, len(parsed.IceServers))
	for _, srv := range parsed.IceServers {
		filtered := make([]string, 0, len(srv.URLs))
		for _, u := range srv.URLs {
			if strings.HasPrefix(u, "turn:") || strings.HasPrefix(u, "turns:") {
				filtered = append(filtered, u)
			}
		}
		if len(filtered) > 0 {
			servers = append(servers, safeServer{
				URLs:       filtered,
				Username:   srv.Username,
				Credential: srv.Credential,
			})
		}
	}
	if len(servers) == 0 {
		return nil, errors.New("no valid turn relay servers")
	}
	out := map[string]any{
		"iceTransportPolicy": "relay",
		"iceServers":         servers,
	}
	if parsed.ExpiresAt != nil {
		out["expires_at"] = parsed.ExpiresAt
	}
	return json.Marshal(out)
}

func (s *Server) authenticateGoogleFlowDesktop(c *gin.Context, path string) (dashboard.Actor, string, string, string, bool) {
	// Allow direct browser address-bar navigation (Sec-Fetch-Site: none) to the desktop HTML entrypoint
	// while still enforcing strict same-origin checks on subresources, /turn, /settings, and WebSocket.
	isTopLevelEntry := (path == "/" || path == "/index.html") &&
		c.Request.Method == http.MethodGet &&
		c.GetHeader("Origin") == "" &&
		c.GetHeader("Authorization") == "" &&
		(c.GetHeader("Sec-Fetch-Site") == "none" || c.GetHeader("Sec-Fetch-Site") == "same-origin")

	initialToken := strings.TrimPrefix(c.Request.Header.Get("Authorization"), "Bearer ")
	cookieID := ""
	if cookie, err := c.Request.Cookie(cookieName); err == nil {
		cookieID = cookie.Value
	}

	var reqID string
	if isTopLevelEntry {
		reqID = uuid.Must(uuid.NewV7()).String()
		c.Header("X-Request-Id", reqID)
		token, _ := s.getSession(c.Request.Context(), cookieID)
		if token == "" {
			c.Status(http.StatusUnauthorized)
			return dashboard.Actor{}, "", "", "", false
		}
		actor, status := s.station.DashboardActor(c.Request.Context(), token, reqID)
		if status != http.StatusOK {
			c.Status(http.StatusUnauthorized)
			return dashboard.Actor{}, "", "", "", false
		}
		return actor, reqID, "", cookieID, true
	}

	p, ok := s.authenticateMCP(c)
	if !ok {
		return dashboard.Actor{}, "", "", "", false
	}
	token := initialToken
	if token == "" {
		token, _ = s.getSession(c.Request.Context(), cookieID)
	}
	actor, actorStatus := s.station.DashboardActor(c.Request.Context(), token, p.RequestID)
	if actorStatus != http.StatusOK || actor.UserID != p.SubjectID || actor.OrganizationID != p.OrganizationID {
		c.Status(http.StatusUnauthorized)
		return dashboard.Actor{}, "", "", "", false
	}
	return actor, p.RequestID, initialToken, cookieID, true
}

func (s *Server) googleFlowDesktop(c *gin.Context) {
	s.kasmDesktopProxy("google-flow", "STUDIO_GOOGLE_FLOW_WEBRTC_ORIGIN", "/desktop", "STUDIO_APP_GOOGLE_FLOW_TOKEN")(c)
}

func (s *Server) midjourneyDesktop(c *gin.Context) {
	s.kasmDesktopProxy("midjourney", "STUDIO_MIDJOURNEY_DESKTOP_ORIGIN", "/v1/desktop", "STUDIO_APP_MIDJOURNEY_TOKEN")(c)
}

// kasmDesktopProxy keeps identity revalidation and header isolation common to
// all desktop channels. Management authorization remains authoritative on each probe.
func (s *Server) kasmDesktopProxy(appID, upstream, healthPath, token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		managementEnv := "STUDIO_" + strings.ToUpper(strings.ReplaceAll(appID, "-", "_")) + "_ORIGIN"
		origin, valid := googleFlowOrigin(managementEnv, "http://"+appID+"-channel.verdantflare-app.svc.cluster.local:8001")
		request := func(ctx context.Context, actor dashboard.Actor, requestID, method, path string) (int, http.Header, []byte, error) {
			return desktopManagementRequest(ctx, actor, requestID, method, path, origin, valid, strings.TrimSpace(os.Getenv(token)))
		}
		var viewerSession string
		check := func(ctx context.Context, actor dashboard.Actor, requestID string) error {
			status, _, body, err := request(ctx, actor, requestID, http.MethodGet, healthPath)
			if err := desktopStatus(status, body, err); err != nil {
				return err
			}
			if appID == "muse" {
				var state struct {
					Session string `json:"session_id"`
				}
				if json.Unmarshal(body, &state) != nil || !validViewerID(state.Session) || (viewerSession != "" && state.Session != viewerSession) {
					return errors.New("desktop session changed")
				}
				viewerSession = state.Session
			}
			return nil
		}
		path := c.Param("path")
		if strings.Contains(c.Request.URL.EscapedPath(), "%2e") || strings.Contains(c.Request.URL.EscapedPath(), "%2E") || strings.Contains(path, "..") {
			c.Status(http.StatusNotFound)
			return
		}
		actor, reqID, initialToken, cookieID, ok := s.authenticateGoogleFlowDesktop(c, path)
		if !ok {
			return
		}
		if appID == "midjourney" || appID == "muse" {
			session := initialToken
			if session == "" {
				session, _ = s.getSession(c.Request.Context(), cookieID)
			}
			var status int
			actor, status = s.station.DesktopManager(c.Request.Context(), session, reqID)
			if status != http.StatusOK {
				c.Status(status)
				return
			}
		}
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")

		if appID == "muse" && (path == "/turn" || path == "/settings" || path == "/webrtc/signalling/") {
			c.Status(http.StatusNotFound)
			return
		}
		switch path {
		case "/turn":
			if err := check(c.Request.Context(), actor, reqID); err != nil {
				c.Status(http.StatusForbidden)
				return
			}
			status, _, body, err := request(c.Request.Context(), actor, reqID, http.MethodPost, healthPath+"/turn")
			if err != nil || status != http.StatusOK {
				c.Status(http.StatusBadGateway)
				return
			}
			safe, err := filterGoogleFlowTurnResponse(body)
			if err != nil {
				c.Status(http.StatusBadGateway)
				return
			}
			c.Data(http.StatusOK, "application/json; charset=utf-8", safe)
			return
		case "/settings":
			if err := check(c.Request.Context(), actor, reqID); err != nil {
				c.Status(http.StatusForbidden)
				return
			}
			status, _, body, err := request(c.Request.Context(), actor, reqID, http.MethodGet, healthPath+"/settings")
			if err != nil || status != http.StatusOK {
				c.Status(http.StatusBadGateway)
				return
			}
			c.Data(http.StatusOK, "application/json; charset=utf-8", body)
			return
		default:
			ctx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			if err := check(ctx, actor, reqID); err != nil {
				c.Status(http.StatusForbidden)
				return
			}
			target, ok := googleFlowOrigin(upstream, "http://"+appID+"-channel.verdantflare-app.svc.cluster.local:48083")
			if !ok {
				c.Status(http.StatusServiceUnavailable)
				return
			}
			isWS := strings.EqualFold(c.GetHeader("Upgrade"), "websocket")
			if appID == "muse" {
				socket := "/websockify/" + viewerSession
				if isWS {
					if path != socket {
						c.Status(http.StatusForbidden)
						return
					}
					path = "/websockify"
				} else if path == "/" || path == "/index.html" || path == "" {
					canonical := "path=apps/muse/desktop" + socket + "&autoconnect=1&resize=remote"
					if c.Request.URL.RawQuery == "" {
						c.Redirect(http.StatusFound, "/apps/muse/desktop/?"+canonical)
						return
					}
					if c.Request.URL.RawQuery != canonical {
						c.Status(http.StatusForbidden)
						return
					}
				} else if strings.HasPrefix(path, "/websockify") {
					c.Status(http.StatusNotFound)
					return
				}
			}
			if !isWS && (path == "/" || path == "") && c.Query("path") == "" && c.GetHeader("Authorization") == "" {
				c.Redirect(http.StatusFound, "/apps/"+appID+"/desktop/?path=apps/"+appID+"/desktop/websockify&autoconnect=1&resize=remote")
				return
			}
			if path == "/webrtc/signalling/" {
				if !isWS {
					c.Status(http.StatusBadRequest)
					return
				}
				target.Path = "/ws"
			} else {
				if path == "" {
					target.Path = "/"
				} else {
					target.Path = path
				}
				target.RawQuery = c.Request.URL.RawQuery
			}
			transport := http.DefaultTransport.(*http.Transport).Clone()
			transport.Proxy = nil
			transport.ResponseHeaderTimeout = 10 * time.Second
			defer transport.CloseIdleConnections()
			interval := googleFlowRecheckInterval
			if interval <= 0 {
				interval = 5 * time.Second
			}
			proxy := &httputil.ReverseProxy{
				Transport: transport,
				Rewrite: func(pr *httputil.ProxyRequest) {
					pr.Out.URL = target
					pr.Out.Host = target.Host
					pr.Out.Header = make(http.Header)
					if isWS {
						pr.Out.Header.Set("Connection", "Upgrade")
						pr.Out.Header.Set("Upgrade", "websocket")
						for _, key := range []string{"Origin", "Sec-WebSocket-Origin", "Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Protocol", "Sec-WebSocket-Extensions"} {
							if value := c.GetHeader(key); value != "" {
								pr.Out.Header.Set(key, value)
							}
						}
					} else {
						for _, key := range []string{"Accept", "Accept-Language", "Content-Type", "If-None-Match", "If-Modified-Since", "Range"} {
							if value := c.GetHeader(key); value != "" {
								pr.Out.Header.Set(key, value)
							}
						}
					}
				},
				ModifyResponse: func(resp *http.Response) error {
					resp.Header.Del("Set-Cookie")
					resp.Header.Del("Location")
					resp.Header.Set("Cache-Control", "no-store")
					resp.Header.Set("X-Content-Type-Options", "nosniff")
					if isWS {
						if resp.StatusCode != http.StatusSwitchingProtocols {
							return errors.New("google flow desktop upgrade failed")
						}
						go func(upstream io.ReadCloser) {
							defer upstream.Close()
							ticker := time.NewTicker(interval)
							defer ticker.Stop()
							for {
								select {
								case <-ctx.Done():
									return
								case <-ticker.C:
									curToken := initialToken
									if curToken == "" {
										curToken, _ = s.getSession(ctx, cookieID)
									}
									curActor, st := s.station.DashboardActor(ctx, curToken, reqID)
									if appID == "midjourney" || appID == "muse" {
										curActor, st = s.station.DesktopManager(ctx, curToken, reqID)
									}
									if st != http.StatusOK || curActor.UserID != actor.UserID || curActor.OrganizationID != actor.OrganizationID || curActor.StationID != actor.StationID {
										return
									}
									if err := check(ctx, curActor, reqID); err != nil {
										return
									}
								}
							}
						}(resp.Body)
					}
					return nil
				},
				ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
					http.Error(w, "Desktop unavailable", http.StatusBadGateway)
				},
			}
			proxy.ServeHTTP(c.Writer, c.Request.WithContext(ctx))
			return
		}
	}

}

// The session ID binds a viewer to one opening. It is never an access token.
func validViewerID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}
