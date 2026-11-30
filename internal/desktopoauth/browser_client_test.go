package desktopoauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type browserCallerFixture struct {
	calls     int
	operation string
	body      any
	code      string
	err       error
	mutate    func([]byte) []byte
	lastInput json.RawMessage
}

func (*browserCallerFixture) Receiver() string { return "core" }
func (f *browserCallerFixture) Call(ctx context.Context, path string, value any) ([]byte, error) {
	f.calls++
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 2*time.Second {
		return nil, errors.New("missing deadline")
	}
	if path != browserServicePrefix+f.operation {
		return nil, errors.New("unexpected operation")
	}
	if f.err != nil {
		return nil, f.err
	}
	b, _ := json.Marshal(value)
	var in struct {
		RequestID string          `json:"request_id"`
		StationID string          `json:"station_id"`
		Input     json.RawMessage `json:"input"`
	}
	if json.Unmarshal(b, &in) != nil || !browserID(in.RequestID) {
		return nil, errors.New("invalid envelope")
	}
	f.lastInput = in.Input
	code := f.code
	if code == "" {
		code = "ok"
	}
	out, _ := json.Marshal(map[string]any{"request_id": in.RequestID, "station_id": in.StationID, "code": code, "body": f.body})
	if f.mutate != nil {
		out = f.mutate(out)
	}
	return out, nil
}
func browserTestID() string { return uuid.Must(uuid.NewV7()).String() }
func browserTestSecret() string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{37}, 32))
}
func browserBeginFixture() BrowserBegin {
	return BrowserBegin{browserTestID(), "fixture-provider", browserTestID(), strings.Repeat("a", 64), browserTestSecret(), time.Now().Add(4 * time.Minute).UTC()}
}
func browserIdentityFixture(station string) browserIdentityReply {
	return browserIdentityReply{browserTestID(), station, browserTestID(), browserTestID(), browserTestID(), 1, 0, "business_browser", time.Now().Add(time.Hour).UTC(), "Fixture member", "Fixture org"}
}

func TestBusinessBrowserEvidenceIdentityUsesFreshOriginalSecret(t *testing.T) {
	station := browserTestID()
	identity := browserIdentityFixture(station)
	f := &browserCallerFixture{operation: "resolve", body: identity}
	c, e := NewBrowserClient(station, f)
	if e != nil {
		t.Fatal(e)
	}
	p, e := c.ResolveEvidenceBrowser(t.Context(), browserTestSecret())
	if e != nil || p.SessionID != identity.SessionID || p.MappingID != identity.MappingID || p.MappingEpoch != identity.MappingEpoch || p.UserRevocationVersion != identity.UserRevocationVersion || p.ExpiresAt != identity.ExpiresAt || p.Kind != "business_browser" {
		t.Fatal("full live binding lost", e)
	}
	var forwarded struct {
		Secret string `json:"browser_secret"`
	}
	if json.Unmarshal(f.lastInput, &forwarded) != nil || forwarded.Secret != browserTestSecret() {
		t.Fatal("original secret replaced")
	}
	f.code = "denied"
	f.body = struct{}{}
	if p, e = c.ResolveEvidenceBrowser(t.Context(), browserTestSecret()); !errors.Is(e, ErrBrowserDenied) || p.Kind != "" || f.calls != 2 {
		t.Fatal("evidence identity cached", e)
	}
	before := f.calls
	if _, e = c.ResolveEvidenceBrowser(t.Context(), browserTestID()); e == nil || f.calls != before {
		t.Fatal("session ID used as secret")
	}
}

func TestBusinessBrowserClientSixOperationsAndNoIdentityCache(t *testing.T) {
	station := browserTestID()
	f := &browserCallerFixture{}
	c, e := NewBrowserClient(station, f)
	if e != nil {
		t.Fatal(e)
	}
	begin := browserBeginFixture()
	ref := BrowserReference{begin.IntentID, begin.ContextSHA256, begin.BrowserBinding}
	f.operation = "begin"
	f.body = BrowserIntent{begin.IntentID, begin.ProviderRef, "fixture-request", begin.ExpiresAt}
	if _, e = c.Begin(t.Context(), begin); e != nil {
		t.Fatal(e)
	}
	var forwarded BrowserBegin
	if json.Unmarshal(f.lastInput, &forwarded) != nil || forwarded != begin {
		t.Fatal("original intent changed")
	}
	f.operation = "complete"
	f.body = BrowserDelivery{browserTestID(), browserTestSecret(), time.Now().Add(time.Hour).UTC(), "pending_delivery"}
	if _, e = c.Complete(t.Context(), BrowserComplete{ref, "fixture-handoff"}); e != nil {
		t.Fatal(e)
	}
	identity := browserIdentityFixture(station)
	f.operation = "resolve"
	f.body = identity
	p, e := c.ResolveBrowser(t.Context(), browserTestSecret())
	if e != nil || p.SubjectID != identity.SubjectID || p.OrganizationID != identity.OrganizationID || p.Kind != "business_browser" {
		t.Fatal("identity mapping failed")
	}
	f.code = "denied"
	f.body = struct{}{}
	if _, e = c.ResolveBrowser(t.Context(), browserTestSecret()); !errors.Is(e, ErrBrowserDenied) {
		t.Fatal("cached identity accepted")
	}
	f.code = ""
	f.operation = "revoke"
	if e = c.Revoke(t.Context(), browserTestSecret()); e != nil {
		t.Fatal(e)
	}
	f.operation = "cancel"
	if e = c.Cancel(t.Context(), ref); e != nil {
		t.Fatal(e)
	}
	f.operation = "recover"
	f.body = map[string]string{"state": "restart_required"}
	if e = c.Recover(t.Context(), ref); e != nil {
		t.Fatal(e)
	}
	if f.calls != 7 {
		t.Fatal("unexpected automatic call", f.calls)
	}
}

func TestBusinessBrowserClientRejectsClosedReplyAndIdentityForgery(t *testing.T) {
	station := browserTestID()
	for _, mutate := range []func([]byte) []byte{
		func(b []byte) []byte { return bytes.Replace(b, []byte(station), []byte(browserTestID()), 1) },
		func(b []byte) []byte {
			var x map[string]any
			_ = json.Unmarshal(b, &x)
			x["request_id"] = browserTestID()
			o, _ := json.Marshal(x)
			return o
		},
		func(b []byte) []byte { return append(b, []byte(` {}`)...) },
		func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"code":"ok"`), []byte(`"code":"ok","code":"ok"`), 1)
		},
		func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"body":`), []byte(`"unexpected":true,"body":`), 1)
		},
		func([]byte) []byte { return []byte(`null`) },
	} {
		f := &browserCallerFixture{operation: "resolve", body: browserIdentityFixture(station), mutate: mutate}
		c, _ := NewBrowserClient(station, f)
		p, e := c.ResolveBrowser(t.Context(), browserTestSecret())
		if e == nil || p.Kind != "" || f.calls != 1 {
			t.Fatal("invalid reply accepted or retried")
		}
	}
	for _, mutate := range []func(*browserIdentityReply){
		func(p *browserIdentityReply) { p.Kind = "admin" }, func(p *browserIdentityReply) { p.Kind = "business_mcp" },
		func(p *browserIdentityReply) { p.StationID = browserTestID() }, func(p *browserIdentityReply) { p.SessionID = "not-id" },
		func(p *browserIdentityReply) { p.MappingEpoch = 0 }, func(p *browserIdentityReply) { p.UserRevocationVersion = -1 },
		func(p *browserIdentityReply) { p.SubjectLabel = "member\n" }, func(p *browserIdentityReply) { p.OrganizationLabel = "" },
		func(p *browserIdentityReply) { p.ExpiresAt = time.Now().Add(-time.Second) }, func(p *browserIdentityReply) { p.ExpiresAt = time.Now().Add(9 * time.Hour) },
	} {
		p := browserIdentityFixture(station)
		mutate(&p)
		f := &browserCallerFixture{operation: "resolve", body: p}
		c, _ := NewBrowserClient(station, f)
		if out, e := c.ResolveBrowser(t.Context(), browserTestSecret()); e == nil || out.Kind != "" {
			t.Fatal("identity forgery accepted")
		}
	}
}

func TestBusinessBrowserClientNoRetryOrSecretRecovery(t *testing.T) {
	f := &browserCallerFixture{operation: "complete", err: context.DeadlineExceeded}
	c, _ := NewBrowserClient(browserTestID(), f)
	b := browserBeginFixture()
	ref := BrowserReference{b.IntentID, b.ContextSHA256, b.BrowserBinding}
	if out, e := c.Complete(t.Context(), BrowserComplete{ref, "fixture-handoff"}); e == nil || out.Secret != "" || f.calls != 1 {
		t.Fatal("uncertain exchange retried")
	}
	f.err = nil
	f.code = "intent_consumed"
	f.body = struct{}{}
	if out, e := c.Complete(t.Context(), BrowserComplete{ref, "fixture-handoff"}); !errors.Is(e, ErrBrowserIntentConsumed) || out.Secret != "" {
		t.Fatal("consumed delivery accepted")
	}
	f.body = map[string]string{"secret": browserTestSecret()}
	if _, e := c.Complete(t.Context(), BrowserComplete{ref, "fixture-handoff"}); !errors.Is(e, ErrUnavailable) {
		t.Fatal("error partial body accepted")
	}
	f.code = ""
	f.operation = "recover"
	f.body = map[string]string{"state": "active"}
	if e := c.Recover(t.Context(), ref); e == nil {
		t.Fatal("active recovery accepted")
	}
	f.operation = "complete"
	f.body = BrowserDelivery{browserTestID(), browserTestSecret(), time.Now().Add(time.Hour), "active"}
	if _, e := c.Complete(t.Context(), BrowserComplete{ref, "fixture-handoff"}); e == nil {
		t.Fatal("unexpected activated delivery accepted")
	}
	f.operation = "begin"
	f.body = BrowserIntent{browserTestID(), b.ProviderRef, "fixture-request", b.ExpiresAt}
	if _, e := c.Begin(t.Context(), b); e == nil {
		t.Fatal("cross-intent registration accepted")
	}
	f.body = BrowserIntent{b.IntentID, b.ProviderRef, "https://untrusted.example.invalid/path", b.ExpiresAt.Add(time.Minute)}
	if _, e := c.Begin(t.Context(), b); e == nil {
		t.Fatal("extended intent accepted")
	}
	before := f.calls
	if _, e := c.ResolveBrowser(t.Context(), browserTestID()); e == nil {
		t.Fatal("session id became credential")
	}
	if f.calls != before {
		t.Fatal("invalid identity reached service")
	}
}
