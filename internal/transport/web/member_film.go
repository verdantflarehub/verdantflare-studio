package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type memberFilmReader interface {
	CopyMemberFilm(context.Context, project.Principal, string, mcp.MemberFilm, io.Writer) error
}

func (s *Server) memberFilm(c *gin.Context, req *http.Request, p project.Principal, reader memberFilmReader) {
	if c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		c.Status(400)
		return
	}
	member := strings.HasPrefix(c.Param("path"), "/api/higgsfield/")
	// videoFilmPath has already checked the complete route.
	path := strings.TrimSuffix(c.Param("path"), "/content")
	task := path[strings.LastIndexByte(path, '/')+1:]
	ctx := c.Request.Context()
	req.URL.Path = strings.TrimSuffix(req.URL.Path, "/content") + "/receipt"
	req.Method, req.Body, req.ContentLength = http.MethodGet, nil, 0
	receipt := func() (mcp.MemberFilm, int) {
		var film mcp.MemberFilm
		req.Header.Set("X-Request-Id", uuid.Must(uuid.NewV7()).String())
		resp, err := s.proxyClient().Do(req)
		if err != nil {
			return film, 502
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case 401, 403, 404, 409:
			return film, resp.StatusCode
		case 200:
			if strictjson.Decode(resp.Body, 4096, &film) == nil && film.Task == task {
				return film, 200
			}
		}
		return film, 502
	}
	film, status := receipt()
	if status != 200 {
		c.Status(status)
		return
	}
	if reader == nil {
		c.Status(503)
		return
	}
	tmp, err := os.CreateTemp("", "studio-film-*.mp4")
	if err != nil {
		c.Status(503)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err = reader.CopyMemberFilm(ctx, p, task, film, tmp); err != nil {
		if errors.Is(err, project.ErrForbidden) {
			c.Status(403)
		} else {
			c.Status(502)
		}
		return
	}
	current, status := receipt()
	if status != 200 {
		c.Status(status)
		return
	}
	sid, _ := c.Cookie(cookieName)
	token, valid := s.getSession(ctx, sid)
	if !valid {
		c.Status(401)
		return
	}
	actor, admin, status := s.station.PrincipalWithAdmin(ctx, token, uuid.Must(uuid.NewV7()).String())
	if status != 200 || (!member && !admin) || actor.SubjectID != p.SubjectID || actor.OrganizationID != p.OrganizationID || current != film {
		c.Status(403)
		return
	}
	c.Header("Content-Type", "video/mp4")
	c.Header("Content-Disposition", `attachment; filename="`+task+`.mp4"`)
	http.ServeContent(c.Writer, c.Request, task+".mp4", time.Time{}, tmp)
}
