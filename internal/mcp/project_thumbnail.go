package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"golang.org/x/image/webp"
)

const projectThumbnailPath = "/internal/v1/project/thumbnail"

type thumbnailStatus int

func (thumbnailStatus) Error() string { return "project preview unavailable" }

// ProjectThumbnail is for the authenticated dashboard, never an MCP route.
func (g *Gateway) ProjectThumbnail(ctx context.Context, p project.Principal, pid, revision, file string, edge int, poster bool) ([]byte, int) {
	if !project.ValidID(pid) || !project.ValidID(revision) || !project.ValidID(file) || edge != 320 && edge != 640 {
		return nil, 400
	}
	args := map[string]any{"project_id": pid, "revision_id": revision, "file_id": file, "edge": edge}
	if poster {
		args["preview"] = "poster"
	}
	var out struct {
		MIME string `json:"mime"`
		Data string `json:"data"`
	}
	err := g.scopedJSON(ctx, p, "project", http.MethodPost, projectThumbnailPath, pid, "", args, &out)
	switch err {
	case nil:
	case project.ErrInvalid:
		return nil, 400
	case project.ErrForbidden:
		return nil, 403
	case project.ErrNotFound:
		return nil, 404
	case project.ErrNotReady:
		return nil, 409
	default:
		if status, ok := err.(thumbnailStatus); ok {
			return nil, int(status)
		}
		return nil, 503
	}
	b, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil || out.MIME != "image/webp" || len(b) > 4<<20 {
		return nil, 502
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > edge || cfg.Height > edge {
		return nil, 502
	}
	return b, 200
}
