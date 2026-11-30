package desktopoauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type OAuthBrowserReference struct{ RequestID, Binding string }
type OAuthBrowserRequest struct {
	RequestID string    `json:"request_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

type OAuthBrowserService struct {
	pool    *pgxpool.Pool
	core    *OAuthBrowserClient
	station string
}

func NewOAuthBrowserService(pool *pgxpool.Pool, core *OAuthBrowserClient) (*OAuthBrowserService, error) {
	if pool == nil || core == nil {
		return nil, ErrInvalid
	}
	return &OAuthBrowserService{pool, core, core.station}, nil
}

type oauthBrowserFact struct {
	NativeAuthorization
	id, status              string
	expires                 time.Time
	revision                int64
	businessHash            []byte
	lease, authorization    *string
	leaseExpires, modelEnds *time.Time
}

func (s *OAuthBrowserService) fact(ctx context.Context, q browserFlowQuery, ref OAuthBrowserReference, locked bool) (oauthBrowserFact, error) {
	var f oauthBrowserFact
	if !browserID(ref.RequestID) || !browserSecret(ref.Binding) {
		return f, ErrBrowserDenied
	}
	suffix := ""
	if locked {
		suffix = " FOR UPDATE"
	}
	var binding []byte
	e := q.QueryRow(ctx, `SELECT request_id::text,original_query,connection_id::text,redirect_uri,original_state,
 status,expires_at,revision,browser_hash,business_hash,lease_id::text,lease_expires_at,authorization_id::text,model_expires_at
 FROM studio.oauth_browser_requests WHERE station_id=$1 AND request_id=$2`+suffix, s.station, ref.RequestID).Scan(
		&f.id, &f.Query, &f.ConnectionID, &f.RedirectURI, &f.State, &f.status, &f.expires, &f.revision,
		&binding, &f.businessHash, &f.lease, &f.leaseExpires, &f.authorization, &f.modelEnds)
	if errors.Is(e, pgx.ErrNoRows) {
		return f, ErrBrowserDenied
	}
	if e != nil {
		return f, ErrUnavailable
	}
	h := sha256.Sum256([]byte(ref.Binding))
	if subtle.ConstantTimeCompare(h[:], binding) != 1 {
		return oauthBrowserFact{}, ErrBrowserDenied
	}
	return f, nil
}

func oauthBrowserEvent(ctx context.Context, tx pgx.Tx, id, action string, revision int64) error {
	event, e := flowID()
	if e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `INSERT INTO studio.oauth_browser_request_events(event_id,request_id,revision,action) VALUES($1,$2,$3,$4)`, event, id, revision, action); e != nil {
		return ErrUnavailable
	}
	return nil
}

// Save records an untrusted request before any Core call. Possession is an
// independent Cookie digest, not a locator, OAuth state or user identity.
func (s *OAuthBrowserService) Save(ctx context.Context, query, binding string) (OAuthBrowserRequest, error) {
	var empty OAuthBrowserRequest
	a, e := parseNativeAuthorization(s.core.origin, query)
	if e != nil || !browserSecret(binding) {
		return empty, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	id, e := flowID()
	if e != nil {
		return empty, e
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	now, e := flowNow(ctx, tx)
	if e != nil {
		return empty, e
	}
	h := sha256.Sum256([]byte(binding))
	expires := now.Add(5 * time.Minute)
	if _, e = tx.Exec(ctx, `INSERT INTO studio.oauth_browser_requests(request_id,station_id,connection_id,original_query,redirect_uri,original_state,browser_hash,created_at,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, s.station, a.ConnectionID, a.Query, a.RedirectURI, a.State, h[:], now, expires); e != nil {
		return empty, ErrUnavailable
	}
	if oauthBrowserEvent(ctx, tx, id, "pending", 1) != nil || tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	return OAuthBrowserRequest{id, expires.UTC()}, nil
}

func oauthBusinessMatches(f oauthBrowserFact, secret string) bool {
	if !browserSecret(secret) {
		return false
	}
	h := sha256.Sum256([]byte(secret))
	return f.businessHash == nil || subtle.ConstantTimeCompare(h[:], f.businessHash) == 1
}

// claimModel invalidates the preceding model. No connection is held over Core
// I/O, and a slow prior response cannot replace a later lease/model.
func (s *OAuthBrowserService) claimModel(ctx context.Context, ref OAuthBrowserReference, business string) (oauthBrowserFact, string, error) {
	var empty oauthBrowserFact
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, "", ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	f, e := s.fact(ctx, tx, ref, true)
	if e != nil {
		return empty, "", e
	}
	now, e := flowNow(ctx, tx)
	if e != nil {
		return empty, "", e
	}
	if !f.expires.After(now) || !oauthBusinessMatches(f, business) || f.status == "deciding" || f.status == "decided" {
		return empty, "", ErrBrowserDenied
	}
	if f.status == "fetching" && f.leaseExpires.After(now) {
		return empty, "", ErrBrowserFlowBusy
	}
	lease, e := flowID()
	if e != nil {
		return empty, "", e
	}
	h := sha256.Sum256([]byte(business))
	if _, e = tx.Exec(ctx, `UPDATE studio.oauth_browser_requests SET status='fetching',revision=revision+1,
 business_hash=$2,lease_id=$3,lease_expires_at=$4,authorization_id=NULL,model_expires_at=NULL WHERE request_id=$1`, f.id, h[:], lease, now.Add(4*time.Second)); e != nil {
		return empty, "", ErrUnavailable
	}
	if oauthBrowserEvent(ctx, tx, f.id, "fetching", f.revision+1) != nil || tx.Commit(ctx) != nil {
		return empty, "", ErrUnavailable
	}
	return f, lease, nil
}

func (s *OAuthBrowserService) Confirmation(ctx context.Context, ref OAuthBrowserReference, business, source string) (OAuthConfirmation, error) {
	var empty OAuthConfirmation
	if !browserSecret(business) || !oauthSourceValid(source) {
		return empty, ErrBrowserDenied
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	f, lease, e := s.claimModel(ctx, ref, business)
	if e != nil {
		return empty, e
	}
	model, e := s.core.Authorize(ctx, f.Query, business, source)
	if e != nil {
		return empty, e // Original lease expires; no automatic Core retry.
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	current, e := s.fact(ctx, tx, ref, true)
	if e != nil {
		return empty, e
	}
	now, e := flowNow(ctx, tx)
	if e != nil {
		return empty, e
	}
	if current.status != "fetching" || current.lease == nil || *current.lease != lease || !current.leaseExpires.After(now) || !current.expires.After(now) || !oauthBusinessMatches(current, business) || !model.ExpiresAt.After(now) {
		return empty, ErrBrowserDenied
	}
	if model.ExpiresAt.After(current.expires) {
		model.ExpiresAt = current.expires.UTC()
	}
	if _, e = tx.Exec(ctx, `UPDATE studio.oauth_browser_requests SET status='model',revision=revision+1,
 lease_id=NULL,lease_expires_at=NULL,authorization_id=$2,model_expires_at=$3 WHERE request_id=$1`, f.id, model.RequestID, model.ExpiresAt); e != nil {
		return empty, ErrUnavailable
	}
	if oauthBrowserEvent(ctx, tx, f.id, "model", current.revision+1) != nil || tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	return model, nil
}

func (s *OAuthBrowserService) claimDecision(ctx context.Context, ref OAuthBrowserReference, connection, authorization, business, decision string) (oauthBrowserFact, error) {
	var empty oauthBrowserFact
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	f, e := s.fact(ctx, tx, ref, true)
	if e != nil {
		return empty, e
	}
	now, e := flowNow(ctx, tx)
	if e != nil {
		return empty, e
	}
	if f.status != "model" || f.ConnectionID != connection || f.authorization == nil || *f.authorization != authorization || !f.expires.After(now) || !f.modelEnds.After(now) || !oauthBusinessMatches(f, business) {
		return empty, ErrBrowserDenied
	}
	if _, e = tx.Exec(ctx, `UPDATE studio.oauth_browser_requests SET status='deciding',revision=revision+1,decision=$2,decision_started_at=$3 WHERE request_id=$1`, f.id, decision, now); e != nil {
		return empty, ErrUnavailable
	}
	if oauthBrowserEvent(ctx, tx, f.id, "deciding", f.revision+1) != nil || tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	return f, nil
}

func (s *OAuthBrowserService) Decide(ctx context.Context, ref OAuthBrowserReference, connection, authorization, business, decision, proof, source string) (string, error) {
	if !browserID(connection) || !browserID(authorization) || !browserSecret(business) || !browserSecret(proof) || !oauthSourceValid(source) || (decision != "allow" && decision != "deny") {
		return "", ErrBrowserDenied
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	f, e := s.claimDecision(ctx, ref, connection, authorization, business, decision)
	if e != nil {
		return "", e
	}
	location, e := s.core.Decide(ctx, f.NativeAuthorization, authorization, business, decision, proof, source)
	if e != nil {
		return "", ErrOAuthRestartRequired // Even a timeout is never replayable.
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return "", ErrOAuthRestartRequired
	}
	defer tx.Rollback(context.Background())
	tag, e := tx.Exec(ctx, `UPDATE studio.oauth_browser_requests SET status='decided',revision=revision+1,decided_at=clock_timestamp()
 WHERE request_id=$1 AND station_id=$2 AND status='deciding' AND revision=$3`, f.id, s.station, f.revision+1)
	if e != nil || tag.RowsAffected() != 1 {
		return "", ErrOAuthRestartRequired
	}
	if oauthBrowserEvent(ctx, tx, f.id, "decided", f.revision+2) != nil || tx.Commit(ctx) != nil {
		return "", ErrOAuthRestartRequired
	}
	return location, nil
}
