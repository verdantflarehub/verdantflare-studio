package web

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/verdantflarehub/verdantflare-studio/internal/application"
)

func TestImageSRRoutesUploadAndMIMEContracts(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/identity/login" {
			w.WriteHeader(201)
			_, _ = io.WriteString(w, `{"access_token":"sr-session-token"}`)
			return
		}
		_, _ = io.WriteString(w, `{"roles":["admin"]}`)
	}))
	defer core.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/sr/static/sr.css"):
			w.Header().Set("Content-Type", "text/css")
			_, _ = io.WriteString(w, "body{}")
		case strings.HasPrefix(r.URL.Path, "/sr/static/sr.js"):
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = io.WriteString(w, "(()=>{})();")
		case strings.HasPrefix(r.URL.Path, "/sr"):
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<!doctype html><html></html>")
		case r.URL.Path == "/artifacts/art-svg/content":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = io.WriteString(w, "<svg/>")
		case r.URL.Path == "/artifacts/art-png/thumbnail":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
		case r.URL.Path == "/api/sr/upload" || r.URL.Path == "/api/artifacts/upload":
			_, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"artifact_id":"art-uploaded"}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer upstream.Close()

	station, _ := application.NewStation(core.URL)
	router, server := NewServer(station, "https://studio.example", fstest.MapFS{})
	server.EnableImage(router, ImageConfig{URL: upstream.URL, Token: "sr-upstream-token"})

	// 1. Static /sr routes work without cookie and set CSP + nosniff
	for _, p := range []string{"/apps/image/sr", "/apps/image/sr/", "/apps/image/sr/new", "/apps/image/sr/tasks/imgtask-abc", "/apps/image/sr/static/sr.css", "/apps/image/sr/static/sr.js"} {
		req := httptest.NewRequest("GET", p, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("static %s got %d, want 200", p, w.Code)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("static %s missing nosniff", p)
		}
		if w.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("static %s missing CSP", p)
		}
	}
	// Reject non-allowlisted static/API paths
	for _, p := range []string{"/apps/image/sr/static/other.js", "/apps/image/api/sr/unknown"} {
		req := httptest.NewRequest("GET", p, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 404 {
			t.Fatalf("disallowed %s got %d, want 404", p, w.Code)
		}
	}

	// Login to obtain admin session cookie
	login := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{}`))
	login.Header.Set("Origin", "https://studio.example")
	login.Header.Set("Content-Type", "application/json")
	lw := httptest.NewRecorder()
	router.ServeHTTP(lw, login)
	cookie := lw.Result().Cookies()[0]

	// 2. SR read & write routes succeed for admin
	for _, tc := range []struct {
		method, path, body string
	}{
		{"GET", "/apps/image/api/sr/status", ""},
		{"GET", "/apps/image/api/sr/tasks?scale=2&limit=20", ""},
		{"GET", "/apps/image/api/sr/tasks/imgtask-1", ""},
		{"POST", "/apps/image/api/sr/tasks", `{"artifact_id":"art-1","scale":2,"creativity":3}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.AddCookie(cookie)
		req.Header.Set("Origin", "https://studio.example")
		if tc.method == "POST" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s %s got %d, want 200", tc.method, tc.path, w.Code)
		}
	}

	// 3. MIME strict allowlist on binary channel
	reqPng := httptest.NewRequest("GET", "/apps/image/artifacts/art-png/thumbnail?edge=320", nil)
	reqPng.AddCookie(cookie)
	wPng := httptest.NewRecorder()
	router.ServeHTTP(wPng, reqPng)
	if wPng.Code != 200 || wPng.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("png thumbnail got %d", wPng.Code)
	}
	reqSvg := httptest.NewRequest("GET", "/apps/image/artifacts/art-svg/content", nil)
	reqSvg.AddCookie(cookie)
	wSvg := httptest.NewRecorder()
	router.ServeHTTP(wSvg, reqSvg)
	if wSvg.Code != 502 {
		t.Fatalf("svg content should be rejected with 502, got %d", wSvg.Code)
	}

	// 4. Single-route 20 MiB upload on /api/sr/upload vs 1 MiB ceiling on /api/artifacts/upload
	makeMultipart := func(size int) ([]byte, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, _ := mw.CreateFormFile("file", "sample.png")
		_, _ = part.Write(bytes.Repeat([]byte("A"), size))
		_ = mw.Close()
		return buf.Bytes(), mw.FormDataContentType()
	}

	body2M, ct2M := makeMultipart(2 << 20)
	reqSr2M := httptest.NewRequest("POST", "/apps/image/api/sr/upload", bytes.NewReader(body2M))
	reqSr2M.AddCookie(cookie)
	reqSr2M.Header.Set("Origin", "https://studio.example")
	reqSr2M.Header.Set("Content-Type", ct2M)
	wSr2M := httptest.NewRecorder()
	router.ServeHTTP(wSr2M, reqSr2M)
	if wSr2M.Code != 200 {
		t.Fatalf("/api/sr/upload 2MiB got %d, want 200", wSr2M.Code)
	}

	// Old /api/artifacts/upload must STILL enforce 1 MiB
	reqOld2M := httptest.NewRequest("POST", "/apps/image/api/artifacts/upload", bytes.NewReader(body2M))
	reqOld2M.AddCookie(cookie)
	reqOld2M.Header.Set("Origin", "https://studio.example")
	reqOld2M.Header.Set("Content-Type", ct2M)
	wOld2M := httptest.NewRecorder()
	router.ServeHTTP(wOld2M, reqOld2M)
	if wOld2M.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("/api/artifacts/upload 2MiB want 413, got %d", wOld2M.Code)
	}
}
