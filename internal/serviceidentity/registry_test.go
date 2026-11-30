package serviceidentity

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
)

const registrationRoute = "/internal/identity/desktop-oauth/v1/register"

func fixtureSecret(fill byte) string {
	return SecretPrefix + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat(string(fill), 32)))
}

func TestStudioServiceRegistryReverseDirectionAndRevocation(t *testing.T) {
	ctx := t.Context()
	pool := testdb.New(t)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	station := uuid.Must(uuid.NewV7()).String()
	registry, err := New(pool, station, "studio")
	if err != nil {
		t.Fatal(err)
	}
	secret := fixtureSecret('s')
	digest, _ := DigestSecret(secret)
	contextPath := "/internal/identity/desktop-connections/context/v1"
	if err := registry.Enroll(ctx, Enrollment{"core-current", digest, time.Now().Add(-time.Minute), time.Now().Add(time.Hour), []Route{{"POST", contextPath}}}); err != nil {
		t.Fatal(err)
	}
	request := func() *http.Request {
		r := httptest.NewRequest("POST", "https://studio.example.invalid"+contextPath, nil)
		r.TLS = &tls.ConnectionState{Version: tls.VersionTLS13}
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set("X-Service-Key-Id", "core-current")
		return r
	}
	peer, err := registry.Authenticate(ctx, request())
	if err != nil || peer.KeyID() != "core-current" || registry.Receiver() != "studio" {
		t.Fatal("registered Core-to-Studio service refused", err)
	}
	if err := registry.Limit(ctx, peer, uuid.Must(uuid.NewV7()).String()); err != nil {
		t.Fatal("Studio shared service/object limiter failed", err)
	}
	r := request()
	r.URL.Path = registrationRoute
	if _, err := registry.Authenticate(ctx, r); !errors.Is(err, ErrDenied) {
		t.Fatal("Core-to-Studio key acquired Studio-to-Core scope", err)
	}
	other, err := New(pool, uuid.Must(uuid.NewV7()).String(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Authenticate(ctx, request()); !errors.Is(err, ErrDenied) {
		t.Fatal("Studio service key crossed Station binding", err)
	}
	if err := registry.Revoke(ctx, "core-current"); err != nil {
		t.Fatal(err)
	}
	replica, err := New(pool, station, "studio")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := replica.Authenticate(ctx, request()); !errors.Is(err, ErrDenied) {
		t.Fatal("reverse-direction replica accepted revoked service", err)
	}
	var stationSchema bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_namespace WHERE nspname='station')").Scan(&stationSchema); err != nil || stationSchema {
		t.Fatal("Studio service migration created Core schema", err)
	}
}
