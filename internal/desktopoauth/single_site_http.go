package desktopoauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const siteGrants = "/studio/mcp-authorizations/v1"
const siteCookie = "__Host-vf_mcp_"

type SiteSession func(context.Context, string) (string, bool)
type SiteHTTP struct {
	origin, station string
	core            ServiceCaller
	sources         *SourceKeys
	session         SiteSession
	next            http.Handler
	paths           map[string]bool
}

func NewSiteHTTP(origin string, paths []string, rootAlias bool, core ServiceCaller, sources *SourceKeys, session SiteSession, next http.Handler) (http.Handler, error) {
	if core == nil || core.Receiver() != "core" || sources == nil || session == nil || next == nil {
		return nil, ErrInvalid
	}
	h := &SiteHTTP{origin, sources.station, core, sources, session, next, map[string]bool{}}
	for _, p := range paths {
		h.paths[p] = true
	}
	return NewSiteDiscovery(origin, paths, rootAlias, h)
}

func (h *SiteHTTP) rpc(ctx context.Context, action string, payload any) ([]byte, int, string) {
	raw, err := h.core.Call(ctx, serviceidentity.SiteOAuthRoot+action, map[string]any{"station_id": h.station, "action": action, "payload": payload})
	if errors.Is(err, serviceidentity.ErrRateLimited) {
		return nil, 429, "temporarily_unavailable"
	}
	var reply struct {
		Error string `json:"error"`
	}
	if err != nil || len(raw) < 2 || raw[0] != '{' || json.Unmarshal(raw, &reply) != nil {
		return nil, 503, "temporarily_unavailable"
	}
	switch reply.Error {
	case "":
		return raw, 200, ""
	case "invalid_client_metadata", "invalid_redirect_uri", "invalid_scope", "invalid_grant", "invalid_target":
		return nil, 400, reply.Error
	case "INVALID_ARGUMENT":
		return nil, 400, "invalid_request"
	case "SESSION_REVOKED", "UNAUTHENTICATED", "ACCOUNT_LOCKED":
		return nil, 401, "login_required"
	case "PERMISSION_DENIED":
		if action == "disconnect" {
			return nil, 404, "not_found"
		}
		return nil, 403, "access_denied"
	case "CONFLICT", "connection_limit":
		return nil, 409, strings.ToLower(reply.Error)
	default:
		return nil, 503, "temporarily_unavailable"
	}
}
func siteBody(r *http.Request, kind string) ([]byte, bool) {
	if len(r.Header.Values("Content-Type")) != 1 || len(r.Header.Values("Content-Encoding")) != 0 {
		return nil, false
	}
	t, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || t != kind || len(params) > 1 || len(params) == 1 && !strings.EqualFold(params["charset"], "utf-8") {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	return data, err == nil && len(data) <= maxBody && utf8.Valid(data)
}
func siteBrowserCookie(r *http.Request, name string) string {
	c := r.CookiesNamed(name)
	if len(c) != 1 {
		return ""
	}
	return c[0].Value
}

func (h *SiteHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if (p == "/mcp" || p == "/studio/mcp/portable-v1") && len(r.Header.Get("Authorization")) == 55 && (strings.HasPrefix(r.Header.Get("Authorization"), "Bearer vfma_") || strings.HasPrefix(r.Header.Get("Authorization"), "Bearer vfmr_")) {
		if !h.paths[p] {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			w.WriteHeader(401)
			return
		}
		h.authenticate(w, r)
		return
	}
	if p == "/studio/mcp-oauth/capabilities" {
		if !publicHTTPBoundary(h.origin, r) || r.Method != "GET" || r.URL.RawQuery != "" || r.URL.ForceQuery || len(r.Header.Values("Sec-Fetch-Site")) != 1 || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			publicHTTPReject(w, 403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		raw, status, code := h.rpc(r.Context(), "capabilities", struct{}{})
		if code != "" {
			failure(w, status, code)
			return
		}
		var c struct {
			Issuer      string `json:"issuer"`
			Standard    bool   `json:"standard"`
			Portable    bool   `json:"portable"`
			WorkBuddy   bool   `json:"workbuddy_loopback"`
			Antigravity bool   `json:"antigravity_local"`
		}
		if strictjson.Decode(bytes.NewReader(raw), maxBody, &c) != nil || c.Issuer != h.origin+siteIssuerPath {
			failure(w, 503, "temporarily_unavailable")
			return
		}
		standard := h.paths["/mcp"] && c.Standard
		portable := h.paths["/studio/mcp/portable-v1"] && c.Portable
		writeJSON(w, 200, map[string]bool{"standard": standard, "portable": portable, "workbuddy": standard && c.WorkBuddy, "antigravity": portable && c.Antigravity})
		return
	}
	if !publicHTTPNamespace(p, siteIssuerPath) && !publicHTTPNamespace(p, siteGrants) {
		h.next.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !publicHTTPBoundary(h.origin, r) || len(r.Header.Values("Authorization")) != 0 || len(r.URL.RawQuery) > maxBody {
		failure(w, 400, "invalid_request")
		return
	}
	action := strings.TrimPrefix(p, siteIssuerPath+"/")
	method := "POST"
	switch {
	case p == siteGrants:
		action = "grants"
		method = "GET"
	case strings.HasPrefix(p, siteGrants+"/") && strings.HasSuffix(p, "/revoke"):
		action = "disconnect"
	case action == "authorize":
		action = "requests"
		method = "GET"
	case action == "register" || action == "token" || action == "revoke" || action == "confirmation" || action == "decision":
	default:
		http.NotFound(w, r)
		return
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		w.WriteHeader(405)
		return
	}
	bad := func() { failure(w, 400, "invalid_request") }
	if method == "POST" && (r.URL.RawQuery != "" || r.URL.ForceQuery) {
		bad()
		return
	}
	var payload any
	var id string
	switch action {
	case "register":
		source, err := h.sources.Key(r)
		if err != nil {
			failure(w, 503, "temporarily_unavailable")
			return
		}
		body, ok := siteBody(r, "application/json")
		if !ok {
			body = nil
		}
		payload = map[string]string{"source": source, "metadata": string(body)}
	case "requests":
		payload = map[string]string{"form": r.URL.RawQuery}
	case "token", "revoke":
		data, ok := siteBody(r, "application/x-www-form-urlencoded")
		if !ok {
			bad()
			return
		}
		payload = map[string]string{"form": string(data)}
	default:
		for _, k := range []string{"X-User-Id", "X-Organization-Id", "X-Organization-Admin", "Content-Encoding"} {
			if len(r.Header.Values(k)) != 0 {
				bad()
				return
			}
		}
		if len(r.Header.Values("Sec-Fetch-Site")) > 1 || method == "GET" && r.Header.Get("Origin") != h.origin && r.Header.Get("Sec-Fetch-Site") != "same-origin" || method == "POST" && r.Header.Get("Origin") != h.origin || r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			failure(w, 403, "access_denied")
			return
		}
		sid := siteBrowserCookie(r, "vf_studio_session")
		if sid == "" {
			failure(w, 401, "login_required")
			return
		}
		session, ok := h.session(r.Context(), sid)
		if !ok || session == "" {
			failure(w, 401, "login_required")
			return
		}
		switch action {
		case "grants":
			q, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil || len(q) > 1 || len(q) == 1 && len(q["cursor"]) != 1 {
				bad()
				return
			}
			payload = map[string]string{"session": session, "cursor": q.Get("cursor")}
		case "disconnect":
			grant := strings.TrimSuffix(strings.TrimPrefix(p, siteGrants+"/"), "/revoke")
			op := r.Header.Get("Idempotency-Key")
			match := r.Header.Get("If-Match")
			revision, err := strconv.ParseInt(strings.Trim(match, "\""), 10, 64)
			if err != nil || match != `"`+strconv.FormatInt(revision, 10)+`"` || revision < 1 || len(r.Header.Values("If-Match")) != 1 || len(r.Header.Values("Idempotency-Key")) != 1 || !browserID(op) || !browserID(grant) || r.ContentLength != 0 {
				bad()
				return
			}
			payload = map[string]any{"session": session, "grant_id": grant, "operation_id": op, "revision": revision}
		default:
			fields := map[string]any{"session": session}
			if action == "confirmation" {
				var d struct {
					ID string `json:"request_id"`
				}
				data, ok := siteBody(r, "application/json")
				if !ok || strictjson.Decode(bytes.NewReader(data), maxBody, &d) != nil {
					bad()
					return
				}
				id = d.ID
			} else {
				data, ok := siteBody(r, "application/x-www-form-urlencoded")
				form, err := url.ParseQuery(string(data))
				if !ok || err != nil || len(form) != 3 || len(form["request_id"]) != 1 || len(form["decision"]) != 1 || len(form["csrf_proof"]) != 1 {
					bad()
					return
				}
				id = form.Get("request_id")
				fields["decision"] = form.Get("decision")
				fields["proof"] = form.Get("csrf_proof")
			}
			if !browserID(id) {
				bad()
				return
			}
			binding := siteBrowserCookie(r, siteCookie+id)
			if len(binding) != 43 {
				failure(w, 403, "access_denied")
				return
			}
			fields["request"] = map[string]string{"request_id": id, "binding": binding}
			payload = fields
		}
	}
	raw, status, code := h.rpc(r.Context(), action, payload)
	if code != "" {
		if status == 429 {
			w.Header().Set("Retry-After", "60")
		}
		failure(w, status, code)
		return
	}
	switch action {
	case "requests":
		var out struct {
			ID      string `json:"request_id"`
			Binding string `json:"binding"`
		}
		if strictjson.Decode(bytes.NewReader(raw), maxBody, &out) != nil || !browserID(out.ID) || len(out.Binding) != 43 {
			failure(w, 503, "temporarily_unavailable")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: siteCookie + out.ID, Value: out.Binding, Secure: true, HttpOnly: true, Path: "/", SameSite: http.SameSiteLaxMode, MaxAge: 300})
		w.Header().Set("Location", "/#/settings/clients?mcp_oauth_request="+out.ID)
		w.WriteHeader(303)
	case "decision":
		var out struct {
			Location string `json:"location"`
		}
		if strictjson.Decode(bytes.NewReader(raw), maxBody, &out) != nil || !h.validReturn(out.Location) {
			failure(w, 503, "temporarily_unavailable")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: siteCookie + id, MaxAge: -1, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		w.Header().Set("Location", out.Location)
		w.WriteHeader(303)
	case "revoke":
		w.WriteHeader(200)
	default:
		if !validSiteReply(action, raw) {
			failure(w, 503, "temporarily_unavailable")
			return
		}
		if action == "register" {
			status = 201
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(raw)
	}
}

func (h *SiteHTTP) validReturn(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.RawPath != "" || strings.Contains(raw, "#") {
		return false
	}
	target, _, ok := strings.Cut(raw, "?")
	if !ok {
		return false
	}
	if target == "https://antigravity.google/oauth-callback" {
		if !h.paths["/studio/mcp/portable-v1"] {
			return false
		}
	} else {
		port, e := strconv.ParseUint(u.Port(), 10, 16)
		// Core applies the site's callback allowlist before returning a decision.
		canonical := strconv.FormatUint(port, 10)
		numeric := (u.Path == "/callback" || u.Path == "/oauth/callback") && target == "http://127.0.0.1:"+canonical+u.Path
		local := target == "http://localhost:"+canonical+"/callback"
		if e != nil || port == 0 || (!numeric && !local) {
			return false
		}
	}
	q, err := url.ParseQuery(u.RawQuery)
	return err == nil && len(q) == 3 && len(q["iss"]) == 1 && q.Get("iss") == h.origin+siteIssuerPath && len(q["state"]) == 1 && q.Get("state") != "" &&
		(len(q["code"]) == 1 && q.Get("code") != "" || len(q["error"]) == 1 && q.Get("error") == "access_denied")
}

// A successful OAuth verification is scoped to exactly one inbound MCP request.
type SiteActor struct {
	RepairDatabase    func(context.Context, string) ([]byte, int, string) `json:"-"`
	GrantID           string                                              `json:"grant_id"`
	UserID            string                                              `json:"user_id"`
	OrganizationID    string                                              `json:"organization_id"`
	Role              string                                              `json:"role"`
	StationID         string                                              `json:"station_id"`
	Resource          string                                              `json:"resource"`
	Scope             string                                              `json:"scope"`
	ExpiresAt         time.Time                                           `json:"expires_at"`
	RevocationVersion int64                                               `json:"revocation_version"`
	used              func(context.Context)
	recheck           func(context.Context) int
}
type siteActorKey struct{}

func CurrentSiteActor(ctx context.Context) *SiteActor {
	a, _ := ctx.Value(siteActorKey{}).(*SiteActor)
	return a
}
func (a *SiteActor) RecordCall(ctx context.Context) {
	if a.used != nil {
		a.used(ctx)
	}
}

// Recheck binds a multi-step operation to the original grant. Only the
// authenticated service client can use the inbound token again.
func (a *SiteActor) Recheck(ctx context.Context) int {
	if a.recheck == nil {
		return http.StatusUnauthorized
	}
	return a.recheck(ctx)
}

func (h *SiteHTTP) authenticate(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	resource := h.origin + p
	fail := func() {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", resource_metadata="`+h.origin+siteResourcePath+p+`"`)
		w.WriteHeader(401)
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer vfma_") || len(auth) != 55 {
		fail()
		return
	}
	if len(r.Header.Values("Mcp-Session-Id")) > 0 || len(r.Header.Values("X-VF-MCP-Tool-Names")) > 0 {
		w.WriteHeader(400)
		return
	}
	verify := func(ctx context.Context) (SiteActor, int) {
		var actor SiteActor
		raw, status, code := h.rpc(ctx, "introspect", map[string]string{"resource": resource, "token": strings.TrimPrefix(auth, "Bearer ")})
		if code == "invalid_grant" {
			return actor, 401
		}
		if code != "" {
			if status == 429 {
				return actor, 429
			}
			return actor, 503
		}
		if strictjson.Decode(bytes.NewReader(raw), maxBody, &actor) != nil || !browserID(actor.UserID) || !browserID(actor.OrganizationID) || !browserID(actor.GrantID) || actor.StationID != h.station || actor.Resource != resource || (actor.Role != "admin" && actor.Role != "member") || !actor.ExpiresAt.After(time.Now()) {
			return actor, 401
		}
		if actor.Scope != "vf:mcp" {
			return actor, 403
		}
		return actor, 200
	}
	actor, status := verify(r.Context())
	if status != 200 {
		switch status {
		case 401:
			fail()
			return
		case 429:
			w.Header().Set("Retry-After", "1")
		case 403:
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="vf:mcp"`)
		}
		w.WriteHeader(status)
		return
	}
	actor.RepairDatabase = func(ctx context.Context, appID string) ([]byte, int, string) {
		return h.rpc(ctx, "database-repair", map[string]string{"resource": resource, "token": strings.TrimPrefix(auth, "Bearer "), "appId": appID})
	}
	actor.recheck = func(ctx context.Context) int {
		now, status := verify(ctx)
		if status != 200 {
			return status
		}
		if actor.GrantID != now.GrantID || actor.UserID != now.UserID || actor.OrganizationID != now.OrganizationID || actor.RevocationVersion != now.RevocationVersion || actor.Role != now.Role || !actor.ExpiresAt.Equal(now.ExpiresAt) {
			return 403
		}
		return 200
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	actor.used = func(ctx context.Context) {
		h.rpc(ctx, "used", map[string]string{"grant_id": actor.GrantID, "resource": resource})
	}
	req := r.Clone(context.WithValue(r.Context(), siteActorKey{}, &actor))
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	h.next.ServeHTTP(w, req)
}

// Whitelist the exact fields crossing the private-to-public boundary.
// Never forward unexpected service credentials or diagnostics.
func validSiteReply(action string, raw []byte) bool {
	decode := func(v any) bool { return strictjson.Decode(bytes.NewReader(raw), 64<<10, v) == nil }
	switch action {
	case "register":
		var d struct {
			Name        string   `json:"client_name,omitempty"`
			Application string   `json:"application_type,omitempty"`
			Redirects   []string `json:"redirect_uris"`
			Responses   []string `json:"response_types"`
			Grants      []string `json:"grant_types"`
			Method      string   `json:"token_endpoint_auth_method"`
			Scope       string   `json:"scope"`
			ID          string   `json:"client_id"`
			Issued      int64    `json:"client_id_issued_at"`
		}
		return decode(&d) && browserID(d.ID) && d.Method == "none" && d.Scope == "vf:mcp" && len(d.Redirects) == 1
	case "token":
		var d struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token,omitempty"`
			Type    string `json:"token_type"`
			Scope   string `json:"scope"`
			Life    int64  `json:"expires_in"`
		}
		return decode(&d) && d.Type == "Bearer" && d.Scope == "vf:mcp" && d.Life > 0 && d.Life <= 3600 && len(d.Access) == 48 && strings.HasPrefix(d.Access, "vfma_") && (d.Refresh == "" || len(d.Refresh) == 48 && strings.HasPrefix(d.Refresh, "vfmr_"))
	case "confirmation":
		var d struct {
			ID         string    `json:"request_id"`
			Name       string    `json:"client_name"`
			User       string    `json:"user"`
			Org        string    `json:"organization"`
			Resource   string    `json:"resource"`
			Persistent bool      `json:"persistent"`
			Proof      string    `json:"csrf_proof"`
			Expires    time.Time `json:"expires_at"`
			Full       bool      `json:"full"`
		}
		return decode(&d) && browserID(d.ID) && len(d.Proof) == 43
	case "grants":
		var page struct {
			Items []struct {
				ID         string     `json:"grant_id"`
				Name       string     `json:"display_name"`
				Resource   string     `json:"resource_kind"`
				Authorized time.Time  `json:"authorized_at"`
				Used       *time.Time `json:"last_successful_call_at,omitempty"`
				Expires    time.Time  `json:"expires_at"`
				Status     string     `json:"status"`
				Revision   int64      `json:"revision"`
			} `json:"items"`
			Next string `json:"next,omitempty"`
		}
		return decode(&page) && len(page.Items) <= 20
	case "disconnect":
		var d struct {
			ID        string `json:"grant_id"`
			Revision  int64  `json:"revision"`
			Operation string `json:"operation_id"`
		}
		return decode(&d) && browserID(d.ID) && browserID(d.Operation)
	}
	return false
}
