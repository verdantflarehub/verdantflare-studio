package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/url"
	"regexp"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// MemberFilm is issued by Video for a visible, completed Higgsfield task.
type MemberFilm struct {
	Task    string         `json:"task_id"`
	Project string         `json:"project_id"`
	Fixed   string         `json:"artifact_id"`
	Source  project.Source `json:"source"`
	SHA     string         `json:"sha256"`
	Size    int64          `json:"size"`
}

var memberOrder = regexp.MustCompile(`^video_order_[0-9a-f]{32}$`)

// CopyMemberFilm writes to private staging only. The caller rechecks the
// Video receipt and browser session before releasing any bytes.
func (g *Gateway) CopyMemberFilm(ctx context.Context, p project.Principal, task string, film MemberFilm, dst io.Writer) error {
	v, err := g.memberVersion(ctx, p, task, film)
	if err != nil {
		return err
	}
	q := url.Values{"store_id": {v.StoreID}, "artifact_id": {v.ArtifactID}}
	resp, status, err := g.transfer(ctx, p, "GET", "/v2/artifacts/"+v.VersionID+"/content", q.Encode(), nil, 0, "", "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if status == 403 || status == 404 || status == 401 {
		return project.ErrForbidden
	}
	if status != 200 || resp.ContentLength >= 0 && resp.ContentLength != v.Size || resp.Uncompressed || (resp.Header.Get("Content-Encoding") != "" && resp.Header.Get("Content-Encoding") != "identity") {
		return project.ErrDependency
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(resp.Body, v.Size+1))
	if err != nil || n != v.Size || hex.EncodeToString(h.Sum(nil)) != v.SHA256 {
		return project.ErrDependency
	}
	return nil
}

func (g *Gateway) memberVersion(ctx context.Context, p project.Principal, task string, film MemberFilm) (project.ContentVersion, error) {
	if !videoReferenceTask.MatchString(task) {
		return project.ContentVersion{}, project.ErrForbidden
	}
	return g.verifyFilmVersion(ctx, p, task, film)
}

func (g *Gateway) verifyFilmVersion(ctx context.Context, p project.Principal, task string, film MemberFilm) (project.ContentVersion, error) {
	src := project.Source{Kind: "task_output", ServiceID: "video", ProjectID: film.Project, RunID: film.Source.RunID, TaskID: film.Source.TaskID}
	if !p.Valid() || film.Task != task || film.Source != src || !(memberOrder.MatchString(src.RunID) || src.RunID == task) || !projectTransferSHA(film.SHA) || film.Size < 1 || film.Size > 1<<30 {
		return project.ContentVersion{}, project.ErrForbidden
	}
	v, err := g.resolveMediaID(ctx, p, film.Project, film.Fixed)
	if err != nil {
		return project.ContentVersion{}, err
	}
	if v.Source != src || v.Size != film.Size || v.SHA256 != film.SHA || v.MIME != "video/mp4" {
		return project.ContentVersion{}, project.ErrForbidden
	}

	return v, nil
}
