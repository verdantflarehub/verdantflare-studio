package desktopoauth

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// Loopback TLS runs on 5090 dev only. The receiver is a transport fixture,
// not a real user or Core database; Core's real marker quota is tested there
// separately by TestInternalOAuthPublicFailureMarkerConsumesSharedQuota.
func TestRegistrationProxyTLSServiceEnvelope(t *testing.T) {
	secret := serviceidentity.SecretPrefix + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{41}, 32))
	calls := 0
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != internalRegistrationPath || r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("X-Service-Key-Id") != "studio-proxy" {
			t.Error("service envelope authentication changed")
		}
		for _, name := range []string{"Cookie", "Origin", "X-Forwarded-For", "X-User-Id", "X-Organization-Id"} {
			if r.Header.Get(name) != "" {
				t.Error("public header forwarded to Core")
			}
		}
		var in registerRequest
		if strictjson.Decode(r.Body, maxBody, &in) != nil || in.StationID != testStation || len(in.SourceRateKey) != 64 {
			t.Error("proxy envelope incompatible with closed schema")
		}
		w.Header().Set("Content-Type", "application/json")
		if string(in.Metadata) == invalidMetadata {
			_, _ = w.Write(envelope(400, protocolError{"invalid_request", "invalid"}, nil))
			return
		}
		if string(in.Metadata) != metadata {
			t.Error("metadata changed in TLS transport")
		}
		_, _ = w.Write(success())
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client, e := serviceidentity.NewClient(server.URL, "core", roots, func() (string, string, error) { return "studio-proxy", secret, nil })
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	h, e := NewRegistrationHandler(testStation, client, fixtureSources(t))
	if e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{metadata, `null`, `{"redirect_uris":[null]}`} {
		r := request(raw)
		r.Header.Set("Authorization", "Bearer public-must-not-forward")
		r.Header.Set("Cookie", "admin=public-must-not-forward")
		r.Header.Set("X-Forwarded-For", "203.0.113.8")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		expected := 400
		if raw == metadata {
			expected = 201
		}
		if w.Code != expected || strings.Contains(w.Body.String(), secret) {
			t.Fatal("unsafe TLS proxy response", w.Code)
		}
	}
	if calls != 3 {
		t.Fatal("invalid metadata did not reach service quota boundary")
	}
}
