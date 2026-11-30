package desktopoauth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
)

type flowSessionFixture struct {
	delivery        BrowserDelivery
	identity        browserIdentityReply
	active, revoked bool
}

// Explicit Core protocol fixture: real Studio persistence/coordinator/typed
// consumer, NOT a production Core or real trusted identity provider.
type flowCoreFixture struct {
	mu                                                               sync.Mutex
	pool                                                             *pgxpool.Pool
	starts                                                           map[string]BrowserBegin
	sessions                                                         map[string]*flowSessionFixture
	cancelled                                                        map[string]bool
	calls                                                            map[string]int
	loseRegister, loseComplete                                       bool
	completeStarted, completeRelease, recoverStarted, recoverRelease chan struct{}
	beginStarted, beginRelease                                       chan struct{}
}

func (*flowCoreFixture) Receiver() string { return "core" }
func (f *flowCoreFixture) Call(ctx context.Context, path string, payload any) ([]byte, error) {
	if f.pool != nil {
		var one int
		if e := f.pool.QueryRow(ctx, `SELECT 1`).Scan(&one); e != nil {
			return nil, e
		}
	}
	b, _ := json.Marshal(payload)
	var in struct {
		RequestID string          `json:"request_id"`
		StationID string          `json:"station_id"`
		Input     json.RawMessage `json:"input"`
	}
	if json.Unmarshal(b, &in) != nil {
		return nil, ErrInvalid
	}
	op := strings.TrimPrefix(path, browserServicePrefix)
	f.mu.Lock()
	f.calls[op]++
	started, release := f.completeStarted, f.completeRelease
	if op == "recover" {
		started, release = f.recoverStarted, f.recoverRelease
	}
	if op == "begin" {
		started, release = f.beginStarted, f.beginRelease
	}
	f.mu.Unlock()
	if (op == "begin" || op == "complete" || op == "recover") && started != nil {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	code := "ok"
	var body any = struct{}{}
	switch op {
	case "begin":
		var start BrowserBegin
		if json.Unmarshal(in.Input, &start) != nil {
			return nil, ErrInvalid
		}
		if previous, ok := f.starts[start.IntentID]; ok {
			if previous != start {
				code = "denied"
			}
		} else {
			f.starts[start.IntentID] = start
		}
		if code == "ok" {
			body = BrowserIntent{start.IntentID, start.ProviderRef, "fixture-request-" + start.IntentID, start.ExpiresAt}
		}
		if f.loseRegister {
			f.loseRegister = false
			return nil, context.DeadlineExceeded
		}
	case "complete":
		var c BrowserComplete
		_ = json.Unmarshal(in.Input, &c)
		start, ok := f.starts[c.IntentID]
		if !ok || f.cancelled[c.IntentID] {
			code = "denied"
			break
		}
		if _, exists := f.sessions[c.IntentID]; exists {
			code = "intent_consumed"
			break
		}
		secret, _, e := NewBrowserFlowSecrets()
		if e != nil {
			return nil, e
		}
		delivery := BrowserDelivery{browserTestID(), secret, time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond), "pending_delivery"}
		identity := browserIdentityFixture(in.StationID)
		identity.OrganizationID = start.OrganizationID
		identity.SessionID = delivery.SessionID
		identity.ExpiresAt = delivery.ExpiresAt
		f.sessions[c.IntentID] = &flowSessionFixture{delivery: delivery, identity: identity}
		body = delivery
		if f.loseComplete {
			f.loseComplete = false
			return nil, context.DeadlineExceeded
		}
	case "resolve":
		var input struct {
			Secret string `json:"browser_secret"`
		}
		_ = json.Unmarshal(in.Input, &input)
		code = "denied"
		for _, session := range f.sessions {
			if session.delivery.Secret == input.Secret && !session.revoked {
				session.active = true
				body = session.identity
				code = "ok"
				break
			}
		}
	case "cancel":
		var ref BrowserReference
		_ = json.Unmarshal(in.Input, &ref)
		if _, exists := f.starts[ref.IntentID]; !exists {
			code = "denied"
		} else if _, ok := f.sessions[ref.IntentID]; ok {
			code = "intent_consumed"
		} else {
			f.cancelled[ref.IntentID] = true
		}
	case "revoke":
		var input struct {
			Secret string `json:"browser_secret"`
		}
		_ = json.Unmarshal(in.Input, &input)
		code = "denied"
		for _, session := range f.sessions {
			if session.delivery.Secret == input.Secret {
				session.revoked = true
				code = "ok"
				break
			}
		}
	case "recover":
		var ref BrowserReference
		_ = json.Unmarshal(in.Input, &ref)
		session, ok := f.sessions[ref.IntentID]
		if !ok {
			code = "denied"
		} else if session.active {
			code = "intent_consumed"
		} else {
			session.revoked = true
			body = map[string]string{"state": "restart_required"}
		}
	default:
		return nil, ErrInvalid
	}
	return json.Marshal(map[string]any{"request_id": in.RequestID, "station_id": in.StationID, "code": code, "body": body})
}

type flowFixture struct {
	pool    *pgxpool.Pool
	service *BrowserFlowService
	peer    *flowCoreFixture
	start   BrowserFlowStart
	ref     BrowserReference
}

func newFlowFixture(t *testing.T, single bool) flowFixture {
	t.Helper()
	pool := testdb.New(t)
	if e := migrations.Apply(t.Context(), pool); e != nil {
		t.Fatal(e)
	}
	if single {
		cfg := pool.Config()
		cfg.MaxConns = 1
		var e error
		pool, e = pgxpool.NewWithConfig(t.Context(), cfg)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(pool.Close)
	}
	peer := &flowCoreFixture{pool: pool, starts: map[string]BrowserBegin{}, sessions: map[string]*flowSessionFixture{}, cancelled: map[string]bool{}, calls: map[string]int{}}
	station := browserTestID()
	client, e := NewBrowserClient(station, peer)
	if e != nil {
		t.Fatal(e)
	}
	service, e := NewBrowserFlowService(pool, station, client)
	if e != nil {
		t.Fatal(e)
	}
	start := BrowserFlowStart{BrowserBegin: browserBeginFixture()}
	var err error
	start.BrowserBinding, start.State, err = NewBrowserFlowSecrets()
	if err != nil {
		t.Fatal(err)
	}
	start.ExpiresAt = start.ExpiresAt.Truncate(time.Microsecond)
	return flowFixture{pool, service, peer, start, BrowserReference{start.IntentID, start.ContextSHA256, start.BrowserBinding}}
}
func (f flowFixture) prepare(t *testing.T) {
	t.Helper()
	if _, e := f.service.Prepare(t.Context(), f.start); e != nil {
		t.Fatal(e)
	}
}
func (f flowFixture) register(t *testing.T) {
	t.Helper()
	f.prepare(t)
	if _, e := f.service.Register(t.Context(), f.ref); e != nil {
		t.Fatal(e)
	}
}
func (f flowFixture) complete(t *testing.T) BrowserDelivery {
	t.Helper()
	out, e := f.service.Complete(t.Context(), f.ref, f.start.State, "fixture-handoff")
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func (f flowFixture) fact(t *testing.T) browserFlowFact {
	t.Helper()
	out, e := f.service.fact(t.Context(), f.pool, f.ref, false)
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func (f flowFixture) calls(op string) int {
	f.peer.mu.Lock()
	defer f.peer.mu.Unlock()
	return f.peer.calls[op]
}

func TestBrowserFlowPersistsOriginalBindingAndRequiresCookiePossession(t *testing.T) {
	f := newFlowFixture(t, false)
	f.prepare(t)
	first := f.fact(t)
	if _, e := f.service.Prepare(t.Context(), f.start); e != nil || f.fact(t).revision != first.revision {
		t.Fatal("prepare not idempotent")
	}
	changed := f.start
	changed.OrganizationID = browserTestID()
	if _, e := f.service.Prepare(t.Context(), changed); e == nil {
		t.Fatal("target rebound")
	}
	if _, e := f.service.Register(t.Context(), f.ref); e != nil {
		t.Fatal(e)
	}
	wrong := f.ref
	wrong.ContextSHA256 = strings.Repeat("b", 64)
	if _, e := f.service.Complete(t.Context(), wrong, f.start.State, "fixture-handoff"); e == nil {
		t.Fatal("context forgery accepted")
	}
	_, state, _ := NewBrowserFlowSecrets()
	if _, e := f.service.Complete(t.Context(), f.ref, state, "fixture-handoff"); e == nil || f.calls("complete") != 0 {
		t.Fatal("state forgery reached Core")
	}
	out := f.complete(t)
	if f.fact(t).status != "cookie_pending" {
		t.Fatal("Set-Cookie readiness became completion")
	}
	if _, e := f.service.Complete(t.Context(), f.ref, f.start.State, "fixture-handoff"); !errors.Is(e, ErrBrowserIntentConsumed) {
		t.Fatal("secret redelivered")
	}
	if _, e := f.service.Confirm(t.Context(), f.ref, out.SessionID); e == nil {
		t.Fatal("session id authenticated browser")
	}
	info, e := f.service.Confirm(t.Context(), f.ref, out.Secret)
	if e != nil || info.Status != "completed" {
		t.Fatal("real secret confirmation failed", e)
	}
	if _, e = f.service.Confirm(t.Context(), f.ref, out.Secret); e != nil || f.calls("resolve") != 2 {
		t.Fatal("confirmation cached identity")
	}
	if _, e = f.service.Cancel(t.Context(), f.ref); !errors.Is(e, ErrBrowserIntentConsumed) {
		t.Fatal("cancel became active logout")
	}
	var raw string
	if e = f.pool.QueryRow(t.Context(), `SELECT to_jsonb(f)::text FROM studio.business_browser_flows f WHERE intent_id=$1`, f.ref.IntentID).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	for _, secret := range []string{f.start.State, f.start.BrowserBinding, out.Secret} {
		if strings.Contains(raw, secret) {
			t.Fatal("raw credential persisted")
		}
	}
	var events int
	if e = f.pool.QueryRow(t.Context(), `SELECT count(*) FROM studio.business_browser_flow_events WHERE intent_id=$1`, f.ref.IntentID).Scan(&events); e != nil || events != 5 {
		t.Fatal("wrong audit count")
	}
}

func TestBrowserFlowConcurrentCallbacksAndCancellation(t *testing.T) {
	f := newFlowFixture(t, false)
	f.register(t)
	f.peer.completeStarted = make(chan struct{})
	f.peer.completeRelease = make(chan struct{})
	done := make(chan error, 1)
	go func() { _, e := f.service.Complete(t.Context(), f.ref, f.start.State, "fixture-handoff"); done <- e }()
	<-f.peer.completeStarted
	if _, e := f.service.Complete(t.Context(), f.ref, f.start.State, "fixture-handoff"); !errors.Is(e, ErrBrowserFlowBusy) {
		t.Fatal("duplicate callback leased")
	}
	if _, e := f.service.Complete(t.Context(), f.ref, f.start.State, "changed-handoff"); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("handoff changed")
	}
	if _, e := f.service.Cancel(t.Context(), f.ref); e != nil {
		t.Fatal(e)
	}
	close(f.peer.completeRelease)
	if e := <-done; e == nil {
		t.Fatal("late success revived cancellation")
	}
	if f.fact(t).status != "cancelled" || f.calls("complete") != 1 {
		t.Fatal("cancellation not durable")
	}
	if _, e := f.service.Cancel(t.Context(), f.ref); e != nil {
		t.Fatal("cleanup not retryable")
	}
}

func TestBrowserFlowRegisterLossRecoversSameIntentWithoutPoolLease(t *testing.T) {
	f := newFlowFixture(t, true)
	f.prepare(t)
	f.peer.loseRegister = true
	if _, e := f.service.Register(t.Context(), f.ref); e == nil || f.fact(t).status != "prepared" {
		t.Fatal("uncertain register became success")
	}
	out, e := f.service.Register(t.Context(), f.ref)
	if e != nil || out.IntentID != f.ref.IntentID || f.calls("begin") != 2 {
		t.Fatal("registration recovery failed", e)
	}
	if len(f.peer.starts) != 1 {
		t.Fatal("new intent replaced original")
	}
	f.complete(t)
}

func TestBrowserFlowExchangeLossRetainsLeaseAndNeverReissuesSecret(t *testing.T) {
	f := newFlowFixture(t, false)
	f.register(t)
	f.peer.loseComplete = true
	if out, e := f.service.Complete(t.Context(), f.ref, f.start.State, "fixture-handoff"); e == nil || out.Secret != "" || f.fact(t).status != "exchanging" {
		t.Fatal("lost response became delivery")
	}
	if _, e := f.service.Complete(t.Context(), f.ref, f.start.State, "fixture-handoff"); !errors.Is(e, ErrBrowserFlowBusy) {
		t.Fatal("uncertain lease ignored")
	}
	if _, e := f.service.Recover(t.Context(), f.ref); !errors.Is(e, ErrBrowserFlowBusy) {
		t.Fatal("in-flight delivery revoked early")
	}
	time.Sleep(4100 * time.Millisecond)
	resumed, e := NewBrowserFlowService(f.pool, f.service.station, f.service.core)
	if e != nil {
		t.Fatal(e)
	}
	if out, e := resumed.Complete(t.Context(), f.ref, f.start.State, "fixture-handoff"); !errors.Is(e, ErrBrowserIntentConsumed) || out.Secret != "" {
		t.Fatal("restart reconstructed secret")
	}
	if f.calls("complete") != 2 || len(f.peer.sessions) != 1 {
		t.Fatal("multiple exchanges/sessions")
	}
}

// An explicitly aged database fixture exercises the real 65s predicate without
// changing production clocks, disabling triggers or waiting out a whole minute.
func (f flowFixture) agedDelivery(t *testing.T, active bool, exchanging bool) BrowserDelivery {
	t.Helper()
	f.start.ExpiresAt = time.Now().Add(3 * time.Minute).UTC().Truncate(time.Microsecond)
	f.peer.starts[f.ref.IntentID] = f.start.BrowserBegin
	secret, _, _ := NewBrowserFlowSecrets()
	delivery := BrowserDelivery{browserTestID(), secret, time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond), "pending_delivery"}
	identity := browserIdentityFixture(f.service.station)
	identity.SessionID = delivery.SessionID
	identity.OrganizationID = f.start.OrganizationID
	identity.ExpiresAt = delivery.ExpiresAt
	f.peer.sessions[f.ref.IntentID] = &flowSessionFixture{delivery: delivery, identity: identity, active: active}
	bh, sh, hh := sha256.Sum256([]byte(f.start.BrowserBinding)), sha256.Sum256([]byte(f.start.State)), sha256.Sum256([]byte("fixture-handoff"))
	status := "cookie_pending"
	var lease, session any
	var leaseEnd, sessionEnd any
	attempt := time.Now().Add(-66 * time.Second).UTC().Truncate(time.Microsecond)
	if exchanging {
		status = "exchanging"
		lease = browserTestID()
		leaseEnd = attempt.Add(4 * time.Second)
	} else {
		session = delivery.SessionID
		sessionEnd = delivery.ExpiresAt
	}
	_, e := f.pool.Exec(t.Context(), `INSERT INTO studio.business_browser_flows(intent_id,station_id,organization_id,provider_ref,context_sha256,
 browser_hash,state_hash,created_at,expires_at,status,revision,request_ref,request_expires_at,handoff_hash,lease_id,lease_expires_at,
 attempted_at,recover_after,session_id,session_expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,clock_timestamp()-interval '80 seconds',$8,$9,4,
 'fixture-aged-request',$8,$10,$11,$12,$13,$14,$15,$16)`, f.ref.IntentID, f.service.station, f.start.OrganizationID, f.start.ProviderRef,
		f.start.ContextSHA256, bh[:], sh[:], f.start.ExpiresAt, status, hh[:], lease, leaseEnd, attempt, attempt.Add(65*time.Second), session, sessionEnd)
	if e != nil {
		t.Fatal("aged fixture insert", e)
	}
	return delivery
}

func TestBrowserFlowConditionalRecoveryAndActiveSessionProtection(t *testing.T) {
	f := newFlowFixture(t, false)
	f.agedDelivery(t, false, false)
	info, e := f.service.Recover(t.Context(), f.ref)
	if e != nil || info.Status != "restart_required" {
		t.Fatal("conditional cleanup failed", e)
	}
	if _, e = f.service.Recover(t.Context(), f.ref); e != nil || f.calls("recover") != 1 {
		t.Fatal("cleanup not idempotent")
	}
	if _, e = f.service.Register(t.Context(), f.ref); e == nil {
		t.Fatal("recovery resurrected original")
	}
	g := newFlowFixture(t, false)
	delivery := g.agedDelivery(t, true, false)
	if _, e = g.service.Recover(t.Context(), g.ref); !errors.Is(e, ErrBrowserIntentConsumed) || g.fact(t).status != "cookie_pending" {
		t.Fatal("active session revoked")
	}
	if _, e = g.service.Confirm(t.Context(), g.ref, delivery.Secret); e != nil {
		t.Fatal("active original cookie not confirmable", e)
	}
}

func TestBrowserFlowRecoveryWindowExcludesNewExchange(t *testing.T) {
	f := newFlowFixture(t, false)
	f.agedDelivery(t, false, true)
	f.peer.recoverStarted = make(chan struct{})
	f.peer.recoverRelease = make(chan struct{})
	done := make(chan error, 1)
	go func() { _, e := f.service.Recover(t.Context(), f.ref); done <- e }()
	<-f.peer.recoverStarted
	if _, e := f.service.Complete(t.Context(), f.ref, f.start.State, "fixture-handoff"); !errors.Is(e, ErrBrowserFlowRecoveryRequired) || f.calls("complete") != 0 {
		t.Fatal("exchange raced recovery")
	}
	close(f.peer.recoverRelease)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

func TestBrowserFlowAuditRollbackAndDatabaseBindingGuards(t *testing.T) {
	f := newFlowFixture(t, false)
	f.register(t)
	_, e := f.pool.Exec(t.Context(), `CREATE FUNCTION studio.fixture_fail_cookie_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.action='cookie_pending' THEN RAISE EXCEPTION 'fixture audit failure'; END IF; RETURN NEW; END $$;
 CREATE TRIGGER fixture_fail_cookie_audit BEFORE INSERT ON studio.business_browser_flow_events FOR EACH ROW EXECUTE FUNCTION studio.fixture_fail_cookie_audit()`)
	if e != nil {
		t.Fatal(e)
	}
	if out, e := f.service.Complete(t.Context(), f.ref, f.start.State, "fixture-handoff"); e == nil || out.Secret != "" || f.fact(t).status != "exchanging" {
		t.Fatal("audit failure delivered a secret")
	}
	for _, sql := range []string{
		`UPDATE studio.business_browser_flows SET organization_id='` + browserTestID() + `',revision=revision+1`,
		`UPDATE studio.business_browser_flows SET expires_at=expires_at+interval '1 second',revision=revision+1`,
		`UPDATE studio.business_browser_flows SET status='registered',lease_id=NULL,lease_expires_at=NULL,revision=revision+1`,
		`DELETE FROM studio.business_browser_flows`, `TRUNCATE studio.business_browser_flows CASCADE`,
		`DELETE FROM studio.business_browser_flow_events`,
	} {
		if _, e = f.pool.Exec(t.Context(), sql); e == nil {
			t.Fatal("database invariant bypassed")
		}
	}
}

func TestBrowserFlowRejectsExpiredAndCrossBrowserTransactions(t *testing.T) {
	f := newFlowFixture(t, false)
	f.prepare(t)
	wrong := f.ref
	wrong.BrowserBinding, _, _ = NewBrowserFlowSecrets()
	if _, e := f.service.Register(t.Context(), wrong); !errors.Is(e, ErrBrowserDenied) || f.calls("begin") != 0 {
		t.Fatal("other browser reached Core")
	}
	for _, sql := range []string{
		`UPDATE studio.business_browser_flows SET status='registered',request_ref='fixture',request_expires_at=expires_at,handoff_hash=decode(repeat('ab',32),'hex'),revision=revision+1`,
		`UPDATE studio.business_browser_flows SET status='registered',request_ref='fixture',request_expires_at=expires_at,session_id='` + browserTestID() + `',session_expires_at=clock_timestamp()+interval '1 hour',revision=revision+1`,
	} {
		if _, e := f.pool.Exec(t.Context(), sql); e == nil {
			t.Fatal("database accepted evidence before its proper transition")
		}
	}
	g := newFlowFixture(t, false)
	bh, sh := sha256.Sum256([]byte(g.start.BrowserBinding)), sha256.Sum256([]byte(g.start.State))
	_, e := g.pool.Exec(t.Context(), `INSERT INTO studio.business_browser_flows(intent_id,station_id,organization_id,provider_ref,context_sha256,browser_hash,state_hash,created_at,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,clock_timestamp()-interval '5 minutes',clock_timestamp()-interval '1 minute')`, g.ref.IntentID, g.service.station, g.start.OrganizationID, g.start.ProviderRef, g.start.ContextSHA256, bh[:], sh[:])
	if e != nil {
		t.Fatal(e)
	}
	if _, e = g.service.Register(t.Context(), g.ref); !errors.Is(e, ErrBrowserDenied) || g.calls("begin") != 0 {
		t.Fatal("expired flow reached Core")
	}
	info, e := g.service.Cancel(t.Context(), g.ref)
	if e != nil || info.Status != "expired" {
		t.Fatal("expired cancellation not durable", e)
	}
	if _, e = g.pool.Exec(t.Context(), `UPDATE studio.business_browser_flows SET status='prepared',revision=revision+1`); e == nil {
		t.Fatal("terminal flow revived")
	}
}
