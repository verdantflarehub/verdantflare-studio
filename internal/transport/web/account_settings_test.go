package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

const settingsOrigin = "https://studio.example.invalid"
const settingsCredential = "019abd45-1234-7123-8123-123456789abc"
const settingsStation = "019abd45-0000-7000-8000-000000000001"

type coreCall struct {
	method, path, query, body string
	header                    http.Header
}

// fakeSettingsCore records every Core request; reply decides the answer.
type fakeSettingsCore struct {
	mu    sync.Mutex
	calls []coreCall
	reply func(w http.ResponseWriter, r *http.Request, body string)
}

func (f *fakeSettingsCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, coreCall{r.Method, r.URL.Path, r.URL.RawQuery, string(b), r.Header.Clone()})
	reply := f.reply
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	reply(w, r, string(b))
}

func (f *fakeSettingsCore) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }
func (f *fakeSettingsCore) last() coreCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func settingsHarness(t *testing.T, reply func(w http.ResponseWriter, r *http.Request, body string)) (*fakeSettingsCore, http.Handler, *Server) {
	t.Helper()
	core := &fakeSettingsCore{reply: reply}
	srv := httptest.NewServer(core)
	t.Cleanup(srv.Close)
	station, err := application.NewStation(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	router, server := NewServer(station, settingsOrigin, nil)
	server.saveSession(context.Background(), "browser-cookie", "browser-owned-session")
	return core, router, server
}

func browserCall(router http.Handler, method, path, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	var reader io.Reader = http.NoBody
	if body != "" {
		reader = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, path, reader)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "browser-cookie"})
	r.Header.Set("Origin", settingsOrigin)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if mutate != nil {
		mutate(r)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func assertSettingsHeaders(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("security headers missing: %v", w.Header())
	}
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("non-JSON error body %q", w.Body.String())
	}
	return v.Code
}

// Shared boundary: every settings write and read rejects forged identity,
// encoded/ambiguous paths and cross-origin use before reaching Core.
func TestSettingsFacadeSharedBrowserBoundary(t *testing.T) {
	core, router, _ := settingsHarness(t, func(w http.ResponseWriter, r *http.Request, body string) {
		t.Error("guarded request reached Core", r.Method, r.URL.Path)
		w.WriteHeader(500)
	})
	password := `{"current_password":"old-password-1","new_password":"new-password-123"}`
	routes := []struct {
		name, method, path, body string
		headers                  map[string]string
	}{
		{"password", "POST", "/studio/account/password/v1", password, nil},
		{"settings-get", "GET", "/studio/server-settings/v1", "", nil},
		{"settings-put", "PUT", "/studio/server-settings/v1", `{"display_name":"Lab"}`, map[string]string{"If-Match": `"1"`}},
		{"credentials-create", "POST", "/studio/mcp-credentials/v1", `{"label":"Key","ttl_days":90}`, map[string]string{"Idempotency-Key": settingsCredential}},
		{"credentials-revoke", "POST", "/studio/mcp-credentials/v1/" + settingsCredential + "/revoke", `{}`, map[string]string{"If-Match": `"1"`}},
		{"credentials-probe", "POST", "/studio/mcp-credentials/v1/" + settingsCredential + "/probe", `{}`, nil},
		{"credentials-delete", "DELETE", "/studio/mcp-credentials/v1/" + settingsCredential, "", map[string]string{"If-Match": `"1"`}},
	}
	cases := []struct {
		name   string
		status int
		code   string
		writes bool // applies only to non-GET routes
		mutate func(*http.Request)
	}{
		{"authorization", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.Header.Set("Authorization", "Bearer borrowed") }},
		{"x-user-id", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.Header.Set("X-User-Id", settingsCredential) }},
		{"x-organization-id", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.Header.Set("X-Organization-Id", settingsCredential) }},
		{"x-organization-admin", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.Header.Set("X-Organization-Admin", "true") }},
		{"content-encoding", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") }},
		{"duplicate-origin", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.Header.Add("Origin", settingsOrigin) }},
		{"duplicate-fetch-site", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.Header.Add("Sec-Fetch-Site", "same-origin") }},
		{"force-query", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.URL.ForceQuery = true }},
		{"extra-query", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.URL.RawQuery = "user_id=forged" }},
		{"encoded-path", 400, "INVALID_ARGUMENT", false, func(r *http.Request) { r.URL.RawPath = strings.Replace(r.URL.Path, "v1", "v%31", 1) }},
		{"foreign-origin", 403, "PERMISSION_DENIED", false, func(r *http.Request) { r.Header.Set("Origin", "https://foreign.invalid") }},
		{"cross-site", 403, "PERMISSION_DENIED", false, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }},
		{"same-site", 403, "PERMISSION_DENIED", false, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }},
		{"missing-origin-write", 403, "PERMISSION_DENIED", true, func(r *http.Request) { r.Header.Del("Origin") }},
		{"missing-cookie", 401, "UNAUTHENTICATED", false, func(r *http.Request) { r.Header.Del("Cookie") }},
		{"duplicate-cookie", 401, "UNAUTHENTICATED", false, func(r *http.Request) { r.AddCookie(&http.Cookie{Name: cookieName, Value: "second"}) }},
		{"unknown-session", 401, "UNAUTHENTICATED", false, func(r *http.Request) {
			r.Header.Del("Cookie")
			r.AddCookie(&http.Cookie{Name: cookieName, Value: "forged"})
		}},
	}
	for _, route := range routes {
		for _, tc := range cases {
			if tc.writes && route.method == "GET" {
				continue
			}
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				before := core.count()
				w := browserCall(router, route.method, route.path, route.body, func(r *http.Request) {
					for k, v := range route.headers {
						r.Header.Set(k, v)
					}
					tc.mutate(r)
				})
				if w.Code != tc.status || errorCode(t, w) != tc.code || core.count() != before {
					t.Fatalf("got %d %s (core calls %d->%d)", w.Code, w.Body.String(), before, core.count())
				}
				assertSettingsHeaders(t, w)
			})
		}
	}
	// GET without Origin needs browser-set Sec-Fetch-Site: same-origin.
	if w := browserCall(router, "GET", "/studio/server-settings/v1", "", func(r *http.Request) {
		r.Header.Del("Origin")
		r.Header.Del("Sec-Fetch-Site")
	}); w.Code != 403 || core.count() != 0 {
		t.Fatal("GET without Origin or Fetch Metadata admitted", w.Code)
	}
}

func TestAccountPasswordFacade(t *testing.T) {
	status, reply := 200, `{"changed":true}`
	core, router, server := settingsHarness(t, func(w http.ResponseWriter, r *http.Request, body string) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	})
	server.setCachedMCPAuth("other-session", true, nil)
	in := `{"current_password":" old password ","new_password":"new-password-123 "}`
	w := browserCall(router, "POST", "/studio/account/password/v1", in, nil)
	if w.Code != 200 || w.Body.String() != `{"changed":true}` {
		t.Fatal("password change failed", w.Code, w.Body.String())
	}
	assertSettingsHeaders(t, w)
	got := core.last()
	if got.method != "POST" || got.path != "/identity/password/v1" || got.query != "" || got.header.Get("Authorization") != "Bearer browser-owned-session" || got.header.Get("Content-Type") != "application/json" {
		t.Fatalf("wrong upstream request %+v", got)
	}
	var sent map[string]string
	if json.Unmarshal([]byte(got.body), &sent) != nil || len(sent) != 2 || sent["current_password"] != " old password " || sent["new_password"] != "new-password-123 " {
		t.Fatal("password was altered or trimmed", got.body)
	}
	if _, ok := server.getCachedMCPAuth("other-session"); ok {
		t.Fatal("cached MCP verdict survived password change")
	}
	for _, tc := range []struct {
		status int
		body   string
		want   int
	}{
		{401, `{"code":"UNAUTHENTICATED"}`, 401},
		{423, `{"code":"ACCOUNT_LOCKED"}`, 423},
		{403, `{"code":"PERMISSION_DENIED"}`, 403},
		{400, `{"code":"INVALID_ARGUMENT"}`, 400},
		{500, `{"code":"INTERNAL","detail":"db down"}`, 503},
		{200, `{"changed":false}`, 503},
	} {
		status, reply = tc.status, tc.body
		w := browserCall(router, "POST", "/studio/account/password/v1", in, nil)
		if w.Code != tc.want || (tc.want < 500 && w.Body.String() != tc.body) || strings.Contains(w.Body.String(), "db down") {
			t.Fatalf("Core %d relayed as %d %s", tc.status, w.Code, w.Body.String())
		}
	}
	before := core.count()
	for name, body := range map[string]string{
		"unknown":       `{"current_password":"old-password-1","new_password":"new-password-123","user_id":"x"}`,
		"duplicate":     `{"current_password":"a","current_password":"old-password-1","new_password":"new-password-123"}`,
		"missing":       `{"new_password":"new-password-123"}`,
		"empty-current": `{"current_password":"","new_password":"new-password-123"}`,
		"short-new":     `{"current_password":"old-password-1","new_password":"short"}`,
		"same":          `{"current_password":"new-password-123","new_password":"new-password-123"}`,
		"too-long":      `{"current_password":"old-password-1","new_password":"` + strings.Repeat("a", 73) + `"}`,
		"not-json":      `current_password=x`,
	} {
		if w := browserCall(router, "POST", "/studio/account/password/v1", body, nil); w.Code != 400 {
			t.Fatal(name, "accepted", w.Code)
		}
	}
	if w := browserCall(router, "POST", "/studio/account/password/v1", in, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); w.Code != 400 {
		t.Fatal("non-JSON content type accepted")
	}
	if core.count() != before {
		t.Fatal("invalid password request reached Core")
	}
}

func settingsDocument(revision string) string {
	return `{"station_id":"` + settingsStation + `","display_name":"Lab","effective_name":"Lab","core_version":"0.3.94","revision":` + revision + `,"updated_at":"2026-12-10T08:00:00Z"}`
}

func TestServerSettingsFacade(t *testing.T) {
	status, reply, etag := 200, settingsDocument("1"), `"1"`
	core, router, _ := settingsHarness(t, func(w http.ResponseWriter, r *http.Request, body string) {
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	})
	// Same-origin GET without Origin is the normal browser read.
	w := browserCall(router, "GET", "/studio/server-settings/v1", "", func(r *http.Request) { r.Header.Del("Origin") })
	if w.Code != 200 || w.Header().Get("ETag") != `"1"` {
		t.Fatal("read failed", w.Code, w.Body.String())
	}
	assertSettingsHeaders(t, w)
	var doc map[string]any
	if json.Unmarshal(w.Body.Bytes(), &doc) != nil || len(doc) != 7 || doc["studio_version"] != studioVersion || doc["revision"] != float64(1) || doc["effective_name"] != "Lab" || doc["core_version"] != "0.3.94" {
		t.Fatal("wrong document", w.Body.String())
	}
	got := core.last()
	if got.method != "GET" || got.path != "/station/settings/v1" || got.body != "" || got.header.Get("If-Match") != "" {
		t.Fatalf("wrong upstream read %+v", got)
	}

	saved := studioVersion
	studioVersion = ""
	w = browserCall(router, "GET", "/studio/server-settings/v1", "", nil)
	studioVersion = saved
	if !strings.Contains(w.Body.String(), `"studio_version":"dev"`) {
		t.Fatal("empty build version did not fall back to dev", w.Body.String())
	}

	reply, etag = settingsDocument("2"), `"2"`
	w = browserCall(router, "PUT", "/studio/server-settings/v1", `{"display_name":" New Lab "}`, func(r *http.Request) { r.Header.Set("If-Match", `"1"`) })
	if w.Code != 200 || w.Header().Get("ETag") != `"2"` || !strings.Contains(w.Body.String(), `"studio_version":"`) {
		t.Fatal("rename failed", w.Code, w.Body.String())
	}
	got = core.last()
	if got.method != "PUT" || got.path != "/station/settings/v1" || got.header.Get("If-Match") != `"1"` || got.body != `{"display_name":" New Lab "}` || got.header.Get("Content-Type") != "application/json" {
		t.Fatalf("wrong upstream write %+v", got)
	}

	status, reply, etag = 412, `{"code":"PRECONDITION_FAILED"}`, ""
	w = browserCall(router, "PUT", "/studio/server-settings/v1", `{"display_name":"Lab"}`, func(r *http.Request) { r.Header.Set("If-Match", `"1"`) })
	if w.Code != 412 || errorCode(t, w) != "PRECONDITION_FAILED" {
		t.Fatal("stale revision not relayed", w.Code)
	}
	for _, code := range []int{400, 401, 403} {
		status, reply = code, `{"code":"X"}`
		if w := browserCall(router, "PUT", "/studio/server-settings/v1", `{"display_name":"Lab"}`, func(r *http.Request) { r.Header.Set("If-Match", `"1"`) }); w.Code != code {
			t.Fatal("Core status not relayed", code, w.Code)
		}
	}

	// Core answers that cannot be represented exactly fail closed.
	for name, tc := range map[string]struct{ body, etag string }{
		"unsafe-revision": {settingsDocument("9007199254740992"), ""},
		"zero-revision":   {settingsDocument("0"), ""},
		"etag-mismatch":   {settingsDocument("3"), `"4"`},
		"unknown-field":   {strings.Replace(settingsDocument("3"), `"revision"`, `"extra":1,"revision"`, 1), ""},
		"bad-time":        {strings.Replace(settingsDocument("3"), "2026-12-10T08:00:00Z", "yesterday", 1), ""},
	} {
		status, reply, etag = 200, tc.body, tc.etag
		if w := browserCall(router, "GET", "/studio/server-settings/v1", "", nil); w.Code != 503 {
			t.Fatal(name, "accepted", w.Code, w.Body.String())
		}
	}
	status, reply = 500, `{}`
	if w := browserCall(router, "GET", "/studio/server-settings/v1", "", nil); w.Code != 503 {
		t.Fatal("Core failure not mapped to 503")
	}

	before := core.count()
	for name, tc := range map[string]struct{ ifMatch, body string }{
		"missing-if-match": {"", `{"display_name":"Lab"}`},
		"weak":             {`W/"1"`, `{"display_name":"Lab"}`},
		"star":             {`*`, `{"display_name":"Lab"}`},
		"leading-zero":     {`"01"`, `{"display_name":"Lab"}`},
		"unquoted":         {`1`, `{"display_name":"Lab"}`},
		"zero":             {`"0"`, `{"display_name":"Lab"}`},
		"unsafe":           {`"9007199254740992"`, `{"display_name":"Lab"}`},
		"overflow":         {`"99999999999999999999"`, `{"display_name":"Lab"}`},
		"unknown-field":    {`"1"`, `{"display_name":"Lab","station_id":"x"}`},
		"duplicate-field":  {`"1"`, `{"display_name":"A","display_name":"B"}`},
		"missing-field":    {`"1"`, `{}`},
	} {
		w := browserCall(router, "PUT", "/studio/server-settings/v1", tc.body, func(r *http.Request) {
			if tc.ifMatch != "" {
				r.Header.Set("If-Match", tc.ifMatch)
			}
		})
		if w.Code != 400 {
			t.Fatal(name, "accepted", w.Code)
		}
	}
	if w := browserCall(router, "PUT", "/studio/server-settings/v1", `{"display_name":"Lab"}`, func(r *http.Request) { r.Header["If-Match"] = []string{`"1"`, `"2"`} }); w.Code != 400 {
		t.Fatal("duplicate If-Match accepted")
	}
	if w := browserCall(router, "GET", "/studio/server-settings/v1", "", func(r *http.Request) { r.Header.Set("If-Match", `"1"`) }); w.Code != 400 {
		t.Fatal("GET with If-Match accepted")
	}
	if w := browserCall(router, "GET", "/studio/server-settings/v1", `{}`, nil); w.Code != 400 {
		t.Fatal("GET with body accepted")
	}
	if core.count() != before {
		t.Fatal("invalid settings request reached Core")
	}
}

func TestMCPCredentialCreateOmitsDefaultClient(t *testing.T) {
	core, router, _ := settingsHarness(t, func(w http.ResponseWriter, r *http.Request, body string) {
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"created":true}`))
	})
	key := func(r *http.Request) { r.Header.Set("Idempotency-Key", settingsCredential) }
	if w := browserCall(router, "POST", "/studio/mcp-credentials/v1", `{"label":"Key","ttl_days":90}`, key); w.Code != 201 {
		t.Fatal("create without client_id failed", w.Code)
	}
	var sent map[string]any
	if json.Unmarshal([]byte(core.last().body), &sent) != nil || len(sent) != 2 || sent["label"] != "Key" || sent["ttl_days"] != float64(90) {
		t.Fatal("omitted client_id was invented", core.last().body)
	}
	if _, ok := sent["client_id"]; ok {
		t.Fatal("client_id forwarded")
	}
	if core.last().header.Get("Idempotency-Key") != settingsCredential || core.last().header.Get("If-Match") != "" {
		t.Fatal("wrong create headers")
	}
	if w := browserCall(router, "POST", "/studio/mcp-credentials/v1", `{"label":"Key","client_id":"mcp","ttl_days":90}`, key); w.Code != 201 || !strings.Contains(core.last().body, `"client_id":"mcp"`) {
		t.Fatal("explicit client_id not forwarded")
	}
	before := core.count()
	if w := browserCall(router, "POST", "/studio/mcp-credentials/v1", `{"label":"Key","client_id":"","ttl_days":90}`, key); w.Code != 400 {
		t.Fatal("explicit empty client_id accepted", w.Code)
	}
	if w := browserCall(router, "POST", "/studio/mcp-credentials/v1", `{"label":"Key","ttl_days":90}`, func(r *http.Request) { key(r); r.Header.Set("If-Match", `"1"`) }); w.Code != 400 {
		t.Fatal("create with If-Match accepted", w.Code)
	}
	if core.count() != before {
		t.Fatal("invalid create reached Core")
	}
}

func TestMCPCredentialProbeCountsRealToolDirectory(t *testing.T) {
	status := 200
	expires := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	reply := `{"ok":true,"status":"active","credential_id":"` + settingsCredential + `","expires_at":"` + expires + `"}`
	core, router, server := settingsHarness(t, func(w http.ResponseWriter, r *http.Request, body string) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	})
	probe := "/studio/mcp-credentials/v1/" + settingsCredential + "/probe"

	// No gateway: Core says active, but the directory is unavailable.
	if w := browserCall(router, "POST", probe, `{}`, nil); w.Code != 503 || strings.Contains(w.Body.String(), `"ok"`) {
		t.Fatal("probe claimed success without a gateway", w.Code, w.Body.String())
	}
	got := core.last()
	if got.method != "POST" || got.path != "/identity/mcp-credentials/v1/"+settingsCredential+"/probe" || got.body != "{}" || got.header.Get("If-Match") != "" || got.header.Get("Idempotency-Key") != "" {
		t.Fatalf("wrong upstream probe %+v", got)
	}

	// Gateway plus ready Blender bridge: probe count must equal tools/list.
	server.SetMCPGateway(mcp.NewGatewayWithClient(nil))
	server.blenderEndpoint = func() (string, bool) { return "http://blender.invalid/internal/mcp", true }
	t.Setenv("STUDIO_BLENDER_SERVICE_TOKEN", strings.Repeat("b", 32))
	server.mu.Lock()
	gateway := server.mcpGateway
	server.mu.Unlock()
	directory := server.mcpToolDirectory(gateway)
	// The bridge also defines blender.budget for internal use only.
	public := map[string]bool{"blender.instances": true, "blender.tools": true, "blender.call": true}
	for _, tool := range directory {
		if !public[tool.Name] {
			t.Fatal("unexpected or duplicate public tool", tool.Name)
		}
		delete(public, tool.Name)
	}
	if len(public) != 0 {
		t.Fatal("missing public bridge tools", public)
	}
	want := len(mcp.LiteTools(directory))
	w := browserCall(router, "POST", probe, `{}`, nil)
	assertSettingsHeaders(t, w)
	var out struct {
		OK           bool   `json:"ok"`
		Status       string `json:"status"`
		CredentialID string `json:"credential_id"`
		ExpiresAt    string `json:"expires_at"`
		ToolsCount   int    `json:"tools_count"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.OK || out.Status != "active" || out.CredentialID != settingsCredential || out.ExpiresAt != expires || out.ToolsCount != want {
		t.Fatal("wrong probe result", w.Code, w.Body.String())
	}

	// The same directory through a real POST /mcp tools/list.
	identity := `{"station_id":"` + settingsStation + `","session_id":"019abd45-0000-7000-8000-000000000002","user_id":"019abd45-0000-7000-8000-000000000003","organization_id":"019abd45-0000-7000-8000-000000000004","organization_name":"Org","request_id":"r","username":"u","roles":["member"],"scopes":["identity:read"],"issued_at":"` + time.Now().Add(-time.Minute).UTC().Format(time.RFC3339) + `","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `","revocation_version":0,"policy_version":1}`
	core.mu.Lock()
	core.reply = func(w http.ResponseWriter, r *http.Request, body string) {
		_, _ = w.Write([]byte(identity))
	}
	core.mu.Unlock()
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer mcp-secret")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, r)
	var list struct {
		Result struct {
			Tools []json.RawMessage `json:"tools"`
		} `json:"result"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Result.Tools) != out.ToolsCount {
		t.Fatal("probe count differs from tools/list", rec.Code, rec.Body.String())
	}

	// Core non-200 answers are relayed verbatim; malformed 200s fail closed.
	for _, code := range []int{401, 403, 409, 423} {
		core.mu.Lock()
		core.reply = func(w http.ResponseWriter, r *http.Request, body string) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"code":"FROM_CORE"}`))
		}
		core.mu.Unlock()
		if w := browserCall(router, "POST", probe, `{}`, nil); w.Code != code || errorCode(t, w) != "FROM_CORE" {
			t.Fatal("Core probe status not relayed", code, w.Code)
		}
	}
	for name, body := range map[string]string{
		"other-id": `{"credential_id":"019abd45-1234-7123-8123-000000000000","expires_at":"` + expires + `"}`,
		"expired":  `{"credential_id":"` + settingsCredential + `","expires_at":"2020-01-01T00:00:00Z"}`,
		"not-ok":   `{"ok":false,"credential_id":"` + settingsCredential + `","expires_at":"` + expires + `"}`,
		"revoked":  `{"status":"revoked","credential_id":"` + settingsCredential + `","expires_at":"` + expires + `"}`,
	} {
		core.mu.Lock()
		core.reply = func(w http.ResponseWriter, r *http.Request, _ string) { _, _ = w.Write([]byte(body)) }
		core.mu.Unlock()
		if w := browserCall(router, "POST", probe, `{}`, nil); w.Code != 503 {
			t.Fatal(name, "probe accepted", w.Code)
		}
	}

	before := core.count()
	for name, tc := range map[string]struct {
		body   string
		mutate func(*http.Request)
	}{
		"if-match":        {`{}`, func(r *http.Request) { r.Header.Set("If-Match", `"1"`) }},
		"idempotency-key": {`{}`, func(r *http.Request) { r.Header.Set("Idempotency-Key", settingsCredential) }},
		"secret-body":     {`{"secret":"x"}`, nil},
		"empty-body":      {``, nil},
		"bad-id":          {`{}`, func(r *http.Request) { r.URL.Path = "/studio/mcp-credentials/v1/not-an-id/probe" }},
	} {
		if w := browserCall(router, "POST", probe, tc.body, tc.mutate); w.Code != 400 {
			t.Fatal(name, "probe accepted", w.Code)
		}
	}
	if core.count() != before {
		t.Fatal("invalid probe reached Core")
	}
}

func TestMCPCredentialRevokeForwardsRevision(t *testing.T) {
	core, router, _ := settingsHarness(t, func(w http.ResponseWriter, r *http.Request, body string) {
		_, _ = w.Write([]byte(`{"credential_id":"` + settingsCredential + `"}`))
	})
	revoke := "/studio/mcp-credentials/v1/" + settingsCredential + "/revoke"
	if w := browserCall(router, "POST", revoke, `{}`, func(r *http.Request) { r.Header.Set("If-Match", `"3"`) }); w.Code != 200 {
		t.Fatal("revoke failed", w.Code)
	}
	got := core.last()
	if got.method != "POST" || got.path != "/identity/mcp-credentials/v1/"+settingsCredential+"/revoke" || got.header.Get("If-Match") != `"3"` || got.body != "{}" {
		t.Fatalf("wrong upstream revoke %+v", got)
	}
	before := core.count()
	for name, mutate := range map[string]func(*http.Request){
		"idempotency-key": func(r *http.Request) {
			r.Header.Set("If-Match", `"3"`)
			r.Header.Set("Idempotency-Key", settingsCredential)
		},
		"missing-revision": nil,
	} {
		if w := browserCall(router, "POST", revoke, `{}`, mutate); w.Code != 400 {
			t.Fatal(name, "revoke accepted", w.Code)
		}
	}
	if core.count() != before {
		t.Fatal("invalid revoke reached Core")
	}
}

func TestMCPCredentialDeleteWithoutBody(t *testing.T) {
	status, reply := 200, `{"deleted":true,"credential_id":"`+settingsCredential+`"}`
	core, router, _ := settingsHarness(t, func(w http.ResponseWriter, r *http.Request, body string) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	})
	path := "/studio/mcp-credentials/v1/" + settingsCredential
	ifMatch := func(r *http.Request) { r.Header.Set("If-Match", `"4"`) }
	// Standard browser DELETE: no body and no Content-Type.
	w := browserCall(router, "DELETE", path, "", ifMatch)
	if w.Code != 200 || w.Body.String() != reply {
		t.Fatal("delete failed", w.Code, w.Body.String())
	}
	assertSettingsHeaders(t, w)
	got := core.last()
	if got.method != "DELETE" || got.path != "/identity/mcp-credentials/v1/"+settingsCredential || got.query != "" || got.body != "" || got.header.Get("If-Match") != `"4"` || got.header.Get("Content-Type") != "" || got.header.Get("Idempotency-Key") != "" {
		t.Fatalf("wrong upstream delete %+v", got)
	}
	for _, code := range []int{400, 401, 403, 409} {
		status, reply = code, `{"code":"FROM_CORE"}`
		if w := browserCall(router, "DELETE", path, "", ifMatch); w.Code != code || errorCode(t, w) != "FROM_CORE" {
			t.Fatal("Core delete status not relayed", code, w.Code)
		}
	}
	status, reply = 502, `{}`
	if w := browserCall(router, "DELETE", path, "", ifMatch); w.Code != 503 {
		t.Fatal("Core failure not mapped to 503", w.Code)
	}

	before := core.count()
	for name, mutate := range map[string]func(*http.Request){
		"json-body": func(r *http.Request) {
			ifMatch(r)
			r.Body, r.ContentLength = io.NopCloser(strings.NewReader(`{}`)), 2
		},
		"undeclared-body": func(r *http.Request) {
			ifMatch(r)
			r.Body, r.ContentLength = io.NopCloser(strings.NewReader(`x`)), -1
		},
		"chunked": func(r *http.Request) {
			ifMatch(r)
			r.TransferEncoding = []string{"chunked"}
		},
		"query":            func(r *http.Request) { ifMatch(r); r.URL.RawQuery = "force=1" },
		"idempotency-key":  func(r *http.Request) { ifMatch(r); r.Header.Set("Idempotency-Key", settingsCredential) },
		"missing-if-match": func(r *http.Request) {},
		"bad-id":           func(r *http.Request) { ifMatch(r); r.URL.Path = "/studio/mcp-credentials/v1/not-an-id" },
	} {
		if w := browserCall(router, "DELETE", path, "", mutate); w.Code != 400 {
			t.Fatal(name, "delete accepted", w.Code)
		}
	}
	for name, mutate := range map[string]func(*http.Request){
		"missing-origin": func(r *http.Request) { ifMatch(r); r.Header.Del("Origin") },
		"foreign-origin": func(r *http.Request) { ifMatch(r); r.Header.Set("Origin", "https://foreign.invalid") },
	} {
		if w := browserCall(router, "DELETE", path, "", mutate); w.Code != 403 {
			t.Fatal(name, "delete accepted", w.Code)
		}
	}
	if core.count() != before {
		t.Fatal("invalid delete reached Core")
	}
}
