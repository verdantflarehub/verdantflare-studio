package mcp

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// Use the read-only receipt route. Polling a provider for a dashboard read
// could start collection and must not be part of authorization.
func (g *Gateway) VideoMedia(ctx context.Context, p project.Principal, pid, task, role, fixed string) (project.ContentVersion, int, error) {
	var zero project.ContentVersion
	operator := strings.HasPrefix(task, "vec-") || telaTask.MatchString(task)
	if !p.Valid() || !project.ValidID(pid) || !validMediaID(fixed) || (!videoReferenceTask.MatchString(task) && !telaTask.MatchString(task)) || (role != "" && operator) {
		return zero, 400, project.ErrInvalid
	}
	suffix := "/receipt"
	switch role {
	case "original", "corrected":
		suffix = "/order/" + role
	case "":
	default:
		return zero, 400, project.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	headers := map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}
	resp, status, err := g.legacyMediaContent(ctx, "video", "video.result", "/api/tasks/"+task+suffix, "", headers)
	if err != nil {
		return zero, status, err
	}
	defer resp.Body.Close()
	var film MemberFilm
	if status != 200 || strictjson.Decode(resp.Body, 4096, &film) != nil || film.Project != pid || film.Fixed != fixed || (operator && (film.Source.RunID != task || film.Source.TaskID != "")) {
		return zero, 403, project.ErrForbidden
	}
	v, err := g.verifyFilmVersion(ctx, p, task, film)
	if err != nil {
		status, _ = desktopArtifactHTTPError(err)
		return zero, status, err
	}
	if role != "" && (v.CreatedBy != p.SubjectID || !memberOrder.MatchString(v.Source.RunID)) {
		return zero, 403, project.ErrForbidden
	}
	return v, 200, nil
}

func (g *Gateway) DownloadVideoMedia(ctx context.Context, p project.Principal, pid, task, role string, v project.ContentVersion) (*http.Response, int, error) {
	current, status, err := g.VideoMedia(ctx, p, pid, task, role, "vfa1_"+v.VersionID)
	if err != nil || status != 200 {
		return nil, status, err
	}
	if current.ContentRef != v.ContentRef || current.Source != v.Source || current.SHA256 != v.SHA256 || current.Size != v.Size || current.MIME != v.MIME {
		return nil, 403, project.ErrForbidden
	}
	q := url.Values{"store_id": {current.StoreID}, "artifact_id": {current.ArtifactID}}
	return g.transfer(ctx, p, "GET", "/v2/artifacts/"+current.VersionID+"/content", q.Encode(), nil, 0, "", "")
}
