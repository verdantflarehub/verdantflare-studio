package desktopoauth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const OAuthAuthorizePath = "/identity/desktop/oauth/authorize"
const OAuthConfirmationPath = "/identity/desktop/oauth/confirmation"
const oauthRequestCookiePrefix = "__Host-vf-oauth-request-"
const oauthUnconfirmedLocation = "/#/settings?oauth_result=unconfirmed"

var ErrOAuthRestartRequired = errors.New("OAuth authorization must restart")

type OAuthBrowserHTTPHandler struct {
	boundary *BrowserBoundary
	service  *OAuthBrowserService
	flows    *BrowserFlowService
	sources  *SourceKeys
	logger   *slog.Logger
}

// Construction does not mount routes or start a server. Core must still be
// wired to real business identity; this handler has no administrator fallback.
func NewOAuthBrowserHTTPHandler(origin string, service *OAuthBrowserService, flows *BrowserFlowService, sources *SourceKeys, logger *slog.Logger) (*OAuthBrowserHTTPHandler, error) {
	b, e := NewBrowserBoundary(origin)
	if e != nil || service == nil || service.core == nil || service.core.origin != origin || flows == nil || flows.station != service.station || sources == nil || sources.station != service.station || logger == nil {
		return nil, ErrInvalid
	}
	return &OAuthBrowserHTTPHandler{b, service, flows, sources, logger}, nil
}

func oauthCookieCount(r *http.Request) int {
	counts, _ := browserCookieCounts(r)
	n := 0
	for name, count := range counts {
		if strings.HasPrefix(name, oauthRequestCookiePrefix) {
			n += count
		}
	}
	return n
}

func oauthHTTPFailure(w http.ResponseWriter, e error) {
	if errors.Is(e, ErrOAuthRestartRequired) {
		writeJSON(w, 409, map[string]string{"error": "authorization_restart_required"})
		return
	}
	browserHTTPFailure(w, e)
}

func oauthDecisionConnection(path string) string {
	id := strings.TrimSuffix(strings.TrimPrefix(path, "/connections/"), "/oauth/confirm")
	if !browserID(id) || path != "/connections/"+id+"/oauth/confirm" {
		return ""
	}
	return id
}

func (h *OAuthBrowserHTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	response := newBrowserHTTPResponse()
	op := "unknown"
	nativeDecision := false
	defer func() {
		if recover() != nil {
			response = newBrowserHTTPResponse()
			oauthHTTPFailure(response, ErrUnavailable)
		}
		if response.status == 0 {
			response.status = 503
		}
		outcome := response.status
		if nativeDecision && outcome >= 400 {
			// Never derive a failure destination from form data or retain partial
			// cookies/body after an uncertain decision. JSON keeps its old errors.
			response = newBrowserHTTPResponse()
			response.Header().Set("Location", oauthUnconfirmedLocation)
			response.WriteHeader(http.StatusSeeOther)
		}
		response.header.Set("Cache-Control", "no-store")
		response.header.Set("Referrer-Policy", "no-referrer")
		response.header.Set("X-Content-Type-Options", "nosniff")
		response.header.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		h.logger.LogAttrs(context.Background(), slog.LevelInfo, "OAuth browser request", slog.String("operation", op), slog.Int("status", response.status), slog.Int("outcome_status", outcome))
		for k, values := range response.header {
			for _, v := range values {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(response.status)
		_, _ = w.Write(response.body.Bytes())
	}()
	if r == nil || r.URL == nil || r.URL.RawPath != "" || r.Host != strings.TrimPrefix(h.boundary.origin, "https://") {
		oauthHTTPFailure(response, ErrBrowserDenied)
		return
	}
	method := "POST"
	connection := oauthDecisionConnection(r.URL.Path)
	switch {
	case r.URL.Path == OAuthAuthorizePath:
		op, method = "authorize", "GET"
	case r.URL.Path == OAuthConfirmationPath:
		op = "confirmation"
	case connection != "":
		op = "decision"
	default:
		response.WriteHeader(404)
		return
	}
	if r.Method != method {
		response.Header().Set("Allow", method)
		response.WriteHeader(405)
		return
	}
	// Classify only the original strict same-origin navigation headers. This
	// precedes quotas/body reads and survives a dependency failure or panic.
	nativeDecision = op == "decision" && h.boundary.decisionFormHeaders(r) == nil
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	control := http.NewResponseController(w)
	_ = control.SetReadDeadline(deadline)
	_ = control.SetWriteDeadline(deadline)
	source, e := h.sources.Key(r)
	if e == nil {
		e = h.flows.limitHTTP(ctx, source)
	}
	if e != nil {
		oauthHTTPFailure(response, e)
		return
	}
	if op == "authorize" {
		h.authorize(ctx, response, r)
		return
	}
	if oauthCookieCount(r) > 4 {
		oauthHTTPFailure(response, ErrBrowserDenied)
		return
	}
	in, e := h.browserInput(ctx, r, op)
	if e != nil {
		oauthHTTPFailure(response, e)
		return
	}
	binding, e := strictBrowserCookie(r, oauthRequestCookiePrefix+in.RequestID)
	if e != nil {
		oauthHTTPFailure(response, e)
		return
	}
	business, e := h.boundary.BusinessCookie(r)
	if e != nil {
		// Anonymous OAuth input must never synthesize an organization or user.
		writeJSON(response, 401, map[string]string{"error": "business_login_required"})
		return
	}
	ref := OAuthBrowserReference{in.RequestID, binding}
	if op == "confirmation" {
		model, e := h.service.Confirmation(ctx, ref, business, source)
		if e != nil {
			oauthHTTPFailure(response, e)
			return
		}
		path, e := h.service.confirmationDecisionPath(ctx, ref, model.RequestID)
		if e != nil {
			oauthHTTPFailure(response, e)
			return
		}
		writeJSON(response, 200, struct {
			OAuthConfirmation
			DecisionPath string `json:"decision_path"`
		}{model, path})
		return
	}
	location, e := h.service.Decide(ctx, ref, connection, in.Authorization, business, in.Decision, in.CSRF, source)
	if e != nil {
		oauthHTTPFailure(response, e)
		return
	}
	clearBrowserCookie(response, oauthRequestCookiePrefix+in.RequestID)
	response.Header().Set("Location", location)
	response.WriteHeader(302)
}

func (h *OAuthBrowserHTTPHandler) authorize(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || len(r.Header.Values("Content-Type")) != 0 || len(r.Header.Values("Content-Encoding")) != 0 || len(r.Header.Values("Authorization")) != 0 || r.URL.ForceQuery {
		oauthHTTPFailure(w, ErrBrowserDenied)
		return
	}
	if oauthCookieCount(r) >= 4 {
		oauthHTTPFailure(w, ErrBrowserFlowBusy)
		return
	}
	binding, _, e := NewBrowserFlowSecrets()
	if e != nil {
		oauthHTTPFailure(w, e)
		return
	}
	request, e := h.service.Save(ctx, r.URL.RawQuery, binding)
	if e == nil {
		e = setBrowserCookie(w, oauthRequestCookiePrefix+request.RequestID, binding, request.ExpiresAt, 5*time.Minute)
	}
	if e != nil {
		oauthHTTPFailure(w, e)
		return
	}
	w.Header().Set("Location", "/#/settings?oauth_request="+request.RequestID)
	w.WriteHeader(303)
}

var _ http.Handler = (*OAuthBrowserHTTPHandler)(nil)
