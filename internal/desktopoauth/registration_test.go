package desktopoauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

const testStation = "019aabb0-0000-7000-8000-000000000001"
const metadata = `{"client_name":"WorkBuddy","redirect_uris":["http://127.0.0.1:32123/oauth/callback"],"grant_types":["authorization_code","refresh_token"],"response_types":["code"],"token_endpoint_auth_method":"none"}`

func fixtureSources(t *testing.T) *SourceKeys {
	t.Helper()
	s, e := NewSourceKeys(testStation, func() ([]byte, error) { return bytes.Repeat([]byte{11}, 32), nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	return s
}

type coreFixture struct {
	receiver string
	call     func(context.Context, string, any) ([]byte, error)
}

func (f coreFixture) Receiver() string { return f.receiver }
func (f coreFixture) Call(ctx context.Context, route string, in any) ([]byte, error) {
	return f.call(ctx, route, in)
}

func envelope(status int, body any, redirect any) []byte {
	raw, _ := json.Marshal(map[string]any{"status": status, "body": body, "redirect_uri": redirect})
	return raw
}
func success() []byte {
	return envelope(201, registeredClient{Name: "WorkBuddy", RedirectURIs: []string{"http://127.0.0.1:32123/oauth/callback"}, GrantTypes: []string{"authorization_code"}, ResponseTypes: []string{"code"}, AuthMethod: "none", Scope: "vf:mcp", ClientID: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{31}, 32)), IssuedAt: time.Now().Unix()}, nil)
}
func request(body string) *http.Request {
	r := httptest.NewRequest("POST", RegistrationPath, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.9:44221"
	r.Header.Set("Content-Type", "application/json")
	return r
}
func handler(t *testing.T, call func(context.Context, string, any) ([]byte, error)) *RegistrationHandler {
	t.Helper()
	h, e := NewRegistrationHandler(testStation, coreFixture{"core", call}, fixtureSources(t))
	if e != nil {
		t.Fatal(e)
	}
	return h
}

func TestRegistrationProxyPreservesAnonymousMetadataAndRejectsPrivilege(t *testing.T) {
	calls := 0
	h := handler(t, func(ctx context.Context, route string, body any) ([]byte, error) {
		calls++
		in := body.(registerRequest)
		if route != internalRegistrationPath || in.StationID != testStation || len(in.SourceRateKey) != 64 || string(in.Metadata) != metadata {
			t.Fatal("metadata or controlled envelope changed")
		}
		if id, e := uuid.Parse(in.RequestID); e != nil || id.Version() != 7 {
			t.Fatal("request id not server generated")
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 2*time.Second {
			t.Fatal("unbounded call")
		}
		return success(), nil
	})
	r := request(metadata)
	r.Header.Set("Authorization", "Bearer must-not-forward")
	r.Header.Set("Cookie", "admin=must-not-forward")
	r.Header.Set("X-User-Id", "must-not-forward")
	r.Header.Set("X-Forwarded-For", "203.0.113.99")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 201 || calls != 1 || strings.Contains(w.Body.String(), "must-not-forward") || strings.Contains(w.Body.String(), "refresh_token") || strings.Contains(w.Body.String(), "redirect_uri\"") {
		t.Fatalf("unexpected response %d", w.Code)
	}
	for _, key := range []string{"Cache-Control", "Referrer-Policy", "X-Content-Type-Options"} {
		if w.Header().Get(key) == "" {
			t.Fatal("missing security header")
		}
	}
	// Public fields cannot override the controlled service envelope. Core owns
	// metadata validation; the proxy does not turn a user claim into a header.
	claimed := `{"source_rate_key":"client-claim","station_id":"foreign","user_id":"administrator"}`
	h = handler(t, func(_ context.Context, _ string, body any) ([]byte, error) {
		in := body.(registerRequest)
		if in.StationID != testStation || in.SourceRateKey == "client-claim" || string(in.Metadata) != claimed {
			t.Fatal("public identity escaped metadata")
		}
		return envelope(400, protocolError{"invalid_request", "must-not-echo"}, nil), nil
	})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, request(claimed))
	if w.Code != 400 || strings.Contains(w.Body.String(), "must-not-echo") {
		t.Fatal("unsafe failure")
	}
}

func TestRegistrationProxyPreservesLoopbackFallbackAndQuota(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{{400, "invalid_redirect_uri"}, {429, "temporarily_unavailable"}, {503, "temporarily_unavailable"}} {
		t.Run(tc.code+strconv.Itoa(tc.status), func(t *testing.T) {
			h := handler(t, func(context.Context, string, any) ([]byte, error) {
				return envelope(tc.status, protocolError{tc.code, "arbitrary secret"}, nil), nil
			})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, request(metadata))
			if w.Code != tc.status || strings.Contains(w.Body.String(), "arbitrary secret") {
				t.Fatal("protocol mapping changed")
			}
			if tc.status == 400 && !strings.Contains(w.Body.String(), "127.0.0.1 loopback") {
				t.Fatal("native fallback lost")
			}
			if tc.status == 429 && w.Header().Get("Retry-After") != "60" {
				t.Fatal("missing retry bound")
			}
		})
	}
	for _, e := range []error{serviceidentity.ErrRateLimited, serviceidentity.ErrDenied, errors.New("secret configuration path")} {
		h := handler(t, func(context.Context, string, any) ([]byte, error) { return nil, e })
		w := httptest.NewRecorder()
		h.ServeHTTP(w, request(metadata))
		expected := 503
		if errors.Is(e, serviceidentity.ErrRateLimited) {
			expected = 429
		}
		if w.Code != expected || strings.Contains(w.Body.String(), e.Error()) {
			t.Fatal("service failure not closed")
		}
	}
}

func TestMalformedRegistrationConsumesSameSourceQuota(t *testing.T) {
	var firstKey string
	calls := 0
	h := handler(t, func(_ context.Context, _ string, body any) ([]byte, error) {
		in := body.(registerRequest)
		calls++
		if string(in.Metadata) != invalidMetadata {
			t.Fatal("invalid transport did not become bounded marker")
		}
		if firstKey == "" {
			firstKey = in.SourceRateKey
		}
		if in.SourceRateKey != firstKey {
			t.Fatal("source quota changed")
		}
		if calls > 5 {
			return envelope(429, protocolError{"temporarily_unavailable", "rate limit"}, nil), nil
		}
		return envelope(400, protocolError{"invalid_request", "invalid"}, nil), nil
	})
	for i, raw := range []string{`{`, `{"x":1,"x":2}`, `null`, `{"redirect_uris":[null]}`, strings.Repeat("x", maxBody+1), metadata, metadata} {
		r := request(raw)
		if i == 5 {
			r.Header.Add("Content-Type", "application/json")
		}
		if i == 6 {
			r.Header.Set("Content-Encoding", "gzip")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		expected := 400
		if i >= 5 {
			expected = 429
		}
		if w.Code != expected {
			t.Fatalf("case %d: got %d", i, w.Code)
		}
	}
	if calls != 7 {
		t.Fatal("invalid input bypassed shared limiter")
	}
}

func TestRegistrationProxyRejectsUntrustedResponsesAndUnexpectedRoutes(t *testing.T) {
	good := success()
	variants := [][]byte{
		[]byte(`{"status":201,"status":201,"body":{},"redirect_uri":null}`),
		envelope(302, map[string]any{}, "https://attacker.example"),
		envelope(400, map[string]any{"error": "invalid_request", "error_description": "x", "access_token": "secret"}, nil),
		bytes.Replace(good, []byte(`"redirect_uri":null`), []byte(`"redirect_uri":"http://127.0.0.1:32123/oauth/callback"`), 1),
		bytes.Replace(good, []byte(`"vf:mcp"`), []byte(`"admin"`), 1),
		bytes.Replace(good, []byte(`"client_id":`), []byte(`"client_secret":"secret","client_id":`), 1),
		bytes.Replace(good, []byte(`127.0.0.1`), []byte(`localhost`), 1),
		append(append([]byte{}, good...), []byte("{}")...),
	}
	for i, raw := range variants {
		h := handler(t, func(context.Context, string, any) ([]byte, error) { return raw, nil })
		w := httptest.NewRecorder()
		h.ServeHTTP(w, request(metadata))
		if w.Code != 503 || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("unsafe response %d", i)
		}
	}
	calls := 0
	h := handler(t, func(context.Context, string, any) ([]byte, error) { calls++; return success(), nil })
	for _, path := range []string{"/identity/desktop/oauth/token", RegistrationPath + "/"} {
		r := request(metadata)
		r.URL.Path = path
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Fatal("unexpected route mounted")
		}
	}
	r := request(metadata)
	r.Method = "GET"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 405 || calls != 0 {
		t.Fatal("wrong method reached Core")
	}
	if _, e := NewRegistrationHandler(testStation, coreFixture{receiver: "studio"}, fixtureSources(t)); e == nil {
		t.Fatal("wrong direction accepted")
	}
}

func TestRegistrationProxyEnvelopeLimitAndSourceFailure(t *testing.T) {
	calls := 0
	h := handler(t, func(_ context.Context, _ string, body any) ([]byte, error) {
		calls++
		in := body.(registerRequest)
		if string(in.Metadata) != invalidMetadata {
			t.Fatal("envelope overflow reached transport")
		}
		return envelope(400, protocolError{"invalid_request", "invalid"}, nil), nil
	})
	// The public value fits 16 KiB, but its authenticated envelope does not.
	large := `{"x":"` + strings.Repeat("a", maxBody-20) + `"}`
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request(large))
	if w.Code != 400 || calls != 1 {
		t.Fatal("bounded marker not sent")
	}
	r := request(metadata)
	r.URL.RawQuery = "source_rate_key=claim"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 || calls != 2 {
		t.Fatal("query input bypassed quota")
	}
	r = request(metadata)
	r.RemoteAddr = "invalid"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 503 || calls != 2 {
		t.Fatal("unknown source reached Core")
	}
}

func TestFileSaltRequiresControlledBoundedCurrentSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source-salt")
	load := FileSalt(path)
	if _, e := load(); !errors.Is(e, ErrUnavailable) {
		t.Fatal("missing source did not close")
	}
	for _, size := range []int{0, 31, 32, 64, 65, 4096} {
		if e := os.WriteFile(path, bytes.Repeat([]byte{byte(size)}, size), 0600); e != nil {
			t.Fatal(e)
		}
		value, e := load()
		if size >= 32 && size <= 64 {
			if e != nil || len(value) != size {
				t.Fatal("current salt not reread")
			}
		} else if !errors.Is(e, ErrUnavailable) {
			t.Fatal("unbounded salt accepted")
		}
	}
	for _, load := range []SaltSource{FileSalt("relative-file"), FileSalt(filepath.Dir(path))} {
		if _, e := load(); !errors.Is(e, ErrUnavailable) {
			t.Fatal("uncontrolled file accepted")
		}
	}
}

func TestSourceKeysTrustOnlyConfiguredIngressAndCurrentSalt(t *testing.T) {
	salt := bytes.Repeat([]byte{7}, 32)
	reads := 0
	load := func() ([]byte, error) { reads++; return salt, nil }
	direct, e := NewSourceKeys(testStation, load, nil)
	if e != nil {
		t.Fatal(e)
	}
	r := request(metadata)
	a, e := direct.Key(r)
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("X-Forwarded-For", "203.0.113.8")
	r.Header.Set("Forwarded", "for=203.0.113.9")
	b, _ := direct.Key(r)
	if a != b {
		t.Fatal("untrusted forwarded source accepted")
	}
	r.RemoteAddr = "[::ffff:192.0.2.9]:23232"
	b, _ = direct.Key(r)
	if a != b {
		t.Fatal("IPv4 mapping splits source bucket")
	}
	salt = bytes.Repeat([]byte{8}, 32)
	b, _ = direct.Key(r)
	if a == b || reads != 4 {
		t.Fatal("salt cached")
	}
	gateways := []netip.Prefix{netip.MustParsePrefix("192.0.2.9/32")}
	proxy, e := NewSourceKeys(testStation, load, gateways)
	if e != nil {
		t.Fatal(e)
	}
	gateways[0] = netip.MustParsePrefix("203.0.113.0/24")
	r = request(metadata)
	r.Header.Set("X-Forwarded-For", "203.0.113.8")
	if _, e := proxy.Key(r); e != nil {
		t.Fatal("valid registered peer rejected")
	}
	for _, value := range []string{"203.0.113.8, 203.0.113.9", "203.0.113.8:42", " 203.0.113.8", "fe80::1%en0", "0.0.0.0", "224.0.0.1"} {
		r.Header.Set("X-Forwarded-For", value)
		if _, e := proxy.Key(r); e == nil {
			t.Fatal("ambiguous source accepted")
		}
	}
	r.Header.Set("X-Forwarded-For", "203.0.113.8")
	r.Header.Add("X-Forwarded-For", "203.0.113.9")
	if _, e := proxy.Key(r); e == nil {
		t.Fatal("duplicate source accepted")
	}
	r.Header.Del("X-Forwarded-For")
	if _, e := proxy.Key(r); e == nil {
		t.Fatal("missing verified IP became gateway IP")
	}
	r.Header.Set("X-Forwarded-For", "203.0.113.8")
	r.RemoteAddr = "192.0.2.10:22333"
	if _, e := proxy.Key(r); e == nil {
		t.Fatal("unregistered peer accepted")
	}
	if _, e := NewSourceKeys(testStation, load, []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}); e == nil {
		t.Fatal("trust-all gateway accepted")
	}
	salt = []byte("short")
	if _, e := direct.Key(request(metadata)); e == nil {
		t.Fatal("short salt accepted")
	}
	broken, _ := NewSourceKeys(testStation, func() ([]byte, error) { return nil, errors.New("private path") }, nil)
	if _, e := broken.Key(request(metadata)); !errors.Is(e, ErrUnavailable) {
		t.Fatal("salt error leaked")
	}
}
