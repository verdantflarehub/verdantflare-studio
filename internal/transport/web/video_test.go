package web

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestVideoIsolation(t *testing.T) {
	role := "admin"
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	user, org := id(), id()
	revoked := false
	calls := 0
	upstreamCache := ""
	upstreamStatus, upstreamType, upstreamBody := 200, "application/json", `{"ok":true}`
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/identity/login" {
			w.WriteHeader(201)
			w.Write([]byte(`{"access_token":"core-secret"}`))
			return
		}
		if revoked {
			w.WriteHeader(401)
			w.Write([]byte(`{"code":"UNAUTHENTICATED"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer core-secret" {
			t.Error("missing core auth")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"station_id": id(), "session_id": id(), "user_id": user, "organization_id": org, "organization_name": "fixture", "username": "fixture", "roles": []string{role}, "scopes": []string{"identity:read"}, "issued_at": time.Now().Add(-time.Minute), "expires_at": time.Now().Add(time.Hour), "policy_version": 1, "revocation_version": 0, "request_id": "fixture"})
	}))
	defer core.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if strings.HasPrefix(r.URL.Path, "/api/") && (r.Header.Get("X-User-Id") != user || r.Header.Get("X-Organization-Id") != org) {
			t.Error("missing verified actor")
		}
		if values, ok := r.Header["Range"]; ok && (len(values) == 0 || values[0] == "") {
			t.Error("empty Range header breaks Starlette FileResponse")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Authorization") != "Bearer video-secret" {
			t.Error("missing video auth")
		}
		if r.Header.Get("Cookie") != "" {
			t.Error("host cookie leaked")
		}
		w.Header().Set("Content-Type", upstreamType)
		if upstreamCache != "" {
			w.Header().Set("Cache-Control", upstreamCache)
		}
		w.Header().Set("ETag", `"video-fixture"`)
		w.WriteHeader(upstreamStatus)
		w.Write([]byte(upstreamBody))
	}))
	defer upstream.Close()
	station, _ := application.NewStation(core.URL)
	var assets fs.FS = fstest.MapFS{}
	router := New(station, "https://studio.example", assets, VideoConfig{upstream.URL, "video-secret"})
	call := func(method, path, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
		body := `{}`
		if strings.HasSuffix(path, "/attempt") {
			body = `{"project_id":"` + id() + `","idempotency_key":"key"}`
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("X-User-Id", "spoofed")
		r.Header.Set("X-Organization-Id", "spoofed")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	w := call("POST", "/api/login", "https://studio.example", nil)
	cookie := w.Result().Cookies()[0]
	for _, prefix := range []string{"/apps/video", "/studio/apps/video"} {
		for _, tc := range []struct {
			method, path string
			want         int
		}{
			{"GET", "/api/tasks/task_1/content", 410}, {"POST", "/api/higgsfield/imports/chunk", 400},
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

	for _, prefix := range []string{"/apps/video", "/studio/apps/video"} {
		fixed := "vfa1_" + id()
		for _, tc := range []struct {
			path, body string
			status     int
		}{
			{"/api/artifacts/import", `{"source_url":"https://example.invalid"}`, 410},
			{"/api/tasks", `{"source_url":"https://example.invalid"}`, 400},
			{"/api/tasks", `{"references":{"images":[{"artifact_id":"art_private","purpose":"identity"}]}}`, 400},
			{"/api/tasks", `{"references":{"images":[{"artifact_id":"` + fixed + `","purpose":"first_frame","content_base64":"bad"}]}}`, 400},
			{"/api/tasks", `{"postprocess":{"interpolate":{"profile":"rife_2x","url":"bad"}}}`, 400},
			{"/api/tasks", `{"model":"comfyui:test","workflow_params":{"image":{"content_ref":"bad"}}}`, 400},
			{"/api/tasks", `{"model":"comfyui:test","workflow_params":{"first_frame":"` + fixed + `"}}`, 200},
			{"/api/tasks", `{"references":{},"references":{}}`, 400},
			{"/api/tasks", `{"references":{"images":[{"artifact_id":"` + fixed + `","purpose":"first_frame"}]}}`, 200},
		} {
			before := calls
			r := httptest.NewRequest("POST", prefix+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "https://studio.example")
			r.AddCookie(cookie)
			out := httptest.NewRecorder()
			router.ServeHTTP(out, r)
			if out.Code != tc.status || (calls != before) != (tc.status == 200) {
				t.Fatalf("%s: %d upstream %d", tc.path, out.Code, calls-before)
			}
		}
	}
	if call("GET", "/apps/video/api/dashboard", "", nil).Code != 401 {
		t.Fatal("anonymous data access")
	}
	if call("GET", "/apps/video/api/dashboard", "", cookie).Code != 200 {
		t.Fatal("authorized read failed")
	}
	if call("GET", "/studio/apps/video/api/dashboard", "", cookie).Code != 200 {
		t.Fatal("authorized legacy read failed")
	}
	if w := call("GET", "/studio/apps/video/api/dashboard", "", cookie); w.Header().Get("ETag") != `"video-fixture"` {
		t.Fatal("gateway dropped the upstream entity validator")
	}
	if call("GET", "/apps/video/api/capabilities", "", nil).Code != 401 {
		t.Fatal("anonymous capabilities access")
	}
	if call("GET", "/apps/video/api/capabilities", "", cookie).Code != 200 {
		t.Fatal("authorized capabilities read failed")
	}
	if w := call("GET", "/apps/video/api/tasks/task_1/content", "", cookie); w.Code != 503 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing Artifact gateway must fail closed: code=%d cc=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	if w := call("GET", "/apps/video/api/tasks/task_1/thumbnail", "", cookie); w.Code != 200 || w.Header().Get("Cache-Control") != "private, max-age=2592000, immutable" {
		t.Fatalf("thumbnail read denied or missing immutable cache header: code=%d cc=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	upstreamCache = "private, no-store"
	if w := call("GET", "/apps/video/api/tasks/task_1/thumbnail", "", cookie); w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("restricted preview cached")
	}
	revoked = true
	if w := call("GET", "/apps/video/api/tasks/task_1/thumbnail", "", cookie); w.Code != 401 {
		t.Fatal("revoked preview", w.Code)
	}
	revoked = false
	upstreamCache = ""
	before := calls
	if call("GET", "/apps/video/api/model-catalog", "", nil).Code != 401 {
		t.Fatal("anonymous catalog access")
	}
	if call("GET", "/apps/video/api/model-catalog", "", cookie).Code != 200 {
		t.Fatal("authorized catalog read failed")
	}
	for _, path := range []string{"/api/model-catalog/extra", "/dashboard/frontend/model-catalog-secret.js"} {
		if call("GET", "/apps/video"+path, "", cookie).Code != 404 {
			t.Fatal("catalog allowlist too broad", path)
		}
	}
	if call("POST", "/apps/video/api/model-catalog", "https://studio.example", cookie).Code != 404 {
		t.Fatal("catalog write accepted")
	}
	for _, path := range []string{"/dashboard/frontend/model-catalog.js", "/dashboard/frontend/model-catalog.css", "/dashboard/frontend/assets/index-Ab12_Cd34.js", "/dashboard/frontend/assets/index-Ab12_Cd34.css"} {
		if call("GET", "/apps/video"+path, "", nil).Code != 200 {
			t.Fatal("catalog asset denied", path)
		}
	}
	before = calls
	if call("POST", "/apps/video/api/capabilities", "https://studio.example", cookie).Code != 404 || calls != before {
		t.Fatal("capabilities must remain read only")
	}
	for _, path := range []string{"/api/capabilities/secrets", "/runtime-artifacts/x/content", "/mcp", "/api/../identity/me", "/dashboard/static/no.js", "/dashboard/frontend/no.js", "/dashboard/frontend/assets/index-Ab12.js.map", "/dashboard/frontend/assets/sub/index.js", "/dashboard/frontend/assets/secret.json"} {
		before := calls
		if call("GET", "/apps/video"+path, "", cookie).Code != 404 || calls != before {
			t.Fatal("allowlist bypass", path)
		}
	}
	if call("POST", "/apps/video/api/tasks", "https://evil.example", cookie).Code != 403 {
		t.Fatal("CSRF")
	}
	role = "viewer"
	if call("GET", "/apps/video/api/tasks/task_1/content", "", cookie).Code != 403 {
		t.Fatal("admin required for management film")
	}
	for _, path := range []string{"projects", "capabilities", "assets", "tasks", "tasks/task_1", "tasks/task_1/thumbnail"} {
		if call("GET", "/apps/video/api/higgsfield/"+path, "", cookie).Code != 200 {
			t.Fatal("member read denied", path)
		}
	}
	for _, prefix := range []string{"/apps/video", "/studio/apps/video"} {
		for _, suffix := range []string{"/content", "/receipt"} {
			out := call("GET", prefix+"/api/higgsfield/tasks/task_1"+suffix, "", cookie)
			if out.Code == 200 || out.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("unverified member film", out.Code)
			}
		}
		asset := prefix + "/api/higgsfield/assets/vfa1_" + id()
		out := call("GET", asset+"/thumbnail", "", cookie)
		if out.Code != 200 || out.Header().Get("Cache-Control") != "no-store" || call("GET", asset+"/content", "", cookie).Code != 404 {
			t.Fatal("member thumbnail boundary", out.Code)
		}
		for _, tc := range []struct {
			path, body string
			want       int
		}{
			{"assets/bind", `{"artifact_id":"vfa1_` + id() + `","project_id":"` + id() + `","kind":"image"}`, 200},
			{"assets/bind", `{"artifact_id":"art_private","project_id":"` + id() + `","kind":"video"}`, 400},
			{"assets/bind", `{"artifact_id":"vfa1_` + id() + `","project_id":"` + id() + `","kind":"image","url":"bad"}`, 400},
			{"tasks", `{"references":{"images":[{"artifact_id":"art_old","purpose":"identity"}]}}`, 400},
			{"preflight", `{"references":{"images":[{"artifact_id":"art_old","purpose":"identity"}]}}`, 400},
		} {
			before := calls
			req := httptest.NewRequest("POST", prefix+"/api/higgsfield/"+tc.path, strings.NewReader(tc.body))
			req.AddCookie(cookie)
			req.Header.Set("Origin", "https://studio.example")
			req.Header.Set("Content-Type", "application/json")
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			if resp.Code != tc.want || (calls != before) != (tc.want == 200) {
				t.Fatal(tc.path, resp.Code, calls-before)
			}
		}
		for _, op := range []string{"prepare", "chunk", "status", "commit"} {
			before := calls
			if call("POST", prefix+"/api/higgsfield/imports/"+op, "https://studio.example", cookie).Code != 410 || calls != before {
				t.Fatal("old member upload forwarded", op)
			}
		}
	}
	for _, path := range []string{"preflight", "tasks", "attempt", "tasks/task_1/result"} {
		if call("POST", "/apps/video/api/higgsfield/"+path, "https://studio.example", cookie).Code != 200 {
			t.Fatal("member action denied", path)
		}
	}
	for _, path := range []string{"account", "limits", "auth", "tasks/task_1/delete"} {
		if call("GET", "/apps/video/api/higgsfield/"+path, "", cookie).Code != 404 {
			t.Fatal("member boundary bypass", path)
		}
	}
	if call("POST", "/apps/video/api/higgsfield/tasks", "https://evil.example", cookie).Code != 403 || call("GET", "/apps/video/api/higgsfield/tasks", "", nil).Code != 401 {
		t.Fatal("member session or origin bypass")
	}
	if call("GET", "/apps/video/api/dashboard", "", cookie).Code != 403 {
		t.Fatal("nonadmin access")
	}
	role = "admin"
	for _, code := range []string{"authorization_required", "limits_unavailable", "account_unavailable"} {
		upstreamStatus = 503
		upstreamBody = `{"error":{"code":"` + code + `","message":"Specific channel failure","source":"higgsfield","retryable":true,"accepted":false,"http_status":503},"debug":"private provider body"}`
		out := call("POST", "/apps/video/api/higgsfield/preflight", "https://studio.example", cookie)
		if out.Code != 503 || !strings.Contains(out.Body.String(), code) || !strings.Contains(out.Body.String(), `"accepted":false`) || strings.Contains(out.Body.String(), "private provider body") {
			t.Fatal("channel business error was lost or leaked", out.Code, out.Body.String())
		}
	}
	upstreamBody = `{"error":{"code":"submission_unknown","message":"Recover original task; Authorization=Bearer-secret HTTPS://provider.example/result?key=secret /var/private/key C:\\private\\key","source":"grok","retryable":false,"accepted":true,"http_status":502,"task_id":"video_task_original","debug":"secret"}}`
	out := call("POST", "/apps/video/api/tasks", "https://studio.example", cookie)
	if out.Code != 503 || !strings.Contains(out.Body.String(), `"accepted":true`) || !strings.Contains(out.Body.String(), "video_task_original") || strings.Contains(out.Body.String(), "private") || strings.Contains(out.Body.String(), "secret") || strings.Contains(out.Body.String(), "provider.example") {
		t.Fatal("recovery identity lost or unsafe diagnostic exposed", out.Body.String())
	}
	for _, body := range []string{`<html>private proxy failure</html>`, `{"error":{"code":"provider_failed","message":"private","source":"unknown","retryable":false}}`, strings.Repeat("x", 65537)} {
		upstreamBody = body
		out := call("POST", "/apps/video/api/tasks", "https://studio.example", cookie)
		if out.Code != 502 || out.Body.Len() != 0 {
			t.Fatal("unrecognized upstream body crossed boundary", out.Code)
		}
	}
	upstreamBody, upstreamType = `{"error":{"code":"provider_failed","message":"private","source":"grok","retryable":false}}`, "text/html"
	if out := call("POST", "/apps/video/api/tasks", "https://studio.example", cookie); out.Code != 502 || out.Body.Len() != 0 {
		t.Fatal("non-JSON upstream body crossed boundary")
	}
	upstreamStatus, upstreamType, upstreamBody = 200, "application/json", `{"ok":true}`
	revoked = true
	if call("GET", "/apps/video/api/dashboard", "", cookie).Code != 401 {
		t.Fatal("revoked session")
	}
	w = call("GET", "/apps/video/dashboard", "", nil)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'none'") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors https://studio.example;") {
		t.Fatal("static CSP")
	}
	w = call("GET", "/apps/video/dashboard/frontend/studio-embed.js", "", nil)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'none'") {
		t.Fatal("frontend static CSP")
	}
	w = call("GET", "/studio/apps/video/dashboard", "", nil)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'none'") {
		t.Fatal("static legacy CSP")
	}
}
