package application

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type shotInputTarget struct {
	Project  string `json:"project_id"`
	Revision string `json:"revision_id"`
	Episode  string `json:"episode"`
	Scene    string `json:"scene"`
	Shot     string `json:"shot"`
	File     string `json:"file_id"`
	Version  string `json:"version_id"`
}

// No import, provider configuration, instructions or file content crosses
// this boundary. Capability lookup alone never authorizes a paid request.
func inspectImageInput(ctx context.Context, g DashboardContentGateway, p project.Principal, request, source []byte) ([]byte, error) {
	var in shotInputTarget
	var frame struct {
		Target shotInputTarget `json:"target"`
		MIME   string          `json:"mime"`
		Size   int64           `json:"size"`
	}
	if !p.Valid() || json.Unmarshal(request, &in) != nil || json.Unmarshal(source, &frame) != nil || in != frame.Target ||
		!project.ValidID(in.Project) || !project.ValidID(in.Revision) || !project.ValidID(in.File) || !project.ValidID(in.Version) ||
		in.Episode == "" || in.Scene == "" || in.Shot == "" || frame.MIME == "" || frame.Size <= 0 {
		return nil, errors.New("invalid shot binding")
	}
	state := "unknown"
	if g != nil {
		limited, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		data, err := mediaCall(limited, g, p, "image.capabilities", map[string]any{}, "")
		var info struct {
			Import struct {
				Formats []string `json:"formats"`
				Maximum int64    `json:"max_image_bytes"`
				Single  int64    `json:"max_single_call_bytes"`
				Chunk   int64    `json:"max_chunk_bytes"`
			} `json:"import"`
		}
		if err == nil && json.Unmarshal(data, &info) == nil {
			options := info.Import
			if len(options.Formats) > 0 && options.Maximum > 0 && options.Single > 0 {
				switch {
				case !slices.Contains(options.Formats, frame.MIME):
					state = "unsupported"
				case frame.Size > options.Maximum:
					state = "too_large"
				case frame.Size <= options.Single:
					state = "single"
				case options.Chunk > 0:
					state = "chunked"
				}
			}
		}
	}
	return json.Marshal(map[string]any{"target": in, "input_state": state})
}
