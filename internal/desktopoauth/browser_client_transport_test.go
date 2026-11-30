package desktopoauth

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
)

// The publishing intent is explicitly a fixture; this test verifies identity
// consumption and database ownership, not production release authorization.
type browserIntentAuthorityFixture struct{}

func (browserIntentAuthorityFixture) CheckIntent(context.Context, desktopconnection.BrowserIdentity, desktopconnection.CreateRequest) error {
	return nil
}

func TestBusinessBrowserClientTLSAndConnectionIdentityConsumer(t *testing.T) {
	station := browserTestID()
	identity := browserIdentityFixture(station)
	denied := false
	serviceSecret := serviceidentity.SecretPrefix + browserTestSecret()
	calls := 0
	// This peer supplies a closed Core protocol fixture. The actual Core
	// handler/persistent domain is separately exercised by its own TLS tests.
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != browserServicePrefix+"resolve" || r.Header.Get("Authorization") != "Bearer "+serviceSecret || r.Header.Get("X-Service-Key-Id") != "studio-browser-fixture" {
			t.Error("wrong authenticated service request")
		}
		for _, name := range []string{"Cookie", "Origin", "X-User-Id", "X-Organization-Id", "X-Project-Id"} {
			if len(r.Header.Values(name)) != 0 {
				t.Error("identity header forwarded")
			}
		}
		var in struct {
			RequestID string `json:"request_id"`
			StationID string `json:"station_id"`
			Input     struct {
				Secret string `json:"browser_secret"`
			} `json:"input"`
		}
		if strictjson.Decode(r.Body, maxBody, &in) != nil || in.Input.Secret != browserTestSecret() || in.StationID != station {
			t.Error("invalid browser request")
		}
		code := "ok"
		var body any = identity
		if denied {
			code = "denied"
			body = struct{}{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"request_id": in.RequestID, "station_id": station, "code": code, "body": body})
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	transport, e := serviceidentity.NewClient(server.URL, "core", roots, func() (string, string, error) { return "studio-browser-fixture", serviceSecret, nil })
	if e != nil {
		t.Fatal(e)
	}
	defer transport.CloseIdleConnections()
	client, e := NewBrowserClient(station, transport)
	if e != nil {
		t.Fatal(e)
	}
	pool := testdb.New(t)
	if e = migrations.Apply(t.Context(), pool); e != nil {
		t.Fatal(e)
	}
	store, e := desktopconnection.New(pool, station, "https://studio.example.invalid", "dev", client, browserIntentAuthorityFixture{})
	if e != nil {
		t.Fatal(e)
	}
	r := desktopconnection.CreateRequest{IntentID: browserTestID(), DeviceID: strings.Repeat("a", 32), HostProductID: "workbuddy", ScopeID: "workbuddy-b01-v1", EnvironmentRef: "dev", ReleaseID: "fixture-release", ManifestSHA256: strings.Repeat("b", 64), Label: "Fixture desktop"}
	connection, e := store.Create(t.Context(), browserTestSecret(), browserTestID(), r)
	if e != nil {
		t.Fatal("real connection store rejected Core consumer", e)
	}
	if connection.OwnerUserID != identity.SubjectID || connection.OrganizationID != identity.OrganizationID || connection.StationID != station {
		t.Fatal("wrong connection ownership")
	}
	if _, e = store.Get(t.Context(), browserTestSecret(), connection.ConnectionID); e != nil {
		t.Fatal(e)
	}
	denied = true
	if _, e = store.Get(t.Context(), browserTestSecret(), connection.ConnectionID); !errors.Is(e, desktopconnection.ErrUnauthorized) {
		t.Fatal("denial did not propagate as unauthorized", e)
	}
	if calls != 3 {
		t.Fatal("cached or retried identity", calls)
	}
}
