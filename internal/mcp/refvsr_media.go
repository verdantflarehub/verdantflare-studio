package mcp

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

var refVSRRole = regexp.MustCompile("^refvsr_(source|first|reference(_[2-4])?|output|preview)$")

func RefVSRRole(role string) bool { return refVSRRole.MatchString(role) }

func RefVSRMIME(role, mime string) bool {
	switch role {
	case "refvsr_output", "refvsr_preview", "refvsr_source":
		return mime == "video/mp4"
	default:
		return RefVSRRole(role) && (mime == "image/jpeg" || mime == "image/png" || mime == "image/webp")
	}
}

// The server derives each binding from the actor's saved RefVSR task.
// A successful output receipt never grants access to its comparison file.
func (g *Gateway) refVSRMedia(ctx context.Context, p project.Principal, pid, task, role, fixed string) (project.ContentVersion, int, error) {
	var zero project.ContentVersion
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	kind := strings.TrimPrefix(role, "refvsr_")
	headers := map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}
	resp, status, err := g.legacyMediaContent(ctx, "video", "video.result", "/api/refvsr/"+task+"/"+kind, "", headers)
	if err != nil {
		return zero, status, err
	}
	defer resp.Body.Close()
	var binding struct {
		Project string `json:"project_id"`
		Task    string `json:"task_id"`
		Role    string `json:"role"`
		ID      string `json:"artifact_id"`
		SHA     string `json:"sha256"`
	}
	if status >= 500 {
		return zero, 503, project.ErrDependency
	}
	if status != 200 || strictjson.Decode(resp.Body, 4096, &binding) != nil || binding.Project != pid || binding.Task != task || binding.Role != kind || binding.ID != fixed || !projectTransferSHA(binding.SHA) {
		return zero, 403, project.ErrForbidden
	}
	v, err := g.resolveMediaID(ctx, p, pid, fixed)
	if err != nil {
		code, _ := desktopArtifactHTTPError(err)
		return zero, code, err
	}
	if v.SHA256 != binding.SHA || !RefVSRMIME(role, v.MIME) || v.Source.WorldDraftID != "" {
		return zero, 403, project.ErrForbidden
	}
	return v, 200, nil
}
