package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
)

type dashboardContentService interface {
	ReadContent(context.Context, string, string, application.DashboardContentInput, application.DashboardContentGateway) application.Result
	DownloadContent(context.Context, string, string, string, application.DashboardContentGateway) (*http.Response, application.Result)
}

type dashboardContentWriter interface {
	WriteContent(context.Context, string, string, application.DashboardTextWrite, application.DashboardContentGateway) application.Result
}

type dashboardContentUploader interface {
	PrepareContentUpload(context.Context, string, string, application.DashboardUploadRequest, application.DashboardContentGateway) application.Result
	UploadContent(context.Context, string, string, application.DashboardUploadRequest, io.Reader, int64, application.DashboardContentGateway) application.Result
}

func (s *Server) enableDashboardContent(r *gin.Engine, dashboards DashboardService, gate func(*gin.Context) (string, bool), result func(*gin.Context, application.Result)) {
	service, supported := dashboards.(dashboardContentService)
	gateway := func() application.DashboardContentGateway {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.mcpGateway == nil {
			return nil
		}
		return s.mcpGateway
	}
	videoReference := func(c *gin.Context) {
		token, ok := gate(c)
		if !ok {
			return
		}
		writer, ok := dashboards.(interface {
			VideoReference(context.Context, string, string, io.Reader, io.Reader, int64, application.DashboardContentGateway) application.Result
		})
		req := c.Request
		put := req.Method == "PUT"
		metaCount := 0
		if put {
			metaCount = 1
		}
		if !ok || len(req.Header.Values("X-VF-Actor")) != 1 || len(req.Header.Values("Range")) != 0 || len(req.Header.Values("X-Artifact-Metadata")) != metaCount {
			result(c, application.Error(400, "INVALID_CONTENT_REQUEST"))
			return
		}
		var meta io.Reader = req.Body
		var body io.Reader
		if put {
			meta = strings.NewReader(req.Header.Get("X-Artifact-Metadata"))
			body = req.Body
		}
		result(c, writer.VideoReference(req.Context(), token, req.Header.Get("X-VF-Actor"), meta, body, req.ContentLength, gateway()))
	}
	r.POST(application.VideoReferencePath, videoReference)
	r.PUT(application.VideoReferencePath, videoReference)
	r.POST("/studio/dashboards/:session_id/artifacts/reference-preview", func(c *gin.Context) {
		token, ok := gate(c)
		if !ok {
			return
		}
		reader, ok := dashboards.(interface {
			PreviewReference(context.Context, string, string, io.Reader, application.DashboardContentGateway) ([]byte, string, application.Result)
		})
		if !ok || c.Request.Header.Get("Range") != "" {
			result(c, application.Error(400, "INVALID_CONTENT_REQUEST"))
			return
		}
		data, mime, out := reader.PreviewReference(c.Request.Context(), token, c.Param("session_id"), c.Request.Body, gateway())
		if out.Status != 200 {
			result(c, out)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "sandbox; default-src 'none'")
		c.Header("X-Request-ID", out.RequestID)
		c.Header("Content-Length", strconv.Itoa(len(data)))
		c.Data(200, mime, data)
	})
	r.POST("/studio/dashboards/:session_id/capabilities/artifact.write", func(c *gin.Context) {
		token, ok := gate(c)
		if !ok {
			return
		}
		writer, ok := dashboards.(dashboardContentWriter)
		if !ok {
			result(c, application.Error(503, "CAPABILITY_UNAVAILABLE"))
			return
		}
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, (4<<20)+1))
		var mode struct {
			Mode string `json:"mode"`
		}
		if err != nil || len(raw) > 4<<20 || json.Unmarshal(raw, &mode) != nil {
			result(c, application.Error(400, "INVALID_CONTENT_REQUEST"))
			return
		}
		if mode.Mode == "prepare_photo" || mode.Mode == "revoke_photo" || mode.Mode == "prepare" || mode.Mode == "prepare_media" {
			in, err := application.DecodeDashboardUpload(bytes.NewReader(raw))
			if err != nil {
				result(c, application.Error(400, "INVALID_CONTENT_REQUEST"))
				return
			}
			uploader, ok := dashboards.(dashboardContentUploader)
			if !ok {
				result(c, application.Error(503, "CAPABILITY_UNAVAILABLE"))
				return
			}
			result(c, uploader.PrepareContentUpload(c.Request.Context(), token, c.Param("session_id"), in, gateway()))
			return
		}
		in, err := application.DecodeDashboardTextWrite(bytes.NewReader(raw))
		if err != nil {
			result(c, application.Error(400, "INVALID_CONTENT_REQUEST"))
			return
		}
		result(c, writer.WriteContent(c.Request.Context(), token, c.Param("session_id"), in, gateway()))
	})
	r.PUT("/studio/dashboards/:session_id/uploads/:write_id", func(c *gin.Context) {
		token, ok := gate(c)
		if !ok {
			return
		}
		metadata := c.Request.Header.Values("X-Artifact-Metadata")
		if len(metadata) != 1 || len(metadata[0]) > 4096 || c.Request.Header.Get("Range") != "" {
			result(c, application.Error(400, "INVALID_CONTENT_REQUEST"))
			return
		}
		in, err := application.DecodeDashboardUpload(strings.NewReader(metadata[0]))
		if err != nil || in.WriteID != c.Param("write_id") || in.Size != c.Request.ContentLength {
			result(c, application.Error(400, "INVALID_CONTENT_REQUEST"))
			return
		}
		uploader, ok := dashboards.(dashboardContentUploader)
		if !ok {
			result(c, application.Error(503, "CAPABILITY_UNAVAILABLE"))
			return
		}
		result(c, uploader.UploadContent(c.Request.Context(), token, c.Param("session_id"), in, http.MaxBytesReader(c.Writer, c.Request.Body, in.Size), in.Size, gateway()))
	})
	r.POST("/studio/dashboards/:session_id/capabilities/artifact.read", func(c *gin.Context) {
		token, ok := gate(c)
		if !ok {
			return
		}
		if !supported {
			result(c, application.Error(503, "CAPABILITY_UNAVAILABLE"))
			return
		}
		in, err := application.DecodeDashboardContent(c.Request.Body)
		if err != nil {
			result(c, application.Error(400, "INVALID_CONTENT_REQUEST"))
			return
		}
		result(c, service.ReadContent(c.Request.Context(), token, c.Param("session_id"), in, gateway()))
	})
	r.GET("/studio/dashboards/:session_id/content/:handle", func(c *gin.Context) {
		token, ok := gate(c)
		if !ok {
			return
		}
		if !supported {
			result(c, application.Error(503, "CAPABILITY_UNAVAILABLE"))
			return
		}
		id, err := uuid.Parse(c.Param("handle"))
		if err != nil || id.Version() != 4 || id.String() != c.Param("handle") || c.Request.Header.Get("Range") != "" {
			result(c, application.Error(400, "INVALID_CONTENT_REQUEST"))
			return
		}
		response, out := service.DownloadContent(c.Request.Context(), token, c.Param("session_id"), id.String(), gateway())
		if out.Status != 200 {
			result(c, out)
			return
		}
		defer response.Body.Close()
		c.Header("X-Request-ID", out.RequestID)
		c.Header("Content-Type", response.Header.Get("Content-Type"))
		c.Header("Content-Length", strconv.FormatInt(response.ContentLength, 10))
		c.Header("Content-Disposition", "attachment")
		c.Header("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
		c.Status(200)
		_, _ = io.CopyN(c.Writer, response.Body, response.ContentLength)
	})
}
