package web

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

func (s *Server) localMembers(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	fail := func(status int, code string) {
		out := application.Error(status, code)
		c.Header("X-Request-ID", out.RequestID)
		c.Data(out.Status, "application/json", out.Data)
	}
	r := c.Request
	for _, key := range []string{"Authorization", "X-User-Id", "X-Organization-Id", "X-Organization-Admin", "Content-Encoding"} {
		if len(r.Header.Values(key)) != 0 {
			fail(400, "INVALID_ARGUMENT")
			return
		}
	}
	origins, sites := r.Header.Values("Origin"), r.Header.Values("Sec-Fetch-Site")
	if len(origins) > 1 || len(sites) > 1 || (len(origins) == 1 && origins[0] != s.origin) || (len(sites) == 1 && sites[0] != "same-origin" && sites[0] != "none") || (r.Method == http.MethodPost && len(origins) != 1) || (r.Method == http.MethodGet && len(origins) == 0 && (len(sites) != 1 || sites[0] != "same-origin")) {
		fail(403, "PERMISSION_DENIED")
		return
	}
	if r.URL.ForceQuery || strings.Contains(r.URL.EscapedPath(), "%") || strings.Contains(r.URL.Path, "\\") {
		fail(400, "INVALID_ARGUMENT")
		return
	}
	for _, key := range []string{"Idempotency-Key", "If-Match"} {
		if len(r.Header.Values(key)) > 1 {
			fail(400, "INVALID_ARGUMENT")
			return
		}
	}
	id, action := c.Param("member_id"), c.Param("member_action")
	public := r.URL.Path == "/studio/member-activation/v1"
	token := ""
	if public {
		action = "activate"
		if len(r.Header.Values("Idempotency-Key")) > 0 || len(r.Header.Values("If-Match")) > 0 {
			fail(400, "INVALID_ARGUMENT")
			return
		}
	} else {
		cookies := r.CookiesNamed(cookieName)
		if len(cookies) != 1 {
			fail(401, "UNAUTHENTICATED")
			return
		}
		var ok bool
		token, ok = s.getSession(r.Context(), cookies[0].Value)
		if !ok {
			fail(401, "UNAUTHENTICATED")
			return
		}
	}
	after := ""
	var body []byte
	if r.Method == http.MethodGet {
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(q) > 1 {
			fail(400, "INVALID_ARGUMENT")
			return
		}
		if len(q) > 0 {
			values := q["after"]
			if len(values) != 1 || !project.ValidID(values[0]) {
				fail(400, "INVALID_ARGUMENT")
				return
			}
			after = values[0]
		}
		if r.Body != nil {
			b, err := io.ReadAll(io.LimitReader(r.Body, 1))
			if err != nil || len(b) > 0 {
				fail(400, "INVALID_ARGUMENT")
				return
			}
		}
	} else {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if len(r.Header.Values("Content-Type")) != 1 || err != nil || media != "application/json" || r.URL.RawQuery != "" {
			fail(400, "INVALID_ARGUMENT")
			return
		}
		if public {
			var in struct {
				Username       string `json:"username"`
				ActivationCode string `json:"activation_code"`
				Password       string `json:"password"`
			}
			if strictjson.Decode(r.Body, 4096, &in) != nil {
				fail(400, "INVALID_ARGUMENT")
				return
			}
			body, _ = json.Marshal(in)
		} else if id == "" {
			if len(r.Header.Values("If-Match")) > 0 {
				fail(400, "INVALID_ARGUMENT")
				return
			}
			var in struct {
				Username string `json:"username"`
			}
			if strictjson.Decode(r.Body, 4096, &in) != nil {
				fail(400, "INVALID_ARGUMENT")
				return
			}
			body, _ = json.Marshal(in)
		} else {
			if len(r.Header.Values("Idempotency-Key")) > 0 || !project.ValidID(id) || (action != "activation" && action != "disable") {
				fail(400, "INVALID_ARGUMENT")
				return
			}
			if strictjson.Decode(r.Body, 4096, &struct{}{}) != nil {
				fail(400, "INVALID_ARGUMENT")
				return
			}
			body = []byte("{}")
		}
	}
	out := s.station.LocalMembers(r.Context(), token, r.Method, id, action, r.Header.Get("Idempotency-Key"), r.Header.Get("If-Match"), after, body)
	c.Header("X-Request-ID", out.RequestID)
	c.Data(out.Status, "application/json", out.Data)
}
