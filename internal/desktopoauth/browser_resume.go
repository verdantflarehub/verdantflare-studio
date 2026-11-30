package desktopoauth

import (
	"context"
	"errors"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// BrowserResumeItem is a non-authoritative hint for an already proven original
// flow. It contains no identity, provider challenge, session or browser secret.
type BrowserResumeItem struct {
	IntentID          string    `json:"intent_id"`
	OAuthRequest      string    `json:"oauth_request"`
	CreatedAt         time.Time `json:"created_at"`
	ExpiresAt         time.Time `json:"expires_at"`
	Phase             string    `json:"phase"`
	RetryAfterSeconds int       `json:"retry_after_seconds"`
}

func resumePhase(f browserFlowFact, original bool, now time.Time) (string, int, error) {
	if f.created.After(now) || !f.expires.After(f.created) || f.expires.After(f.created.Add(5*time.Minute)) {
		return "", 0, ErrUnavailable
	}
	switch f.status {
	case "prepared", "registered", "cancelled", "expired":
		return "cancel", 0, nil
	case "restart_required":
		return "terminal", 0, nil
	case "completed":
		if f.live(now) && original {
			return "confirm", 0, nil
		}
		return "terminal", 0, nil
	case "exchanging", "cookie_pending":
		if !f.live(now) {
			return "cancel", 0, nil
		}
		// A missing or impossible guard is not permission to recover immediately.
		if f.recoverAfter == nil || f.attempted == nil || f.attempted.After(now) ||
			!f.recoverAfter.Equal(f.attempted.Add(65*time.Second)) {
			return "", 0, ErrUnavailable
		}
		guard := *f.recoverAfter
		if f.leaseEnd != nil && f.leaseEnd.After(guard) {
			guard = *f.leaseEnd
		}
		seconds := int(math.Ceil(guard.Sub(now).Seconds()))
		if seconds < 0 {
			seconds = 0
		}
		if seconds > 65 {
			return "", 0, ErrUnavailable
		}
		if f.status == "cookie_pending" && original {
			return "confirm", seconds, nil
		}
		if seconds > 0 {
			return "wait", seconds, nil
		}
		return "recover", 0, nil
	default:
		return "", 0, ErrUnavailable
	}
}

func (h *BrowserHTTPHandler) resume(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if strictjson.Decode(r.Body, maxBody, &empty) != nil {
		browserHTTPFailure(w, ErrBrowserDenied)
		return
	}
	ids, err := browserFlowCandidates(r, true)
	if err != nil {
		browserHTTPFailure(w, err)
		return
	}
	items := make([]BrowserResumeItem, 0, len(ids))
	for _, id := range ids {
		// These calls finish every database read before resolving the target. In
		// particular a single-connection pool never remains held across a resolver.
		ref, target, err := h.reference(ctx, r, id)
		if err != nil {
			browserHTTPFailure(w, err)
			return
		}
		f, err := h.flows.fact(ctx, h.flows.pool, ref, false)
		if err != nil {
			browserHTTPFailure(w, err)
			return
		}
		now, err := flowNow(ctx, h.flows.pool)
		if err != nil {
			browserHTTPFailure(w, err)
			return
		}
		requestID := ""
		if f.live(now) && f.status != "cancelled" && f.status != "expired" && f.status != "restart_required" && strings.HasPrefix(target, oauthTargetPrefix) {
			if err := h.checkTarget(ctx, r, ref, target, ""); err != nil {
				if !errors.Is(err, ErrBrowserDenied) && !errors.Is(err, ErrInvalid) {
					browserHTTPFailure(w, ErrUnavailable)
					return
				}
			} else {
				requestID = strings.TrimPrefix(target, oauthTargetPrefix)
				if !browserID(requestID) {
					browserHTTPFailure(w, ErrUnavailable)
					return
				}
			}
		}
		phase, retry, err := resumePhase(f, requestID != "", now)
		if err != nil {
			browserHTTPFailure(w, err)
			return
		}
		items = append(items, BrowserResumeItem{id, requestID, f.created.UTC(), f.expires.UTC(), phase, retry})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].IntentID < items[j].IntentID
		}
		return items[i].CreatedAt.Before(items[j].CreatedAt)
	})
	writeJSON(w, 200, struct {
		Items []BrowserResumeItem `json:"items"`
	}{items})
}
