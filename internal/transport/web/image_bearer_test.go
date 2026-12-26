package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/verdantflarehub/verdantflare-studio/internal/application"
)

func TestImageContentBearer(t *testing.T) {
	const token = "existing-mcp-user-token"
	const path = "/apps/image/artifacts/art-0123456789abcdef/content"
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer upstream.Close()
	router, server := NewServer(bearerStation(t, token), "https://studio.example", fstest.MapFS{})
	server.EnableImage(router, ImageConfig{upstream.URL, "image-service-token"})
	for _, tc := range []struct {
		name, method, path, auth, body, site, user string
		want                                       int
	}{
		{"valid", "GET", path, "Bearer " + token, "", "", "", 410},
		{"alias", "GET", "/studio" + path, "Bearer " + token, "", "", "", 410},
		{"anonymous", "GET", path, "", "", "", "", 401},
		{"invalid", "GET", path, "Bearer wrong", "", "", "", 410},
		{"cross-site", "GET", path, "Bearer " + token, "", "cross-site", "", 403},
		{"same-site", "GET", path, "Bearer " + token, "", "same-site", "", 410},
		{"query", "GET", path + "?url=anything", "Bearer " + token, "", "", "", 410},
		{"body", "GET", path, "Bearer " + token, "{}", "", "", 410},
		{"encoded", "GET", strings.Replace(path, "art-", "%61rt-", 1), "Bearer " + token, "", "", "", 404},
		{"forged-identity", "GET", path, "Bearer " + token, "", "", "forged", 410},
		{"dashboard-not-expanded", "GET", "/apps/image/api/tasks", "Bearer " + token, "", "", "", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.auth != "" {
				r.Header.Set("Authorization", tc.auth)
			}
			r.Header.Set("Sec-Fetch-Site", tc.site)
			r.Header.Set("X-User-Id", tc.user)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status = %d; want %d", w.Code, tc.want)
			}
			if calls != before {
				t.Fatal("denied request reached Image")
			}
		})
	}
}

func TestImageIdentityForwardingAndMemberReadBoundary(t *testing.T) {
	const userID = "01945c00-0000-7000-8000-000000000011"
	const orgID = "01945c00-0000-7000-8000-000000000022"
	role := "member"
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/identity/login" {
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"access_token":"member-token"}`))
			return
		}
		_, _ = w.Write([]byte(`{"user_id":"` + userID + `","organization_id":"` + orgID + `","roles":["` + role + `"]}`))
	}))
	defer core.Close()

	var seenUser, seenOrg, seenReq string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUser = r.Header.Get("X-User-Id")
		seenOrg = r.Header.Get("X-Organization-Id")
		seenReq = r.Header.Get("X-Request-Id")
		if strings.Contains(r.URL.Path, "/artifacts/") {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	station, err := application.NewStation(core.URL)
	if err != nil {
		t.Fatal(err)
	}
	router, server := NewServer(station, "https://studio.example", fstest.MapFS{})
	server.EnableImage(router, ImageConfig{URL: upstream.URL, Token: "image-service-token"})

	loginReq := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{}`))
	loginReq.Header.Set("Origin", "https://studio.example")
	loginReq.Header.Set("Content-Type", "application/json")
	lw := httptest.NewRecorder()
	router.ServeHTTP(lw, loginReq)
	cookie := lw.Result().Cookies()[0]
	for _, prefix := range []string{"/apps/image", "/studio/apps/image"} {
		for _, tc := range []struct {
			method, path string
			want         int
		}{
			{"GET", "/artifacts/art-0123456789abcdef/content", 410}, {"POST", "/api/sr/upload", 400},
		} {
			req := httptest.NewRequest(tc.method, prefix+tc.path, nil)
			req.AddCookie(cookie)
			req.Header.Set("Origin", "https://studio.example")
			req.Header.Set("Range", "bytes=0-4")
			req.Header.Add("Authorization", "")
			req.Header.Add("Authorization", "Bearer test")
			out := httptest.NewRecorder()
			router.ServeHTTP(out, req)
			if out.Code != tc.want {
				t.Fatalf("mixed credentials %s: %d", tc.path, out.Code)
			}
		}
	}

	// 1. Verified non-admin member can read artifact thumbnail/content & task detail,
	//    and Studio forwards verified X-User-Id + X-Organization-Id + X-Request-Id.
	for _, p := range []string{
		"/apps/image/artifacts/art-0123456789abcdef/content",
		"/apps/image/artifacts/art-0123456789abcdef/thumbnail?edge=320",
		"/apps/image/api/tasks/imgtask-1",
	} {
		seenUser, seenOrg, seenReq = "", "", ""
		req := httptest.NewRequest("GET", p, nil)
		req.Header.Set("Origin", "https://studio.example")
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("member GET %s got %d, want 200", p, w.Code)
		}
		if seenUser != userID || seenOrg != orgID || seenReq == "" {
			t.Fatalf("identity not forwarded for %s: user=%q org=%q req=%q", p, seenUser, seenOrg, seenReq)
		}
	}

	// 2. Forged X-User-Id / X-Organization-Id on cookie request is rejected with 403.
	forged := httptest.NewRequest("GET", "/apps/image/artifacts/art-0123456789abcdef/content", nil)
	forged.Header.Set("Origin", "https://studio.example")
	forged.Header.Set("X-User-Id", "forged-user")
	forged.AddCookie(cookie)
	fw := httptest.NewRecorder()
	router.ServeHTTP(fw, forged)
	if fw.Code != 403 {
		t.Fatalf("forged X-User-Id got %d, want 403", fw.Code)
	}

	// 3. Non-admin member cannot invoke admin write routes.
	writeReq := httptest.NewRequest("POST", "/apps/image/api/tasks/imgtask-1/delete", strings.NewReader(`{}`))
	writeReq.Header.Set("Origin", "https://studio.example")
	writeReq.Header.Set("Content-Type", "application/json")
	writeReq.AddCookie(cookie)
	ww := httptest.NewRecorder()
	router.ServeHTTP(ww, writeReq)
	if ww.Code != 403 {
		t.Fatalf("member POST delete got %d, want 403", ww.Code)
	}
}
