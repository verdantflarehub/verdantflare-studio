package desktopoauth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Real Studio persistence/coordinator; Core is an explicit protocol fixture.
// It queries the SAME one-connection pool to detect external I/O under a lease.
type oauthCoreFixture struct {
	mu               sync.Mutex
	pool             *pgxpool.Pool
	authorizations   map[string]NativeAuthorization
	calls            map[string]int
	loseDecision     bool
	shortModel       bool
	started, release chan struct{}
}

func (*oauthCoreFixture) Receiver() string { return "core" }
func (f *oauthCoreFixture) Call(ctx context.Context, path string, input any) ([]byte, error) {
	var one int
	if e := f.pool.QueryRow(ctx, `SELECT 1`).Scan(&one); e != nil {
		return nil, e
	}
	raw, _ := json.Marshal(input)
	var in map[string]string
	if json.Unmarshal(raw, &in) != nil {
		return nil, ErrInvalid
	}
	op := strings.TrimPrefix(path, "/internal/identity/desktop-oauth/v1/")
	f.mu.Lock()
	f.calls[op]++
	started, release := f.started, f.release
	f.mu.Unlock()
	if op == "authorize" && started != nil {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if op == "authorize" {
		a, e := parseNativeAuthorization("https://studio.example.invalid", in["query"])
		if e != nil {
			return nil, e
		}
		f.authorizations[in["request_id"]] = a
		model := oauthModelFixture(in["request_id"])
		if f.shortModel {
			model.ExpiresAt = time.Now().UTC().Add(750 * time.Millisecond)
		}
		return envelope(200, model, nil), nil
	}
	if op == "decision" {
		if f.loseDecision {
			return nil, context.DeadlineExceeded
		}
		a, ok := f.authorizations[in["authorization_request_id"]]
		if !ok || in["csrf_proof"] != browserTestSecret() {
			return envelope(403, protocolError{"access_denied", "request not accepted"}, nil), nil
		}
		q := url.Values{"state": {a.State}}
		if in["decision"] == "allow" {
			q.Set("code", browserTestSecret())
		} else {
			q.Set("error", "access_denied")
		}
		location := a.RedirectURI + "?" + q.Encode()
		return envelope(302, nil, &location), nil
	}
	return nil, ErrInvalid
}

type oauthFixture struct {
	flowFixture
	core     *oauthCoreFixture
	service  *OAuthBrowserService
	ref      OAuthBrowserReference
	query    string
	protocol NativeAuthorization
	business string
}

func newOAuthFixture(t *testing.T, single bool) *oauthFixture {
	t.Helper()
	f := newFlowFixture(t, single)
	core := &oauthCoreFixture{pool: f.pool, calls: map[string]int{}, authorizations: map[string]NativeAuthorization{}}
	client, e := NewOAuthBrowserClient(f.service.station, "https://studio.example.invalid", core)
	if e != nil {
		t.Fatal(e)
	}
	s, e := NewOAuthBrowserService(f.pool, client)
	if e != nil {
		t.Fatal(e)
	}
	query := oauthQueryFixture()
	binding, business, _ := NewBrowserFlowSecrets()
	request, e := s.Save(t.Context(), query, binding)
	if e != nil {
		t.Fatal(e)
	}
	a, _ := parseNativeAuthorization(client.origin, query)
	return &oauthFixture{f, core, s, OAuthBrowserReference{request.RequestID, binding}, query, a, business}
}

func (f *oauthFixture) model(t *testing.T) OAuthConfirmation {
	t.Helper()
	m, e := f.service.Confirmation(t.Context(), f.ref, f.business, strings.Repeat("a", 64))
	if e != nil {
		t.Fatal(e)
	}
	return m
}
func (f *oauthFixture) decide(t *testing.T, m OAuthConfirmation) (string, error) {
	t.Helper()
	return f.service.Decide(t.Context(), f.ref, f.protocol.ConnectionID, m.RequestID, f.business, "allow", m.CSRFProof, strings.Repeat("a", 64))
}

func TestOAuthBrowserStorePersistsDigestsAndInvalidatesPreviousModel(t *testing.T) {
	f := newOAuthFixture(t, true)
	if len(f.core.calls) != 0 {
		t.Fatal("anonymous request called Core")
	}
	var original, state string
	var binding []byte
	if e := f.pool.QueryRow(t.Context(), `SELECT original_query,original_state,browser_hash FROM studio.oauth_browser_requests WHERE request_id=$1`, f.ref.RequestID).Scan(&original, &state, &binding); e != nil || original != f.query || state != f.protocol.State {
		t.Fatal("original request changed", e)
	}
	h := sha256.Sum256([]byte(f.ref.Binding))
	if string(binding) != string(h[:]) {
		t.Fatal("browser secret persisted")
	}
	m := f.model(t)
	newModel := f.model(t)
	if newModel.RequestID == m.RequestID {
		t.Fatal("old Core model reused")
	}
	if _, e := f.decide(t, m); !errors.Is(e, ErrBrowserDenied) || f.core.calls["decision"] != 0 {
		t.Fatal("old model reached Core")
	}
	if _, e := f.decide(t, newModel); e != nil {
		t.Fatal(e)
	}
	if _, e := f.decide(t, newModel); !errors.Is(e, ErrBrowserDenied) || f.core.calls["decision"] != 1 {
		t.Fatal("completed callback replayed")
	}
	var text string
	if e := f.pool.QueryRow(t.Context(), `SELECT row_to_json(r)::text FROM studio.oauth_browser_requests r WHERE request_id=$1`, f.ref.RequestID).Scan(&text); e != nil || strings.Contains(text, f.business) || strings.Contains(text, f.ref.Binding) || strings.Contains(text, newModel.CSRFProof) {
		t.Fatal("credential or Core CSRF persisted", e)
	}
}

func TestOAuthBrowserStoreRejectsCrossBrowserIdentityConnectionAndStation(t *testing.T) {
	f := newOAuthFixture(t, false)
	m := f.model(t)
	wrongBinding, wrongBusiness, _ := NewBrowserFlowSecrets()
	refs := []OAuthBrowserReference{{f.ref.RequestID, wrongBinding}, {browserTestID(), f.ref.Binding}}
	for _, ref := range refs {
		if _, e := f.service.Confirmation(t.Context(), ref, f.business, strings.Repeat("a", 64)); !errors.Is(e, ErrBrowserDenied) {
			t.Fatal("foreign original browser accepted")
		}
	}
	if _, e := f.service.Confirmation(t.Context(), f.ref, wrongBusiness, strings.Repeat("a", 64)); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("model changed identity")
	}
	if _, e := f.service.Decide(t.Context(), f.ref, browserTestID(), m.RequestID, f.business, "allow", m.CSRFProof, strings.Repeat("a", 64)); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("different connection accepted")
	}
	client, _ := NewOAuthBrowserClient(browserTestID(), "https://studio.example.invalid", f.core)
	other, _ := NewOAuthBrowserService(f.pool, client)
	if _, e := other.Confirmation(t.Context(), f.ref, f.business, strings.Repeat("a", 64)); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("cross Station request accepted")
	}
	if f.core.calls["authorize"] != 1 || f.core.calls["decision"] != 0 {
		t.Fatal("rejected request reached Core")
	}
}

func TestOAuthBrowserStoreConcurrentModelAndSingleDecisionWithSmallPool(t *testing.T) {
	f := newOAuthFixture(t, true)
	f.core.started, f.core.release = make(chan struct{}), make(chan struct{})
	type result struct {
		model OAuthConfirmation
		err   error
	}
	done := make(chan result, 1)
	go func() {
		m, e := f.service.Confirmation(t.Context(), f.ref, f.business, strings.Repeat("a", 64))
		done <- result{m, e}
	}()
	<-f.core.started
	if _, e := f.service.Confirmation(t.Context(), f.ref, f.business, strings.Repeat("a", 64)); !errors.Is(e, ErrBrowserFlowBusy) {
		t.Fatal("concurrent model lease not enforced")
	}
	close(f.core.release)
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	results := make(chan error, 8)
	for range 8 {
		go func() { _, e := f.decide(t, r.model); results <- e }()
	}
	wins := 0
	for range 8 {
		e := <-results
		if e == nil {
			wins++
		} else if !errors.Is(e, ErrBrowserDenied) {
			t.Fatal(e)
		}
	}
	if wins != 1 || f.core.calls["authorize"] != 1 || f.core.calls["decision"] != 1 {
		t.Fatal("decision not single-use", wins)
	}
}

func TestOAuthBrowserStoreLostDecisionNeverRetriesOrRestoresCode(t *testing.T) {
	f := newOAuthFixture(t, true)
	m := f.model(t)
	f.core.loseDecision = true
	if location, e := f.decide(t, m); !errors.Is(e, ErrOAuthRestartRequired) || location != "" {
		t.Fatal("unknown result not retained")
	}
	if _, e := f.decide(t, m); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("lost decision retried")
	}
	if _, e := f.service.Confirmation(t.Context(), f.ref, f.business, strings.Repeat("a", 64)); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("new model restored unknown result")
	}
	if f.core.calls["decision"] != 1 || f.core.calls["authorize"] != 1 {
		t.Fatal("unknown operation repeated")
	}
}

func oauthFailAudit(t *testing.T, f *oauthFixture, action string) {
	t.Helper()
	if _, e := f.pool.Exec(t.Context(), `CREATE FUNCTION studio.fail_oauth_audit() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN IF NEW.action='`+action+`' THEN RAISE EXCEPTION 'fixture audit failure';END IF;RETURN NEW;END;$$;
 CREATE TRIGGER fail_oauth_audit BEFORE INSERT ON studio.oauth_browser_request_events FOR EACH ROW EXECUTE FUNCTION studio.fail_oauth_audit()`); e != nil {
		t.Fatal(e)
	}
}

func TestOAuthBrowserStoreAuditFailureRollsBackBeforeAndAfterCore(t *testing.T) {
	for _, action := range []string{"pending", "fetching", "model", "deciding", "decided"} {
		t.Run(action, func(t *testing.T) {
			f := newOAuthFixture(t, true)
			var m OAuthConfirmation
			if action == "deciding" || action == "decided" {
				m = f.model(t)
			}
			oauthFailAudit(t, f, action)
			switch action {
			case "pending":
				if _, e := f.service.Save(t.Context(), f.query, f.ref.Binding); e == nil {
					t.Fatal("request committed without audit")
				}
				var n int
				_ = f.pool.QueryRow(t.Context(), `SELECT count(*)FROM studio.oauth_browser_requests`).Scan(&n)
				if n != 1 {
					t.Fatal("partial request retained")
				}
			case "fetching", "model":
				if _, e := f.service.Confirmation(t.Context(), f.ref, f.business, strings.Repeat("a", 64)); e == nil {
					t.Fatal("model returned without audit")
				}
				want := 0
				if action == "model" {
					want = 1
				}
				if f.core.calls["authorize"] != want {
					t.Fatal("Core call crossed failed claim")
				}
			case "deciding", "decided":
				if location, e := f.decide(t, m); e == nil || location != "" {
					t.Fatal("callback returned without audit")
				}
				want := 0
				if action == "decided" {
					want = 1
				}
				if f.core.calls["decision"] != want {
					t.Fatal("Core call crossed failed claim")
				}
				if action == "decided" {
					if _, e := f.decide(t, m); !errors.Is(e, ErrBrowserDenied) || f.core.calls["decision"] != 1 {
						t.Fatal("final audit failure replayed code")
					}
				}
			}
		})
	}
}

func TestOAuthBrowserStoreDatabaseGuardsAndExpiredLeaseRecovery(t *testing.T) {
	f := newOAuthFixture(t, true)
	for _, sql := range []string{
		`UPDATE studio.oauth_browser_requests SET original_state='forged',revision=revision+1 WHERE request_id=$1`,
		`UPDATE studio.oauth_browser_requests SET expires_at=expires_at+interval '1 second',revision=revision+1 WHERE request_id=$1`,
		`UPDATE studio.oauth_browser_requests SET connection_id='019aabb0-0000-7000-8000-000000000009',revision=revision+1 WHERE request_id=$1`,
		`DELETE FROM studio.oauth_browser_requests WHERE request_id=$1`,
	} {
		if _, e := f.pool.Exec(t.Context(), sql, f.ref.RequestID); e == nil {
			t.Fatal("immutable request changed")
		}
	}
	if _, e := f.pool.Exec(t.Context(), `TRUNCATE studio.oauth_browser_requests CASCADE`); e == nil {
		t.Fatal("request evidence truncated")
	}
	_, first, e := f.service.claimModel(t.Context(), f.ref, f.business)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = f.service.claimModel(t.Context(), f.ref, f.business); !errors.Is(e, ErrBrowserFlowBusy) {
		t.Fatal("live lease replaced")
	}
	if _, e = f.pool.Exec(t.Context(), `SELECT pg_sleep(4.05)`); e != nil {
		t.Fatal(e)
	}
	m := f.model(t)
	var status string
	if e = f.pool.QueryRow(t.Context(), `SELECT status FROM studio.oauth_browser_requests WHERE request_id=$1`, f.ref.RequestID).Scan(&status); e != nil || status != "model" || m.RequestID == first {
		t.Fatal("expired model lease did not recover", e)
	}
	if _, e = f.pool.Exec(t.Context(), `UPDATE studio.oauth_browser_requests SET business_hash=decode(repeat('cc',32),'hex'),revision=revision+1 WHERE request_id=$1`, f.ref.RequestID); e == nil {
		t.Fatal("bound business identity changed")
	}
}

func TestOAuthBrowserStoreExpiredRequestAndModelRejectBeforeCore(t *testing.T) {
	f := newOAuthFixture(t, true)
	// An explicitly short-lived database fixture preserves the production
	// five-minute upper bound without weakening a guard or waiting five minutes.
	id := browserTestID()
	if _, e := f.pool.Exec(t.Context(), `INSERT INTO studio.oauth_browser_requests(request_id,station_id,connection_id,original_query,redirect_uri,original_state,browser_hash,created_at,expires_at)
 SELECT $2,station_id,connection_id,original_query,redirect_uri,original_state,browser_hash,clock_timestamp()-interval '4 minutes',clock_timestamp()+interval '500 milliseconds'
 FROM studio.oauth_browser_requests WHERE request_id=$1`, f.ref.RequestID, id); e != nil {
		t.Fatal(e)
	}
	f.core.shortModel = true
	m := f.model(t)
	if _, e := f.pool.Exec(t.Context(), `SELECT pg_sleep(0.85)`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.service.Confirmation(t.Context(), OAuthBrowserReference{id, f.ref.Binding}, f.business, strings.Repeat("a", 64)); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("expired original request accepted")
	}
	if _, e := f.decide(t, m); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("expired confirmation accepted")
	}
	if f.core.calls["authorize"] != 1 || f.core.calls["decision"] != 0 {
		t.Fatal("expired request reached Core")
	}
}
