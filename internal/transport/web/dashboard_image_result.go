package web

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/transport/imageresult"
)

type dashboardImageResultService interface {
	ReadImageResult(context.Context, string, string, application.DashboardImageResultInput, application.DashboardContentGateway, application.ImageResultReader) application.Result
}

func (s *Server) enableDashboardImageResult(r *gin.Engine, dashboards DashboardService, gate func(*gin.Context) (string, bool), result func(*gin.Context, application.Result)) {
	r.POST("/studio/dashboards/:session_id/capabilities/image.result.read", func(c *gin.Context) {
		token, ok := gate(c)
		if !ok {
			return
		}
		service, ok := dashboards.(dashboardImageResultService)
		if !ok {
			result(c, application.Error(503, "CAPABILITY_UNAVAILABLE"))
			return
		}
		in, err := application.DecodeDashboardImageResult(c.Request.Body)
		if err != nil {
			result(c, application.Error(400, "INVALID_RESULT_REQUEST"))
			return
		}
		s.mu.Lock()
		gateway := s.mcpGateway
		s.mu.Unlock()
		if gateway == nil {
			result(c, application.Error(503, "RESULT_STATUS_UNAVAILABLE"))
			return
		}
		ctx := dashboard.WithIncludeNSFW(c.Request.Context(), c.GetHeader("X-VF-Include-NSFW") == "1")
		result(c, service.ReadImageResult(ctx, token, c.Param("session_id"), in, gateway, s.readImageResult))
	})
}

func (s *Server) readImageResult(ctx context.Context, principal project.Principal, projectID, artifactID string) (application.ImageResultStatus, int, error) {
	return s.readImageResultWithPreference(ctx, principal, projectID, artifactID, dashboard.IncludeNSFW(ctx))
}
func (s *Server) readMCPImageResult(ctx context.Context, principal project.Principal, projectID, artifactID string) (application.ImageResultStatus, int, error) {
	return s.readImageResultWithPreference(ctx, principal, projectID, artifactID, false)
}
func (s *Server) readImageResultWithPreference(ctx context.Context, principal project.Principal, projectID, artifactID string, include bool) (application.ImageResultStatus, int, error) {
	s.mu.Lock()
	cfg := s.imageConfig
	s.mu.Unlock()
	return imageresult.Read(ctx, s.proxyClient(), cfg.URL, cfg.Token, principal, projectID, artifactID, include)
}
