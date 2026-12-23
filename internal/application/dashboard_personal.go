package application

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func personalHistory(app, path string) bool {
	switch app {
	case "image-mcp", "video-mcp", "music-mcp":
	default:
		return false
	}
	switch strings.TrimPrefix(path, "/"+strings.TrimSuffix(app, "-mcp")) {
	case "/api/tasks", "/api/tasks/query", "/api/tasks/stats", "/api/dashboard", "/api/dashboard/query":
		return true
	}
	return false
}

func personalProject(ctx context.Context, g DashboardContentGateway, p project.Principal) (string, error) {
	data, err := mediaCall(ctx, g, p, "project.creation_space", map[string]any{"action": "lookup"}, "")
	if err != nil {
		return "", err
	}
	var space struct {
		State   string `json:"state"`
		Project string `json:"project_id"`
	}
	if json.Unmarshal(data, &space) == nil {
		if space.State == "ready" && project.ValidID(space.Project) {
			return space.Project, nil
		}
		if (space.State == "absent" || space.State == "preparing") && space.Project == "" {
			return "none", nil
		}
	}
	return "", errors.New("invalid creation space")
}
