package desktopconnection

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

type trackedBody struct {
	io.Reader
	reads int
}

func (b *trackedBody) Read(p []byte) (int, error) { b.reads++; return b.Reader.Read(p) }

// PostgreSQL and the actual loopback TLS listener run only on 5090 dev.
func TestConnectionContextServiceTLSAndRevocation(t *testing.T) {
	s, _, _, pool, r := newFixture(t)
	ctx := t.Context()
	c, e := s.Create(ctx, "browser-fixture", id(), r)
	if e != nil {
		t.Fatal(e)
	}
	registry, e := serviceidentity.New(pool, s.station, "studio")
	if e != nil {
		t.Fatal(e)
	}
	handler, e := NewContextHandler(registry, s)
	if e != nil {
		t.Fatal(e)
	}
	secret := serviceidentity.SecretPrefix + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("c", 32)))
	digest, _ := serviceidentity.DigestSecret(secret)
	if e = registry.Enroll(ctx, serviceidentity.Enrollment{KeyID: "core-context", Digest: digest, NotBefore: time.Now().Add(-time.Minute), ExpiresAt: time.Now().Add(time.Hour), Routes: []serviceidentity.Route{{Method: "POST", Path: ContextPath}}}); e != nil {
		t.Fatal(e)
	}
	payload := map[string]string{"station_id": s.station, "connection_id": c.ConnectionID}
	raw, _ := json.Marshal(payload)
	for _, mutate := range []func(*http.Request){func(r *http.Request) { r.Header.Set("Authorization", "Bearer user-fixture") }, func(r *http.Request) { r.TLS = nil; r.Header.Set("X-Forwarded-Proto", "https") }, func(r *http.Request) { r.Header.Add("X-Service-Key-Id", "other") }, func(r *http.Request) { r.Header.Set("Cookie", "admin=fixture") }} {
		body := &trackedBody{Reader: strings.NewReader(string(raw))}
		request := httptest.NewRequest("POST", "https://studio.example.invalid"+ContextPath, body)
		request.TLS = &tls.ConnectionState{Version: tls.VersionTLS13}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+secret)
		request.Header.Set("X-Service-Key-Id", "core-context")
		mutate(request)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request)
		if w.Code != 401 || body.reads != 0 || strings.Contains(w.Body.String(), secret) {
			t.Fatal("untrusted context request read body or leaked service secret", w.Code)
		}
	}
	server := httptest.NewUnstartedServer(handler)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client, e := serviceidentity.NewClient(server.URL, "studio", roots, func() (string, string, error) { return "core-context", secret, nil })
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	decode := func() Context {
		t.Helper()
		raw, e := client.Call(ctx, ContextPath, payload)
		if e != nil {
			t.Fatal("trusted context TLS call failed", e)
		}
		var current Context
		if json.Unmarshal(raw, &current) != nil {
			t.Fatal("context response malformed")
		}
		return current
	}
	current := decode()
	if current.Status != "active" || current.StationID != s.station || current.OwnerUserID != c.OwnerUserID || current.OrganizationID != c.OrganizationID || current.ConnectionID != c.ConnectionID || current.Resource != s.origin+"/mcp/desktop/"+c.ConnectionID || current.AuthorizationEpoch != 1 {
		t.Fatal("context did not return authoritative binding")
	}
	if _, e = s.Delete(ctx, "browser-fixture", id(), c.ConnectionID, 1); e != nil {
		t.Fatal(e)
	}
	current = decode()
	if current.Status != "deleted" || current.Revision != 2 || current.AuthorizationEpoch != 2 {
		t.Fatal("TLS context used stale active facts")
	}
	payload["station_id"] = id()
	if _, e = client.Call(ctx, ContextPath, payload); !errors.Is(e, serviceidentity.ErrDenied) {
		t.Fatal("context accepted foreign Station", e)
	}
	payload["station_id"] = s.station
	payload["connection_id"] = id()
	if _, e = client.Call(ctx, ContextPath, payload); !errors.Is(e, serviceidentity.ErrDenied) {
		t.Fatal("missing connection disclosed different public status", e)
	}
	payload["connection_id"] = c.ConnectionID
	if e = registry.Revoke(ctx, "core-context"); e != nil {
		t.Fatal(e)
	}
	if _, e = client.Call(ctx, ContextPath, payload); !errors.Is(e, serviceidentity.ErrDenied) {
		t.Fatal("reused TLS session bypassed receiver key revocation", e)
	}
}
