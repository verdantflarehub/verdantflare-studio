package desktopconnection

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

func runMainLifecycleFixture(t *testing.T, binary, mode string) {
	t.Helper()
	s, _, _, pool, request := newFixture(t)
	connection, err := s.Create(t.Context(), "browser-fixture", id(), request)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.Delete(t.Context(), "browser-fixture", id(), connection.ConnectionID, 1)
	if err != nil {
		t.Fatal(err)
	}
	secret := serviceidentity.SecretPrefix + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{'w'}, 32))
	var calls atomic.Int32
	core, ca, cert, key := maintenanceTLSFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in revocationRequest
		if r.URL.Path != revokeConnectionRoute || r.Header.Get("Authorization") != "Bearer "+secret || strictjson.Decode(r.Body, 16<<10, &in) != nil || in.OperationID != rev.OperationID {
			w.WriteHeader(403)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write(ack(in))
	}))
	credential := filepath.Join(t.TempDir(), "service.json")
	raw, _ := json.Marshal(map[string]string{"key_id": "web-main", "secret": secret})
	if os.WriteFile(credential, raw, 0600) != nil {
		t.Fatal("fixture credential")
	}
	cfg := pool.Config().ConnConfig
	database := url.URL{Scheme: "postgres", Host: net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port))), Path: "/" + cfg.Database, User: url.UserPassword(cfg.User, cfg.Password), RawQuery: "sslmode=disable"}
	web, content, identity := maintenancePort(t), maintenancePort(t), maintenancePort(t)
	var occupied net.Listener
	if mode == "listener-failure" {
		occupied, err = net.Listen("tcp", web)
		if err != nil {
			t.Fatal("fixture occupied listener")
		}
		defer occupied.Close()
	}
	command := exec.Command(binary)
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "STUDIO_LISTEN=" + web, "STUDIO_BLENDER_CONTENT_LISTEN=" + content, "STATION_CORE_URL=http://127.0.0.1:1", "ETCD_ENDPOINTS= ", "STUDIO_PUBLIC_ORIGIN=" + s.origin, "STUDIO_IDENTITY_LISTEN_ADDR=" + identity, "STUDIO_IDENTITY_TLS_CERT_FILE=" + cert, "STUDIO_IDENTITY_TLS_KEY_FILE=" + key, "STUDIO_DATABASE_URL=" + database.String(), "STATION_ID=" + s.station, "STUDIO_IDENTITY_ENVIRONMENT_REF=" + s.environment, "STUDIO_IDENTITY_MAINTENANCE_CORE_ORIGIN=" + core.URL, "STUDIO_IDENTITY_MAINTENANCE_CORE_CA_FILE=" + ca, "STUDIO_IDENTITY_MAINTENANCE_CORE_CREDENTIAL_FILE=" + credential}
	logs := new(bytes.Buffer)
	command.Stdout = logs
	command.Stderr = logs
	if err = command.Start(); err != nil {
		t.Fatal("isolated Web main start failed")
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	finished := false
	defer func() {
		if !finished {
			_ = command.Process.Kill()
			<-done
		}
	}()
	wait := func() error {
		t.Helper()
		select {
		case e := <-done:
			finished = true
			return e
		case <-time.After(8 * time.Second):
			t.Fatal("Web main did not stop")
			return nil
		}
	}
	if mode == "listener-failure" {
		if err = wait(); err == nil || command.ProcessState.ExitCode() != 1 {
			t.Fatal("listener failure not reported as failed process")
		}
		if !strings.Contains(logs.String(), "Studio web listener unavailable") {
			t.Fatal("unrelated startup failure substituted for listener failure")
		}
	} else {
		deadline := time.Now().Add(6 * time.Second)
		for {
			var persisted string
			// A received peer call precedes the local commit. Do not cancel the
			// process until its durable acknowledgement is actually visible.
			readErr := pool.QueryRow(t.Context(), `SELECT status FROM studio.desktop_credential_outbox WHERE operation_id=$1`, rev.OperationID).Scan(&persisted)
			ready := calls.Load() == 1 && readErr == nil && persisted == "applied"
			for _, address := range []string{web, content, identity} {
				conn, e := net.DialTimeout("tcp", address, 50*time.Millisecond)
				if e != nil {
					ready = false
				} else {
					conn.Close()
				}
			}
			if ready {
				break
			}
			select {
			case <-done:
				finished = true
				t.Fatal("Web main stopped before ready")
			default:
			}
			if time.Now().After(deadline) {
				t.Fatal("Web main and scheduled revocation not ready")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err = command.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal("fixture termination failed")
		}
		if err = wait(); err != nil {
			t.Fatal("normal signal shutdown reported failure")
		}
		var state string
		if pool.QueryRow(t.Context(), `SELECT status FROM studio.desktop_credential_outbox WHERE operation_id=$1`, rev.OperationID).Scan(&state) != nil || state != "applied" {
			t.Fatal("main did not persist actual revocation")
		}
	}
	for _, address := range []string{content, identity} {
		conn, e := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if e == nil {
			conn.Close()
			t.Fatal("listener survived process")
		}
	}
	for _, private := range []string{secret, database.String(), credential, key} {
		if strings.Contains(logs.String(), private) {
			t.Fatal("main logged private configuration")
		}
	}
}
