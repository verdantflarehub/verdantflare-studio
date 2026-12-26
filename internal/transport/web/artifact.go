package web

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopoauth"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

func (s *Server) recheckArtifactIdentity(c *gin.Context, p project.Principal) error {
	ctx := c.Request.Context()
	var status int
	if actor := desktopoauth.CurrentSiteActor(ctx); actor != nil {
		if actor.UserID != p.SubjectID || actor.OrganizationID != p.OrganizationID {
			return project.ErrForbidden
		}
		status = actor.Recheck(ctx)
	} else {
		token := c.GetString("verifiedStationToken")
		if c.GetHeader("Authorization") == "" {
			sid, _ := c.Cookie(cookieName)
			if current, ok := s.getSession(ctx, sid); !ok || current != token {
				return project.ErrForbidden
			}
		}
		current, code := s.station.Principal(ctx, token, p.RequestID)
		if code == 200 && current != p {
			return project.ErrForbidden
		}
		status = code
	}
	switch status {
	case 200:
		return nil
	case 401, 403:
		return project.ErrForbidden
	default:
		return project.ErrDependency
	}
}

func (s *Server) artifactTransfer(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	fail := func(status int, code string) {
		if c.Request.Body != nil && c.Request.ContentLength > 0 && c.Request.ContentLength <= 64<<10 && c.Request.Header.Get("Expect") == "" {
			_, _ = io.Copy(io.Discard, io.LimitReader(c.Request.Body, c.Request.ContentLength))
		}
		c.JSON(status, gin.H{"code": code, "message": "Content transfer failed", "request_id": c.Writer.Header().Get("X-Request-Id")})
	}
	p, ok := s.authenticateMCP(c)
	if !ok {
		return
	}
	r := c.Request
	scope, err := mcp.TransferScope(r.Method, r.URL.Path, r.URL.RawQuery)
	draft := r.Header.Values("X-World-Draft-Id")
	if err != nil || r.URL.RawPath != "" || r.URL.ForceQuery || len(r.Header.Values("Content-Encoding")) != 0 || len(r.Header.Values("Range")) != 0 ||
		(r.Header.Get("X-Project-Id") != "" && r.Header.Get("X-Project-Id") != scope) || (r.Method == "GET" && r.ContentLength != 0) ||
		len(draft) > 0 && (len(draft) != 1 || draft[0] == "" || draft[0] != r.URL.Query().Get("world_draft_id")) {
		fail(400, "INVALID_ARGUMENT")
		return
	}
	maxSize := int64(1 << 30)
	if raw := os.Getenv("STUDIO_ARTIFACT_MAX_CONTENT_BYTES"); raw != "" {
		maxSize, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || maxSize <= 0 || maxSize > 1<<50 {
			fail(503, "DEPENDENCY_UNAVAILABLE")
			return
		}
	}
	if r.Method == "PUT" && (r.ContentLength < 0 || r.ContentLength > maxSize) {
		fail(413, "INVALID_ARGUMENT")
		return
	}
	controller := http.NewResponseController(c.Writer)
	if controller.SetReadDeadline(time.Now().Add(30*time.Minute)) != nil || controller.SetWriteDeadline(time.Now().Add(30*time.Minute)) != nil {
		fail(503, "DEPENDENCY_UNAVAILABLE")
		return
	}
	s.mu.Lock()
	gateway := s.mcpGateway
	s.mu.Unlock()
	if gateway == nil {
		fail(503, "DEPENDENCY_UNAVAILABLE")
		return
	}
	var response *http.Response
	var status int
	if r.Method == "PUT" {
		response, status, err = gateway.PutClientUpload(r.Context(), p, r.URL.Path, http.MaxBytesReader(c.Writer, r.Body, maxSize), r.ContentLength)
	} else {
		response, status, err = gateway.OpenClientDownload(r.Context(), p, r.URL.Path, r.URL.RawQuery, maxSize, func() error { return s.recheckArtifactIdentity(c, p) })
	}
	if response != nil {
		defer response.Body.Close()
	}
	if err != nil || response == nil || status != 200 {
		// Do not forward arbitrary downstream bodies or headers on rejection.
		code := "DEPENDENCY_UNAVAILABLE"
		switch status {
		case 400:
			code = "INVALID_ARGUMENT"
		case 403:
			code = "PERMISSION_DENIED"
		case 404:
			code = "NOT_FOUND"
		case 409:
			code = "CONTENT_NOT_READY"
		case 503:
			code = "DEPENDENCY_UNAVAILABLE"
		default:
			status = 502
		}
		fail(status, code)
		return
	}
	if r.Method == "PUT" {
		b, err := io.ReadAll(io.LimitReader(response.Body, 4097))
		if err != nil || len(b) > 4096 {
			fail(502, "DEPENDENCY_UNAVAILABLE")
			return
		}
		var upload struct {
			UploadID    string `json:"upload_id"`
			VersionID   string `json:"version_id"`
			ArtifactID  string `json:"artifact_id"`
			State       string `json:"state"`
			ContentPath string `json:"content_path"`
		}
		if strictjson.Decode(bytes.NewReader(b), 4096, &upload) != nil || !project.ValidID(upload.UploadID) || !project.ValidID(upload.VersionID) || !project.ValidID(upload.ArtifactID) || (upload.State != "prepared" && upload.State != "committed") || upload.ContentPath != "/v2/artifacts/uploads/"+upload.UploadID+"/content" || upload.ContentPath != r.URL.Path {
			fail(502, "DEPENDENCY_UNAVAILABLE")
			return
		}
		c.Data(200, "application/json", b)
		return
	}
	for _, key := range []string{"Content-Type", "Content-Length", "ETag"} {
		c.Header(key, response.Header.Get(key))
	}
	c.Header("Content-Disposition", "attachment")
	// Read through EOF even for empty objects. If transmission has started,
	// leave the advertised length unmet and never append JSON to a media file.
	if _, err := io.Copy(struct{ io.Writer }{c.Writer}, response.Body); err != nil && !c.Writer.Written() {
		for _, key := range []string{"Content-Type", "Content-Length", "Content-Disposition", "ETag"} {
			c.Writer.Header().Del(key)
		}
		if errors.Is(err, project.ErrForbidden) {
			fail(403, "PERMISSION_DENIED")
		} else {
			fail(502, "DEPENDENCY_UNAVAILABLE")
		}
	}
}
