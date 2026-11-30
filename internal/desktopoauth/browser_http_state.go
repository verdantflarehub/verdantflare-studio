package desktopoauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrBrowserRateLimited = errors.New("business browser source limit exceeded")

// BrowserTargetAuthority must resolve an original server-issued business
// reference against current signed installation/connection facts. No default
// implementation, browser-supplied target fields or administrator fallback.
type BrowserTargetAuthority interface {
	StationID() string
	ResolveBrowserTarget(context.Context, BrowserTargetReference) (BrowserTarget, error)
}

// BrowserBinding is transient original-browser proof, never a locator or identity.
type BrowserTargetReference struct {
	Reference, BrowserBinding string
}
type BrowserTarget struct {
	OrganizationID, ProviderRef, ContextSHA256 string
	ExpiresAt                                  time.Time
}

func validBrowserTarget(t BrowserTarget) bool {
	d, e := hex.DecodeString(t.ContextSHA256)
	return browserID(t.OrganizationID) && flowProvider.MatchString(t.ProviderRef) && e == nil && len(d) == 32 && hex.EncodeToString(d) == t.ContextSHA256 && t.ExpiresAt.After(time.Now())
}

func (s *BrowserFlowService) originalReference(ctx context.Context, intent, binding string) (BrowserReference, string, error) {
	var empty BrowserReference
	if !browserID(intent) || !browserSecret(binding) {
		return empty, "", ErrBrowserDenied
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var digest, target string
	e := s.pool.QueryRow(ctx, `SELECT f.context_sha256,t.target_ref FROM studio.business_browser_flows f
 JOIN studio.business_browser_flow_targets t ON t.intent_id=f.intent_id AND t.station_id=f.station_id
 WHERE f.intent_id=$1 AND f.station_id=$2`, intent, s.station).Scan(&digest, &target)
	if errors.Is(e, pgx.ErrNoRows) {
		return empty, "", ErrBrowserDenied
	}
	if e != nil {
		return empty, "", ErrUnavailable
	}
	ref := BrowserReference{intent, digest, binding}
	if _, e = s.fact(ctx, s.pool, ref, false); e != nil {
		return empty, "", e
	}
	return ref, target, nil
}

func (s *BrowserFlowService) checkHTTPTarget(ctx context.Context, ref BrowserReference, target BrowserTarget, state string) error {
	if !validBrowserTarget(target) {
		return ErrBrowserDenied
	}
	f, e := s.fact(ctx, s.pool, ref, false)
	if e != nil {
		return e
	}
	if !f.live(time.Now()) || f.org != target.OrganizationID || f.provider != target.ProviderRef || f.context != target.ContextSHA256 {
		return ErrBrowserDenied
	}
	if state != "" {
		h := sha256.Sum256([]byte(state))
		if !browserSecret(state) || subtle.ConstantTimeCompare(h[:], f.stateHash) != 1 {
			return ErrBrowserDenied
		}
	}
	return nil
}

// limitHTTP uses the same durable bucket for every replica, and never stores
// an IP. Canonical lock order is Station then source; failed source debit rolls
// back the Station debit. Trusted source extraction happens before this call.
func (s *BrowserFlowService) limitHTTP(ctx context.Context, source string) error {
	b, e := hex.DecodeString(source)
	if e != nil || len(b) != 32 || hex.EncodeToString(b) != source {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	for _, bucket := range []struct {
		key                 string
		capacity, perSecond float64
	}{{"station", 600, 10}, {"source:" + source, 60, 1}} {
		if _, e = tx.Exec(ctx, `INSERT INTO studio.business_browser_rate_buckets(station_id,bucket_key,available,updated_at)
 VALUES($1,$2,$3,clock_timestamp()) ON CONFLICT DO NOTHING`, s.station, bucket.key, bucket.capacity); e != nil {
			return ErrUnavailable
		}
		var available float64
		var updated time.Time
		if e = tx.QueryRow(ctx, `SELECT available,updated_at FROM studio.business_browser_rate_buckets WHERE station_id=$1 AND bucket_key=$2 FOR UPDATE`, s.station, bucket.key).Scan(&available, &updated); e != nil {
			return ErrUnavailable
		}
		now, e := flowNow(ctx, tx)
		if e != nil {
			return e
		}
		if updated.After(now) {
			return ErrUnavailable
		}
		available = math.Min(bucket.capacity, available+now.Sub(updated).Seconds()*bucket.perSecond)
		if available < 1 {
			return ErrBrowserRateLimited
		}
		if _, e = tx.Exec(ctx, `UPDATE studio.business_browser_rate_buckets SET available=$3,updated_at=$4 WHERE station_id=$1 AND bucket_key=$2`, s.station, bucket.key, available-1, now); e != nil {
			return ErrUnavailable
		}
	}
	if tx.Commit(ctx) != nil {
		return ErrUnavailable
	}
	return nil
}
