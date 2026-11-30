package desktopconnection

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// Real Runtime, PostgreSQL and controlled HTTPS client. Core revocation and
// browser/release authority remain explicit fixtures, not real user acceptance.
func maintenanceTLSFixture(t *testing.T, handler http.Handler) (*httptest.Server, string, string, string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	dir := t.TempDir()
	ca := filepath.Join(dir, "core-ca.pem")
	cert := filepath.Join(dir, "identity-cert.pem")
	key := filepath.Join(dir, "identity-key.pem")
	c := server.TLS.Certificates[0]
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Certificate[0]})
	keyBytes, err := x509.MarshalPKCS8PrivateKey(c.PrivateKey)
	if err != nil {
		t.Fatal("fixture TLS key")
	}
	for name, data := range map[string][]byte{ca: certPEM, cert: certPEM, key: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes})} {
		if os.WriteFile(name, data, 0600) != nil {
			t.Fatal("fixture TLS files")
		}
	}
	return server, ca, cert, key
}
func maintenancePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal("fixture listener")
	}
	address := listener.Addr().String()
	listener.Close()
	return address
}
func TestRuntimeMaintenanceOpenTLSDispatchAndCredentialRotation(t *testing.T) {
	s, _, _, pool, request := newFixture(t)
	var calls atomic.Int32
	var block atomic.Bool
	entered, cancelled := make(chan struct{}), make(chan struct{})
	var expectedKey atomic.Value
	expectedKey.Store("current")
	secret := serviceidentity.SecretPrefix + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{'m'}, 32))
	server, ca, cert, key := maintenanceTLSFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != revokeConnectionRoute || r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("X-Service-Key-Id") != expectedKey.Load().(string) {
			w.WriteHeader(403)
			return
		}
		var in revocationRequest
		if strictjson.Decode(r.Body, 16<<10, &in) != nil {
			w.WriteHeader(400)
			return
		}
		if block.Load() {
			close(entered)
			<-r.Context().Done()
			close(cancelled)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(ack(in))
	}))
	credential := filepath.Join(t.TempDir(), "service.json")
	writeCredential := func(k string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"key_id": k, "secret": secret})
		if os.WriteFile(credential, raw, 0600) != nil {
			t.Fatal("fixture credential")
		}
	}
	writeCredential("current")
	cfg := pool.Config().ConnConfig
	u := url.URL{Scheme: "postgres", Host: net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port))), Path: "/" + cfg.Database, User: url.UserPassword(cfg.User, cfg.Password), RawQuery: "sslmode=disable"}
	c := RuntimeConfig{Enabled: true, Listen: maintenancePort(t), CertFile: cert, KeyFile: key, DatabaseURL: u.String(), StationID: s.station, PublicOrigin: s.origin, EnvironmentRef: s.environment, Maintenance: MaintenanceConfig{true, server.URL, ca, credential}}
	runtime, err := OpenRuntime(t.Context(), c, "127.0.0.1:8000")
	if err != nil {
		t.Fatal("runtime initialization failed")
	}
	defer runtime.Close()
	if calls.Load() != 0 || runtime.started {
		t.Fatal("constructor started maintenance")
	}
	var operations []string
	for n := 0; n < 2; n++ {
		request.DeviceID = id()
		connection, e := s.Create(t.Context(), "browser-fixture", id(), request)
		if e != nil {
			t.Fatal(e)
		}
		rev, e := s.Delete(t.Context(), "browser-fixture", id(), connection.ConnectionID, 1)
		if e != nil {
			t.Fatal(e)
		}
		operations = append(operations, rev.OperationID)
		if n == 1 {
			expectedKey.Store("rotated")
			writeCredential("rotated")
		}
		selected, e := runtime.maintenance.deliver(t.Context())
		if e != nil || !selected {
			t.Fatal("real TLS dispatch failed")
		}
		var state string
		if pool.QueryRow(t.Context(), `SELECT status FROM studio.desktop_credential_outbox WHERE operation_id=$1`, rev.OperationID).Scan(&state) != nil || state != "applied" {
			t.Fatal("actual outbox not acknowledged")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("credential rotation fell back or retried")
	}
	// Misconfigured rotated source cannot reuse the last accepted credential.
	if os.WriteFile(credential, []byte(`{"secret":"malformed"}`), 0600) != nil {
		t.Fatal("fixture write")
	}
	request.DeviceID = id()
	connection, e := s.Create(t.Context(), "browser-fixture", id(), request)
	if e != nil {
		t.Fatal(e)
	}
	rev, e := s.Delete(t.Context(), "browser-fixture", id(), connection.ConnectionID, 1)
	if e != nil {
		t.Fatal(e)
	}
	if selected, e := runtime.maintenance.deliver(t.Context()); e == nil || !selected || calls.Load() != 2 {
		t.Fatal("bad credential reused")
	}
	var state string
	if pool.QueryRow(t.Context(), `SELECT status FROM studio.desktop_credential_outbox WHERE operation_id=$1`, rev.OperationID).Scan(&state) != nil || state != "retrying" {
		t.Fatal("failed dispatch lost")
	}
	writeCredential("rotated")
	if selected, e := runtime.maintenance.deliver(t.Context()); e != nil || selected || calls.Load() != 2 {
		t.Fatal("persisted backoff bypassed")
	}
	// A fresh Runtime consumes the same durable retry, never a new operation.
	if _, e = pool.Exec(t.Context(), `UPDATE studio.desktop_credential_outbox SET checked_at=clock_timestamp()-interval '61 seconds' WHERE operation_id=$1`, rev.OperationID); e != nil {
		t.Fatal(e)
	}
	runtime.Close()
	restarted, e := OpenRuntime(t.Context(), c, "127.0.0.1:8000")
	if e != nil {
		t.Fatal("restart failed")
	}
	defer restarted.Close()
	if e = restarted.StartMaintenance(t.Context()); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if e = pool.QueryRow(t.Context(), `SELECT status FROM studio.desktop_credential_outbox WHERE operation_id=$1`, rev.OperationID).Scan(&state); e != nil {
			t.Fatal(e)
		}
		if state == "applied" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scheduled recovery timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	restarted.Close()
	if calls.Load() != 3 {
		t.Fatal("restart duplicated acknowledged revocations")
	}
	if len(operations) != 2 {
		t.Fatal("fixture setup")
	}
	// Actual TLS cancellation must roll back the in-flight outbox transaction
	// before Runtime.Close returns and closes its database pool.
	request.DeviceID = id()
	connection, e = s.Create(t.Context(), "browser-fixture", id(), request)
	if e != nil {
		t.Fatal(e)
	}
	rev, e = s.Delete(t.Context(), "browser-fixture", id(), connection.ConnectionID, 1)
	if e != nil {
		t.Fatal(e)
	}
	block.Store(true)
	interrupted, e := OpenRuntime(t.Context(), c, "127.0.0.1:8000")
	if e != nil {
		t.Fatal("interrupted runtime init")
	}
	defer interrupted.Close()
	if e = interrupted.StartMaintenance(t.Context()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("actual TLS dispatch not entered")
	}
	closed := make(chan struct{})
	go func() { interrupted.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not cancel actual TLS request")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("Core transport did not observe cancellation")
	}
	if pool.QueryRow(t.Context(), `SELECT status FROM studio.desktop_credential_outbox WHERE operation_id=$1`, rev.OperationID).Scan(&state) != nil || state != "pending" {
		t.Fatal("interrupted transaction falsely acknowledged")
	}
	if calls.Load() != 4 {
		t.Fatal("unexpected extra Core request")
	}
}
func TestRuntimeMaintenanceUploadRetentionEnvironmentIsolation(t *testing.T) {
	s, b, intents, pool, request := newFixture(t)
	other, err := New(pool, s.station, s.origin, "other", b, intents)
	if err != nil {
		t.Fatal(err)
	}
	connections := map[string]Connection{}
	for environment, store := range map[string]*Store{"dev": s, "other": other} {
		request.EnvironmentRef = environment
		request.DeviceID = id()
		c, e := store.Create(t.Context(), "browser-fixture", id(), request)
		if e != nil {
			t.Fatal(e)
		}
		connections[environment] = c
		for _, state := range []string{"preparing", "failed"} {
			age := "2 days"
			if state == "failed" {
				age = "91 days"
			}
			_, e = pool.Exec(t.Context(), `INSERT INTO studio.desktop_artifact_uploads(registration_id,station_id,organization_id,subject_id,connection_id,mapping_id,mapping_epoch,target_kind,target_id,target_revision_id,write_id,sha256,size,state,created_at,updated_at,expires_at)
SELECT $1,$2,$3,$4,$5,$6,1,'project',$7,$8,$9,$10,1,$11,n,n,n+interval '24 hours' FROM (SELECT clock_timestamp()-$12::interval n) clock`, id(), c.StationID, c.OrganizationID, c.OwnerUserID, c.ConnectionID, id(), id(), id(), id(), strings.Repeat("a", 64), state, age)
			if e != nil {
				t.Fatal(e)
			}
		}
	}
	expired, pruned, err := s.MaintainUploadRegistrations(t.Context(), 1000)
	if err != nil || expired != 1 || pruned != 1 {
		t.Fatal("same environment retention failed", expired, pruned, err)
	}
	var total, preparing, failed int
	if pool.QueryRow(t.Context(), `SELECT count(*),count(*) FILTER(WHERE state='preparing'),count(*) FILTER(WHERE state='failed') FROM studio.desktop_artifact_uploads WHERE connection_id=$1`, connections["other"].ConnectionID).Scan(&total, &preparing, &failed) != nil || total != 2 || preparing != 1 || failed != 1 {
		t.Fatal("other environment modified")
	}
	expired, pruned, err = other.MaintainUploadRegistrations(t.Context(), 1000)
	if err != nil || expired != 1 || pruned != 1 {
		t.Fatal("other environment cannot maintain its own rows")
	}
}

// The test runner executes actual Web main only in the remote isolated batch.
func TestRuntimeMaintenanceMainSignalsAndListenerFailure(t *testing.T) {
	binary := os.Getenv("STUDIO_TEST_WEB_BINARY")
	if binary == "" {
		t.Skip("explicit remote Web executable required")
	}
	for _, mode := range []string{"signal", "listener-failure"} {
		t.Run(mode, func(t *testing.T) { runMainLifecycleFixture(t, binary, mode) })
	}
}
