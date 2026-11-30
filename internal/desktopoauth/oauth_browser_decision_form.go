package desktopoauth

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type oauthBrowserInput struct {
	RequestID     string `json:"request_id"`
	Authorization string `json:"authorization_request_id,omitempty"`
	Decision      string `json:"decision,omitempty"`
	CSRF          string `json:"csrf_proof,omitempty"`
}

func validOAuthBrowserInput(in oauthBrowserInput, operation string) bool {
	return browserID(in.RequestID) &&
		((operation == "confirmation" && in.Authorization == "" && in.Decision == "" && in.CSRF == "") ||
			(operation == "decision" && browserID(in.Authorization) && (in.Decision == "allow" || in.Decision == "deny") && browserSecret(in.CSRF)))
}

// A native top-level form cannot set JSON/custom headers. Keep its independent
// boundary explicit; never synthesize request headers or weaken other routes.
func (b *BrowserBoundary) decisionFormHeaders(r *http.Request) error {
	if b == nil || r == nil || r.URL == nil || r.Method != "POST" || oauthDecisionConnection(r.URL.Path) == "" ||
		r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery ||
		len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != b.origin ||
		len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Content-Encoding")) != 0 ||
		len(r.Header.Values("X-CSRF-ID")) != 0 || len(r.Header.Values("X-CSRF-Token")) != 0 ||
		len(r.Header.Values("Content-Type")) != 1 || len(r.Header.Get("Content-Type")) > 128 ||
		len(r.Header.Values("Sec-Fetch-Site")) != 1 || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		len(r.Header.Values("Sec-Fetch-Mode")) != 1 || r.Header.Get("Sec-Fetch-Mode") != "navigate" ||
		len(r.Header.Values("Sec-Fetch-Dest")) != 1 || r.Header.Get("Sec-Fetch-Dest") != "document" ||
		len(r.Header.Values("Sec-Fetch-User")) > 1 || (len(r.Header.Values("Sec-Fetch-User")) == 1 && r.Header.Get("Sec-Fetch-User") != "?1") ||
		csrfCookieCount(r) > 4 || r.ContentLength > maxBody {
		return ErrBrowserDenied
	}
	media, params, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || media != "application/x-www-form-urlencoded" || len(params) > 1 || strings.Count(r.Header.Get("Content-Type"), ";") > 1 {
		return ErrBrowserDenied
	}
	for key, value := range params {
		if key != "charset" || !strings.EqualFold(value, "utf-8") {
			return ErrBrowserDenied
		}
	}
	return nil
}

func parseOAuthDecisionForm(raw []byte) (oauthBrowserInput, string, string, error) {
	empty := oauthBrowserInput{}
	if len(raw) == 0 || len(raw) > maxBody {
		return empty, "", "", ErrBrowserDenied
	}
	v, e := url.ParseQuery(string(raw))
	keys := []string{"request_id", "authorization_request_id", "decision", "csrf_proof", "csrf_id", "browser_csrf_proof"}
	if e != nil || len(v) != len(keys) {
		return empty, "", "", ErrBrowserDenied
	}
	for _, key := range keys {
		if len(v[key]) != 1 || v[key][0] == "" {
			return empty, "", "", ErrBrowserDenied
		}
	}
	in := oauthBrowserInput{v.Get("request_id"), v.Get("authorization_request_id"), v.Get("decision"), v.Get("csrf_proof")}
	if !validOAuthBrowserInput(in, "decision") || !browserID(v.Get("csrf_id")) || !browserSecret(v.Get("browser_csrf_proof")) {
		return empty, "", "", ErrBrowserDenied
	}
	return in, v.Get("csrf_id"), v.Get("browser_csrf_proof"), nil
}

func (h *OAuthBrowserHTTPHandler) browserInput(ctx context.Context, r *http.Request, operation string) (oauthBrowserInput, error) {
	empty := oauthBrowserInput{}
	if r.Header.Get("Content-Type") == "application/json" {
		if _, e := h.boundary.VerifyCSRF(ctx, h.flows, r); e != nil {
			return empty, e
		}
		var in oauthBrowserInput
		if strictjson.Decode(r.Body, maxBody, &in) != nil || !validOAuthBrowserInput(in, operation) {
			return empty, ErrBrowserDenied
		}
		return in, nil
	}
	if operation != "decision" || h.boundary.decisionFormHeaders(r) != nil || r.Body == nil {
		return empty, ErrBrowserDenied
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if e != nil {
		return empty, ErrBrowserDenied
	}
	in, id, proof, e := parseOAuthDecisionForm(raw)
	if e != nil {
		return empty, e
	}
	binding, e := strictBrowserCookie(r, browserCSRFCookiePrefix+id)
	if e != nil || binding == proof {
		return empty, ErrBrowserDenied
	}
	if _, e = h.flows.CheckCSRF(ctx, BrowserCSRFProof{id, binding, proof}); e != nil {
		return empty, e
	}
	return in, nil
}

// Derive only a same-origin action for the still-current model. The original
// callback/code/state never enters a frontend-readable confirmation response.
func (s *OAuthBrowserService) confirmationDecisionPath(ctx context.Context, ref OAuthBrowserReference, authorizationID string) (string, error) {
	f, e := s.fact(ctx, s.pool, ref, false)
	if e != nil {
		return "", e
	}
	if f.status != "model" || f.authorization == nil || *f.authorization != authorizationID || !time.Now().Before(f.expires) || f.modelEnds == nil || !time.Now().Before(*f.modelEnds) {
		return "", ErrBrowserDenied
	}
	return "/connections/" + f.ConnectionID + "/oauth/confirm", nil
}
