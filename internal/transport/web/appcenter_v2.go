package web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
)

type databaseProvider interface {
	DatabaseAccess(context.Context, string, []byte) application.Result
}
type appCenterV2Provider interface {
	GetV2(context.Context, string) application.Result
	RefreshV2(context.Context, string) application.Result
	SubmitV2(context.Context, string, []byte) application.Result
	OpenEventsV2(context.Context, string) (*http.Response, string, error)
}

func (s *Server) serveAppCenterV2(c *gin.Context, token string, service AppCenterService) {
	fail := func(status int, code string) {
		id := application.ID()
		c.Header("X-Request-ID", id)
		c.JSON(status, gin.H{"code": code, "requestId": id})
	}
	provider, ok := service.(appCenterV2Provider)
	if !ok {
		fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
		return
	}
	req := c.Request
	if c.FullPath() == "/studio/appcenter/v2/logs/:app_id" {
		appID := c.Param("app_id")
		if !webAppSnapshotIDPattern.MatchString(appID) || req.ContentLength != 0 || len(req.TransferEncoding) > 0 {
			fail(400, "INVALID_APPCENTER_REQUEST")
			return
		}
		logs, ok := service.(interface {
			UpdateLog(context.Context, string, string) application.Result
		})
		if !ok {
			fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
			return
		}
		writeV2JSON(c, logs.UpdateLog(req.Context(), token, appID), fail)
		return
	}
	switch req.URL.Path {
	case "/studio/appcenter/v2/database-access", "/studio/appcenter/v2/database-repair":
		if s.databaseAccess == nil {
			fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
			return
		}
		var body []byte
		if req.Method == http.MethodPost {
			var err error
			body, err = io.ReadAll(http.MaxBytesReader(c.Writer, req.Body, 2048))
			if err != nil || !json.Valid(body) {
				fail(400, "INVALID_APPCENTER_REQUEST")
				return
			}
		}
		writeV2JSON(c, s.databaseAccess.DatabaseAccess(req.Context(), token, body), fail)
		return
	case "/studio/appcenter/v2/events":
		s.streamAppCenterV2Events(c, token, provider)
		return
	case "/studio/appcenter/v2/view":
		out := provider.GetV2(req.Context(), token)
		writeV2JSON(c, out, fail)
		return
	case "/studio/appcenter/v2/refresh":
		out := provider.RefreshV2(req.Context(), token)
		writeV2JSON(c, out, fail)
		return
	case "/studio/appcenter/v2/upgrade-preview", "/studio/appcenter/v2/upgrade-status", "/studio/appcenter/v2/commands", "/studio/appcenter/v2/open":
		kind, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil || kind != "application/json" || req.Body == nil {
			fail(400, "INVALID_APPCENTER_REQUEST")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(req.Body, (64<<10)+1))
		if err != nil || len(raw) == 0 || len(raw) > 64<<10 || !json.Valid(raw) {
			fail(400, "INVALID_APPCENTER_REQUEST")
			return
		}
		var out application.Result
		if req.URL.Path == "/studio/appcenter/v2/upgrade-preview" || req.URL.Path == "/studio/appcenter/v2/upgrade-status" {
			upgrade, ok := service.(interface {
				UpgradeV2(context.Context, string, string, []byte) application.Result
			})
			if !ok {
				fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
				return
			}
			out = upgrade.UpgradeV2(req.Context(), token, strings.TrimPrefix(req.URL.Path, "/studio/appcenter/v2/upgrade-"), raw)
		} else if req.URL.Path == "/studio/appcenter/v2/open" {
			opener, ok := service.(interface {
				OpenV2(context.Context, string, []byte) application.Result
			})
			if !ok {
				fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
				return
			}
			out = opener.OpenV2(req.Context(), token, raw)
		} else {
			out = provider.SubmitV2(req.Context(), token, raw)
		}
		writeV2JSON(c, out, fail)
		return
	default:
		fail(404, "NOT_FOUND")
	}
}

func writeV2JSON(c *gin.Context, out application.Result, fail func(int, string)) {
	if out.Status < 200 || out.Status > 599 || !json.Valid(out.Data) {
		fail(502, "APPCENTER_INVALID_FACTS")
		return
	}
	c.Header("X-Request-ID", out.RequestID)
	c.Data(out.Status, "application/json", out.Data)
}

func (s *Server) streamAppCenterV2Events(c *gin.Context, token string, provider appCenterV2Provider) {
	upstream, reqID, err := provider.OpenEventsV2(c.Request.Context(), token)
	if err != nil {
		c.Header("X-Request-ID", reqID)
		c.JSON(503, gin.H{"code": "APPCENTER_DEPENDENCY_UNAVAILABLE", "requestId": reqID})
		return
	}
	defer upstream.Body.Close()
	if upstream.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(upstream.Body, 4096))
		c.Header("X-Request-ID", reqID)
		if json.Valid(raw) {
			c.Data(upstream.StatusCode, "application/json", raw)
		} else {
			c.JSON(upstream.StatusCode, gin.H{"code": "APPCENTER_DEPENDENCY_UNAVAILABLE", "requestId": reqID})
		}
		return
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(500, gin.H{"code": "INTERNAL", "requestId": reqID})
		return
	}
	rc := http.NewResponseController(c.Writer)
	_ = rc.SetWriteDeadline(time.Time{})

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Header("X-Request-ID", reqID)
	c.Status(http.StatusOK)
	flusher.Flush()

	reader := bufio.NewReader(upstream.Body)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			if _, writeErr := c.Writer.Write(line); writeErr != nil {
				return
			}
			if strings.TrimSpace(string(line)) == "" {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}
