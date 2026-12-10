package web

import (
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/buildinfo"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// studioVersion is a variable so tests can prove the "dev" fallback.
var studioVersion = buildinfo.Version

func settingsFail(c *gin.Context, status int, code string) {
	v := application.Error(status, code)
	c.Header("X-Request-ID", v.RequestID)
	c.Data(v.Status, "application/json", v.Data)
}

func settingsReply(c *gin.Context, out application.Result) {
	if out.ETag != "" {
		c.Header("ETag", out.ETag)
	}
	c.Header("X-Request-ID", out.RequestID)
	c.Data(out.Status, "application/json", out.Data)
}

// settingsGuard enforces the shared same-origin boundary of every Studio
// browser settings facade and returns the server-owned Core session token.
// Forged or ambiguous input is 400, cross-origin use is 403, and a missing,
// duplicated or unknown session cookie is 401. Only list reads may carry a
// query string; the caller validates its parameters.
func (s *Server) settingsGuard(c *gin.Context, allowQuery bool) (string, bool) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	r := c.Request
	for _, key := range []string{"Authorization", "X-User-Id", "X-Organization-Id", "X-Organization-Admin", "Content-Encoding"} {
		if len(r.Header.Values(key)) != 0 {
			settingsFail(c, 400, "INVALID_ARGUMENT")
			return "", false
		}
	}
	for _, key := range []string{"Origin", "Sec-Fetch-Site", "Content-Type", "Idempotency-Key", "If-Match", "Content-Length", "Transfer-Encoding"} {
		if len(r.Header.Values(key)) > 1 {
			settingsFail(c, 400, "INVALID_ARGUMENT")
			return "", false
		}
	}
	origin, site := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
	_, hasOrigin := r.Header["Origin"]
	_, hasSite := r.Header["Sec-Fetch-Site"]
	if (hasOrigin && origin != s.origin) || (hasSite && site != "same-origin" && site != "none") ||
		(r.Method != http.MethodGet && (!hasOrigin || origin != s.origin)) ||
		(r.Method == http.MethodGet && !hasOrigin && site != "same-origin") {
		settingsFail(c, 403, "PERMISSION_DENIED")
		return "", false
	}
	if r.URL.ForceQuery || strings.Contains(r.URL.EscapedPath(), "%") || strings.Contains(r.URL.Path, "\\") || (!allowQuery && r.URL.RawQuery != "") {
		settingsFail(c, 400, "INVALID_ARGUMENT")
		return "", false
	}
	cookies := r.CookiesNamed(cookieName)
	if len(cookies) != 1 {
		settingsFail(c, 401, "UNAUTHENTICATED")
		return "", false
	}
	token, ok := s.getSession(r.Context(), cookies[0].Value)
	if !ok {
		settingsFail(c, 401, "UNAUTHENTICATED")
		return "", false
	}
	return token, true
}

// jsonBody requires one application/json Content-Type and strictly decodes a
// bounded closed object (unknown and duplicate keys are rejected).
func jsonBody(r *http.Request, dst any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if len(r.Header.Values("Content-Type")) != 1 || err != nil || media != "application/json" {
		return false
	}
	return strictjson.Decode(r.Body, 4096, dst) == nil
}

// emptyBody accepts only a request with no body bytes, no declared length and
// no transfer coding. Content-Type is not required for body-less methods.
func emptyBody(r *http.Request) bool {
	if r.ContentLength > 0 || len(r.TransferEncoding) != 0 || len(r.Header.Values("Transfer-Encoding")) != 0 {
		return false
	}
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 1))
	return err == nil && len(b) == 0
}

// accountPassword is POST /studio/account/password/v1.
func (s *Server) accountPassword(c *gin.Context) {
	token, ok := s.settingsGuard(c, false)
	if !ok {
		return
	}
	r := c.Request
	if len(r.Header.Values("Idempotency-Key")) != 0 || len(r.Header.Values("If-Match")) != 0 {
		settingsFail(c, 400, "INVALID_ARGUMENT")
		return
	}
	var in application.PasswordChange
	if !jsonBody(r, &in) || !in.Valid() {
		settingsFail(c, 400, "INVALID_ARGUMENT")
		return
	}
	out := s.station.ChangePassword(r.Context(), token, in)
	if out.Status == 200 {
		// Other browser sessions were revoked in Core; drop cached MCP verdicts.
		s.mu.Lock()
		clear(s.mcpAuthCache)
		s.mu.Unlock()
	}
	settingsReply(c, out)
}

// serverSettings is GET | PUT /studio/server-settings/v1.
func (s *Server) serverSettings(c *gin.Context) {
	token, ok := s.settingsGuard(c, false)
	if !ok {
		return
	}
	r := c.Request
	if len(r.Header.Values("Idempotency-Key")) != 0 {
		settingsFail(c, 400, "INVALID_ARGUMENT")
		return
	}
	var update *application.ServerSettingsUpdate
	switch r.Method {
	case http.MethodGet:
		if len(r.Header.Values("If-Match")) != 0 || !emptyBody(r) {
			settingsFail(c, 400, "INVALID_ARGUMENT")
			return
		}
	case http.MethodPut:
		if _, ok := application.ParseRevisionTag(r.Header.Get("If-Match")); !ok || len(r.Header.Values("If-Match")) != 1 {
			settingsFail(c, 400, "INVALID_ARGUMENT")
			return
		}
		update = &application.ServerSettingsUpdate{}
		if !jsonBody(r, update) {
			settingsFail(c, 400, "INVALID_ARGUMENT")
			return
		}
	default:
		settingsFail(c, 405, "METHOD_NOT_ALLOWED")
		return
	}
	settingsReply(c, s.station.ServerSettings(r.Context(), token, r.Method, r.Header.Get("If-Match"), update, studioVersion))
}
