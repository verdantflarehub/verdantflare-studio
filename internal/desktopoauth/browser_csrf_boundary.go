package desktopoauth

import (
	"context"
	"net/http"
	"time"
)

const browserCSRFCookiePrefix = "__Host-vf-browser-csrf-"

// CSRFNavigation refuses cross-site and top-level navigation bootstraps. This
// is a browser-origin check, never a user identity or an abuse limiter.
func (b *BrowserBoundary) CSRFNavigation(r *http.Request, path string) error {
	if b == nil || r == nil || path != "/identity/business-browser/csrf" || r.Method != "GET" || r.URL.Path != path || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 ||
		len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Content-Type")) != 0 || len(r.Header.Values("Content-Encoding")) != 0 ||
		len(r.Header.Values("Sec-Fetch-Site")) != 1 || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		len(r.Header.Values("Sec-Fetch-Dest")) != 1 || r.Header.Get("Sec-Fetch-Dest") != "empty" ||
		len(r.Header.Values("Sec-Fetch-Mode")) != 1 || (r.Header.Get("Sec-Fetch-Mode") != "same-origin" && r.Header.Get("Sec-Fetch-Mode") != "cors") ||
		len(r.Header.Values("X-VF-Browser-Request")) != 1 || r.Header.Get("X-VF-Browser-Request") != "csrf" ||
		len(r.Header.Values("Origin")) > 1 || (len(r.Header.Values("Origin")) == 1 && r.Header.Get("Origin") != b.origin) {
		return ErrBrowserDenied
	}
	return nil
}

func csrfCookieCount(r *http.Request) int {
	counts, _ := browserCookieCounts(r)
	n := 0
	for name, count := range counts {
		if len(name) >= len(browserCSRFCookiePrefix) && name[:len(browserCSRFCookiePrefix)] == browserCSRFCookiePrefix {
			n += count
		}
	}
	return n
}

func (b *BrowserBoundary) CanIssueCSRF(r *http.Request) error {
	if b == nil || r == nil {
		return ErrBrowserDenied
	}
	if csrfCookieCount(r) >= 4 {
		return ErrBrowserFlowBusy
	}
	return nil
}
func (b *BrowserBoundary) SetCSRFCookie(w http.ResponseWriter, issue BrowserCSRFIssue) error {
	if b == nil || !validBrowserCSRFProof(issue.BrowserCSRFProof) {
		return ErrBrowserDenied
	}
	return setBrowserCookie(w, browserCSRFCookiePrefix+issue.ID, issue.Binding, issue.ExpiresAt, 5*time.Minute)
}
func (b *BrowserBoundary) ClearCSRFCookie(w http.ResponseWriter, id string) error {
	if b == nil || !browserID(id) {
		return ErrBrowserDenied
	}
	clearBrowserCookie(w, browserCSRFCookiePrefix+id)
	return nil
}

// CSRFRequest closes the origin/content boundary before any database access.
// It then binds the page proof to its independent HttpOnly browser cookie.
func (b *BrowserBoundary) CSRFRequest(r *http.Request) (BrowserCSRFProof, error) {
	var empty BrowserCSRFProof
	if b == nil || r == nil || len(r.Header.Values("X-CSRF-ID")) != 1 || !browserID(r.Header.Get("X-CSRF-ID")) || csrfCookieCount(r) > 4 {
		return empty, ErrBrowserDenied
	}
	proof, e := b.mutationHeaders(r)
	if e != nil {
		return empty, e
	}
	id := r.Header.Get("X-CSRF-ID")
	binding, e := strictBrowserCookie(r, browserCSRFCookiePrefix+id)
	if e != nil {
		return empty, e
	}
	if binding == proof {
		return empty, ErrBrowserDenied
	}
	return BrowserCSRFProof{id, binding, proof}, nil
}

func (b *BrowserBoundary) VerifyCSRF(ctx context.Context, s *BrowserFlowService, r *http.Request) (BrowserCSRFProof, error) {
	in, e := b.CSRFRequest(r)
	if e != nil {
		return BrowserCSRFProof{}, e
	}
	if s == nil {
		return BrowserCSRFProof{}, ErrUnavailable
	}
	if _, e = s.CheckCSRF(ctx, in); e != nil {
		return BrowserCSRFProof{}, e
	}
	return in, nil
}
