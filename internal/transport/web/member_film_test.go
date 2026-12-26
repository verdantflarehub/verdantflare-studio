package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type filmFixture struct{}

func (filmFixture) CopyMemberFilm(_ context.Context, _ project.Principal, _ string, _ mcp.MemberFilm, dst io.Writer) error {
	_, err := io.WriteString(dst, "movie")
	return err
}

func TestMemberFilmRelease(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	user, org := id(), id()
	task := "video_task_" + strings.Repeat("a", 32)
	path := "/api/higgsfield/tasks/" + task + "/content"
	role := "viewer"
	mode := ""
	calls := 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == strings.TrimSuffix(path, "content")+"receipt" {
			calls++
			if r.Method != "GET" || r.Header.Get("Range") != "" {
				t.Error("forwarded client request")
			}
			if mode == "denied" && calls == 2 {
				w.WriteHeader(403)
				return
			}
			film := mcp.MemberFilm{Task: task, Size: 5}
			if mode == "changed" && calls == 2 {
				film.Size++
			}
			json.NewEncoder(w).Encode(film)
			return
		}
		if mode == "logout" {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"station_id": id(), "session_id": id(), "user_id": user, "organization_id": org, "organization_name": "fixture", "username": "fixture", "roles": []string{role}, "scopes": []string{"identity:read"}, "issued_at": time.Now().Add(-time.Minute), "expires_at": time.Now().Add(time.Hour), "policy_version": 1, "revocation_version": 0, "request_id": "fixture"})
	}))
	defer peer.Close()
	station, _ := application.NewStation(peer.URL)
	s := &Server{station: station, sessions: map[string]session{}}
	s.saveSession(t.Context(), "sid", "token")
	for _, mode = range []string{"ok", "changed", "denied", "logout", "demoted", "admin"} {
		if mode == "demoted" || mode == "admin" {
			path = "/api/tasks/" + task + "/content"
		}
		if mode == "admin" {
			role = "admin"
		}
		calls = 0
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", path, nil)
		c.Request.AddCookie(&http.Cookie{Name: cookieName, Value: "sid"})
		c.Request.Header.Set("Range", "bytes=1-3")
		c.Params = gin.Params{{Key: "path", Value: path}}
		req, _ := http.NewRequest("GET", peer.URL+path, nil)
		s.memberFilm(c, req, project.Principal{SubjectID: user, OrganizationID: org, RequestID: id()}, filmFixture{})
		c.Writer.WriteHeaderNow()
		if mode == "ok" || mode == "admin" {
			if w.Code != 206 || w.Body.String() != "ovi" {
				t.Fatal(w.Code, w.Body.String())
			}
		} else if w.Code != 403 || w.Body.Len() != 0 {
			t.Fatal(mode, w.Code, w.Body.String())
		}
		if calls != 2 {
			t.Fatal(calls)
		}
	}
}
