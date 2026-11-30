package desktopoauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

//go:embed browser_handoff_receiver.html
var browserHandoffHTML string

func handoffReference(value string) bool {
	return browserOpaque(value, 256) && !strings.ContainsAny(value, `\/?#`)
}

func (h *BrowserHTTPHandler) handoffReceiver(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 || len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Content-Type")) != 0 || len(r.Header.Values("Content-Encoding")) != 0 {
		browserHTTPFailure(w, ErrBrowserDenied)
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		browserHTTPFailure(w, ErrUnavailable)
		return
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'nonce-"+nonce+"'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(strings.ReplaceAll(browserHandoffHTML, "@@NONCE@@", nonce)))
}

func (b *BrowserBoundary) handoffPost(r *http.Request) (BrowserCallback, error) {
	var out BrowserCallback
	if b == nil || r == nil || r.Method != "POST" || r.URL.Path != BrowserHTTPRoot+"callback" || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery ||
		len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != b.origin || len(r.Header.Values("Authorization")) != 0 ||
		len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" || len(r.Header.Values("Content-Encoding")) != 0 ||
		len(r.Header.Values("Sec-Fetch-Site")) != 1 || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		len(r.Header.Values("Sec-Fetch-Dest")) != 1 || r.Header.Get("Sec-Fetch-Dest") != "empty" ||
		len(r.Header.Values("Sec-Fetch-Mode")) != 1 || (r.Header.Get("Sec-Fetch-Mode") != "cors" && r.Header.Get("Sec-Fetch-Mode") != "same-origin") ||
		len(r.Header.Values("X-VF-Browser-Request")) != 1 || r.Header.Get("X-VF-Browser-Request") != "handoff" {
		return out, ErrBrowserDenied
	}
	var input struct {
		State      string `json:"state"`
		HandoffRef string `json:"handoff_ref"`
	}
	if strictjson.Decode(r.Body, maxBody, &input) != nil || !browserSecret(input.State) || !handoffReference(input.HandoffRef) {
		return out, ErrBrowserDenied
	}
	return BrowserCallback{State: input.State, HandoffRef: input.HandoffRef}, nil
}

// Cookie names only bound candidate IDs; every value is independently checked
// against the original digest after the unique Station/state lookup. Never
// locate by state alone, or silently skip a malformed shadow flow cookie.
func handoffFlowCandidates(r *http.Request) ([]string, error) {
	return browserFlowCandidates(r, false)
}

func browserFlowCandidates(r *http.Request, allowEmpty bool) ([]string, error) {
	if r == nil {
		return nil, ErrBrowserDenied
	}
	for _, line := range r.Header.Values("Cookie") {
		for _, piece := range strings.Split(line, ";") {
			piece = strings.TrimSpace(piece)
			if strings.HasPrefix(piece, browserFlowCookiePrefix) {
				name, _, ok := strings.Cut(piece, "=")
				if !ok || !browserID(strings.TrimPrefix(name, browserFlowCookiePrefix)) {
					return nil, ErrBrowserDenied
				}
			}
		}
	}
	counts, n := browserCookieCounts(r)
	if (n < 1 && !allowEmpty) || n > 4 {
		return nil, ErrBrowserDenied
	}
	ids := make([]string, 0, n)
	for name, count := range counts {
		if !strings.HasPrefix(name, browserFlowCookiePrefix) {
			continue
		}
		id := strings.TrimPrefix(name, browserFlowCookiePrefix)
		if count != 1 || !browserID(id) {
			return nil, ErrBrowserDenied
		}
		if _, err := strictBrowserCookie(r, name); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if len(ids) != n {
		return nil, ErrBrowserDenied
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *BrowserFlowService) handoffIntent(ctx context.Context, state string, ids []string) (string, error) {
	if !browserSecret(state) || len(ids) < 1 || len(ids) > 4 {
		return "", ErrBrowserDenied
	}
	hash := sha256.Sum256([]byte(state))
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	rows, err := s.pool.Query(ctx, `SELECT intent_id::text FROM studio.business_browser_flows WHERE station_id=$1
 AND state_hash=$2 AND intent_id=ANY($3::uuid[]) AND provider_ref=$4
 AND status IN ('registered','exchanging','cookie_pending','completed')
 AND expires_at>clock_timestamp() AND request_expires_at>clock_timestamp() LIMIT 2`, s.station, hash[:], ids, centerBrowserProvider)
	if err != nil {
		return "", ErrUnavailable
	}
	defer rows.Close()
	found := ""
	n := 0
	for rows.Next() {
		if rows.Scan(&found) != nil {
			return "", ErrUnavailable
		}
		n++
	}
	if rows.Err() != nil {
		return "", ErrUnavailable
	}
	if n != 1 {
		return "", ErrBrowserDenied
	}
	return found, nil
}

func browserCompletionLocation(intent, target string) (string, error) {
	if !browserID(intent) {
		return "", ErrBrowserDenied
	}
	location := "/#/settings?browser_intent=" + intent
	if strings.HasPrefix(target, oauthTargetPrefix) {
		id := strings.TrimPrefix(target, oauthTargetPrefix)
		if !browserID(id) {
			return "", ErrBrowserDenied
		}
		location += "&oauth_request=" + id
	} else if strings.HasPrefix(target, nativeTargetPrefix) {
		id := strings.TrimPrefix(target, nativeTargetPrefix)
		if !browserID(id) {
			return "", ErrBrowserDenied
		}
		location += "&native_preparation=" + id
	}
	return location, nil
}

func (h *BrowserHTTPHandler) fragmentCallback(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if businessCookiePresent(r) {
		browserHTTPFailure(w, ErrBrowserDenied)
		return
	}
	in, err := h.boundary.handoffPost(r)
	var ids []string
	if err == nil {
		ids, err = handoffFlowCandidates(r)
	}
	if err == nil {
		in.IntentID, err = h.flows.handoffIntent(ctx, in.State, ids)
	}
	var ref BrowserReference
	var target, location string
	if err == nil {
		ref, target, err = h.reference(ctx, r, in.IntentID)
	}
	if err == nil {
		err = h.checkTarget(ctx, r, ref, target, in.State)
	}
	if err == nil {
		location, err = browserCompletionLocation(in.IntentID, target)
	}
	var out BrowserDelivery
	if err == nil {
		out, err = h.flows.Complete(ctx, ref, in.State, in.HandoffRef)
	}
	if err == nil {
		err = h.boundary.SetBusinessCookie(w, out.Secret, out.ExpiresAt)
	}
	if err != nil {
		browserHTTPFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cookie_pending", "location": location})
}
