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

// The real service TLS client runs only in 5090 dev. The receiver is a transport
// fixture; Core's actual HTTP/domain grant chain is independently tested there.
func TestOAuthFormProxyTLSServiceEnvelopeAndFailureMarker(t *testing.T) {
	secret := serviceidentity.SecretPrefix + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{61}, 32))
	calls := 0
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("X-Service-Key-Id") != "studio-form-proxy" {
			t.Error("wrong service identity")
		}
		for _, name := range []string{"Cookie", "Origin", "X-Forwarded-For", "X-User-Id", "X-Organization-Id"} {
			if r.Header.Get(name) != "" {
				t.Error("public identity header forwarded")
			}
		}
		var in struct {
			RequestID string            `json:"request_id"`
			StationID string            `json:"station_id"`
			Form      map[string]string `json:"form"`
			Source    string            `json:"source_rate_key"`
		}
		if strictjson.Decode(r.Body, maxBody, &in) != nil || in.StationID != testStation || len(in.Source) != 64 {
			t.Error("invalid closed service schema")
		}
		w.Header().Set("Content-Type", "application/json")
		if in.Form[invalidFormField] == "true" {
			_, _ = w.Write(envelope(400, protocolError{"invalid_request", "invalid"}, nil))
			return
		}
		switch r.URL.Path {
		case "/internal/identity/desktop-oauth/v1/token":
			if in.Form["code"] != "code-secret-fixture" {
				t.Error("code changed")
			}
			_, _ = w.Write(tokenEnvelopeFixture())
		case "/internal/identity/desktop-oauth/v1/revoke":
			if in.Form["token"] != "native-token-fixture" {
				t.Error("revoke token changed")
			}
			_, _ = w.Write(envelope(200, struct{}{}, nil))
		default:
			t.Error("unexpected service route")
			w.WriteHeader(404)
		}
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client, e := serviceidentity.NewClient(server.URL, "core", roots, func() (string, string, error) { return "studio-form-proxy", secret, nil })
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	h, e := NewFormHandler(testStation, "https://studio.example.invalid", client, fixtureSources(t))
	if e != nil {
		t.Fatal(e)
	}
	for _, entry := range []struct {
		path, body string
		status     int
	}{{TokenPath, nativeFormFixture().Encode(), 200}, {RevokePath, "client_id=fixture&token=native-token-fixture", 200}, {TokenPath, "code=duplicate&code=duplicate", 400}, {RevokePath, "token=missing-client", 400}} {
		r := formRequestFixture(entry.path, entry.body)
		r.Header.Set("X-User-Id", "must-not-forward")
		r.Header.Set("X-Forwarded-For", "203.0.113.2")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != entry.status || strings.Contains(w.Body.String(), secret) {
			t.Fatal("invalid TLS result", w.Code)
		}
	}
	if calls != 4 {
		t.Fatal("missing source marker consumption", calls)
	}
}
