package desktopoauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrBrowserFlowBusy = errors.New("business browser operation in progress")
var ErrBrowserFlowRecoveryRequired = errors.New("business browser recovery required")
var flowProvider = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

type BrowserFlowStart struct {
	BrowserBegin
	State string
}
type BrowserFlowInfo struct {
	IntentID, Status string
	Revision         int64
	ExpiresAt        time.Time
}
type BrowserFlowService struct {
	pool    *pgxpool.Pool
	station string
	core    *BrowserClient
}

func NewBrowserFlowService(pool *pgxpool.Pool, station string, core *BrowserClient) (*BrowserFlowService, error) {
	if pool == nil || !browserID(station) || core == nil || core.station != station {
		return nil, ErrInvalid
	}
	return &BrowserFlowService{pool, station, core}, nil
}

type browserFlowFact struct {
	intent, org, provider, context, status string
	browserHash, stateHash                 []byte
	created, expires                       time.Time
	revision                               int64
	request                                *string
	requestEnd                             *time.Time
	handoff                                []byte
	lease                                  *string
	leaseEnd, attempted, recoverAfter      *time.Time
	session                                *string
	sessionEnd                             *time.Time
}
type browserFlowQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *BrowserFlowService) fact(ctx context.Context, q browserFlowQuery, ref BrowserReference, locked bool) (browserFlowFact, error) {
	var f browserFlowFact
	if !browserReferenceValid(ref) {
		return f, ErrBrowserDenied
	}
	suffix := ""
	if locked {
		suffix = " FOR UPDATE"
	}
	e := q.QueryRow(ctx, `SELECT intent_id::text,organization_id::text,provider_ref,context_sha256,status,browser_hash,state_hash,
 created_at,expires_at,revision,request_ref,request_expires_at,handoff_hash,lease_id::text,lease_expires_at,
 attempted_at,recover_after,session_id::text,session_expires_at FROM studio.business_browser_flows
 WHERE intent_id=$1 AND station_id=$2`+suffix, ref.IntentID, s.station).Scan(&f.intent, &f.org, &f.provider, &f.context, &f.status, &f.browserHash, &f.stateHash,
		&f.created, &f.expires, &f.revision, &f.request, &f.requestEnd, &f.handoff, &f.lease, &f.leaseEnd, &f.attempted, &f.recoverAfter, &f.session, &f.sessionEnd)
	if errors.Is(e, pgx.ErrNoRows) {
		return f, ErrBrowserDenied
	}
	if e != nil {
		return f, ErrUnavailable
	}
	h := sha256.Sum256([]byte(ref.BrowserBinding))
	if f.context != ref.ContextSHA256 || subtle.ConstantTimeCompare(h[:], f.browserHash) != 1 {
		return browserFlowFact{}, ErrBrowserDenied
	}
	return f, nil
}
func (f browserFlowFact) info() BrowserFlowInfo {
	return BrowserFlowInfo{f.intent, f.status, f.revision, f.expires.UTC()}
}
func (f browserFlowFact) live(now time.Time) bool {
	return f.expires.After(now) && (f.requestEnd == nil || f.requestEnd.After(now))
}
func flowNow(ctx context.Context, q browserFlowQuery) (time.Time, error) {
	var now time.Time
	if q.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now) != nil {
		return now, ErrUnavailable
	}
	return now, nil
}
func flowID() (string, error) {
	id, e := uuid.NewV7()
	if e != nil {
		return "", ErrUnavailable
	}
	return id.String(), nil
}
func flowEvent(ctx context.Context, tx pgx.Tx, id, status string, revision int64) error {
	event, e := flowID()
	if e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `INSERT INTO studio.business_browser_flow_events(event_id,intent_id,revision,action) VALUES($1,$2,$3,$4)`, event, id, revision, status); e != nil {
		return ErrUnavailable
	}
	return nil
}

// Prepare commits the original target and two independent secret digests BEFORE
// provider I/O. Inputs come from the controlled origin controller, never from
// claims in the provider callback. Raw state/binding are never persisted.
func (s *BrowserFlowService) Prepare(ctx context.Context, in BrowserFlowStart) (BrowserFlowInfo, error) {
	var empty BrowserFlowInfo
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx.Rollback(context.Background())
	out, e := s.prepareInTransaction(ctx, tx, in)
	if e != nil {
		return empty, e
	}
	if tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	return out, nil
}

// prepareInTransaction lets the original CSRF claim and flow audit commit
// together. It performs no Core or provider I/O.
func (s *BrowserFlowService) prepareInTransaction(ctx context.Context, tx pgx.Tx, in BrowserFlowStart) (BrowserFlowInfo, error) {
	var empty BrowserFlowInfo
	ref := BrowserReference{in.IntentID, in.ContextSHA256, in.BrowserBinding}
	if !browserReferenceValid(ref) || !browserID(in.OrganizationID) || !flowProvider.MatchString(in.ProviderRef) || !browserSecret(in.State) || in.State == in.BrowserBinding {
		return empty, ErrInvalid
	}
	in.ExpiresAt = in.ExpiresAt.UTC().Truncate(time.Microsecond)
	now, e := flowNow(ctx, tx)
	if e != nil {
		return empty, e
	}
	if !in.ExpiresAt.After(now) || in.ExpiresAt.After(now.Add(5*time.Minute)) {
		return empty, ErrBrowserDenied
	}
	bh, sh := sha256.Sum256([]byte(in.BrowserBinding)), sha256.Sum256([]byte(in.State))
	tag, e := tx.Exec(ctx, `INSERT INTO studio.business_browser_flows(intent_id,station_id,organization_id,provider_ref,context_sha256,
 browser_hash,state_hash,created_at,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(intent_id) DO NOTHING`,
		in.IntentID, s.station, in.OrganizationID, in.ProviderRef, in.ContextSHA256, bh[:], sh[:], now, in.ExpiresAt)
	if e != nil {
		return empty, ErrUnavailable
	}
	f, e := s.fact(ctx, tx, ref, true)
	if e != nil {
		return empty, e
	}
	if f.org != in.OrganizationID || f.provider != in.ProviderRef || !f.expires.Equal(in.ExpiresAt) || subtle.ConstantTimeCompare(sh[:], f.stateHash) != 1 {
		return empty, ErrBrowserDenied
	}
	if tag.RowsAffected() == 1 {
		if e = flowEvent(ctx, tx, f.intent, "prepared", f.revision); e != nil {
			return empty, e
		}
	}
	return f.info(), nil
}

// Register recovers the SAME Core intent after response loss. The local pool
// connection has been returned before Core I/O, including with MaxConns=1.
func (s *BrowserFlowService) Register(ctx context.Context, ref BrowserReference) (BrowserIntent, error) {
	var empty BrowserIntent
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	tx0, e := s.pool.Begin(ctx)
	if e != nil {
		return empty, ErrUnavailable
	}
	defer tx0.Rollback(context.Background())
	f, e := s.fact(ctx, tx0, ref, true)
	if e != nil {
		return empty, e
	}
	if !f.live(time.Now()) || (f.status != "prepared" && f.status != "registered") {
		return empty, ErrBrowserDenied
	}
	if f.status == "registered" {
		return BrowserIntent{f.intent, f.provider, *f.request, f.requestEnd.UTC()}, nil
	}
	if _, e = tx0.Exec(ctx, `INSERT INTO studio.business_browser_flow_registrations(intent_id,station_id) VALUES($1,$2) ON CONFLICT(intent_id) DO NOTHING`, f.intent, s.station); e != nil {
		return empty, ErrUnavailable
	}
	if tx0.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	out, e := s.core.Begin(ctx, BrowserBegin{f.intent, f.provider, f.org, f.context, ref.BrowserBinding, f.expires.UTC()})
	if e != nil {
		return empty, e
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
	if !current.live(now) {
		return empty, ErrBrowserDenied
	}
	if current.status == "registered" {
		if *current.request != out.RequestRef || !current.requestEnd.Equal(out.ExpiresAt) {
			return empty, ErrBrowserDenied
		}
	} else {
		if current.status != "prepared" {
			return empty, ErrBrowserDenied
		}
		if _, e = tx.Exec(ctx, `UPDATE studio.business_browser_flows SET status='registered',revision=revision+1,
 request_ref=$2,request_expires_at=$3 WHERE intent_id=$1`, f.intent, out.RequestRef, out.ExpiresAt); e != nil {
			return empty, ErrUnavailable
		}
		if e = flowEvent(ctx, tx, f.intent, "registered", current.revision+1); e != nil {
			return empty, e
		}
	}
	if tx.Commit(ctx) != nil {
		return empty, ErrUnavailable
	}
	return out, nil
}
