package desktopconnection

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRuntimeMaintenanceExplicitConfigurationBoundary(t *testing.T) {
	dir := t.TempDir()
	values := map[string]string{}
	get := func(k string) string { return values[k] }
	c, err := loadMaintenanceConfig(get)
	if err != nil || c.Enabled {
		t.Fatal("maintenance default activated")
	}
	values["STUDIO_IDENTITY_MAINTENANCE_CORE_ORIGIN"] = "https://core.example.invalid"
	if _, err = loadMaintenanceConfig(get); err == nil {
		t.Fatal("partial config accepted")
	}
	values["STUDIO_IDENTITY_MAINTENANCE_CORE_CA_FILE"] = filepath.Join(dir, "core-ca.pem")
	values["STUDIO_IDENTITY_MAINTENANCE_CORE_CREDENTIAL_FILE"] = filepath.Join(dir, "core-credential.json")
	if _, err = LoadRuntimeConfig(get, "127.0.0.1:8000"); err == nil {
		t.Fatal("orphan maintenance accepted")
	}
	for key, value := range map[string]string{"STUDIO_IDENTITY_MAINTENANCE_CORE_ORIGIN": "http://core.example.invalid", "STUDIO_IDENTITY_MAINTENANCE_CORE_CA_FILE": "relative.pem", "STUDIO_IDENTITY_MAINTENANCE_CORE_CREDENTIAL_FILE": filepath.Join(dir, "core-ca.pem")} {
		old := values[key]
		values[key] = value
		if _, err = loadMaintenanceConfig(get); err == nil || strings.Contains(err.Error(), value) {
			t.Fatal("invalid config accepted or exposed")
		}
		values[key] = old
	}
	if _, err = loadMaintenanceConfig(get); err != nil {
		t.Fatal("complete config refused")
	}
	if err = (&Runtime{}).StartMaintenance(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestRuntimeMaintenanceCancellationAndConcurrentClose(t *testing.T) {
	entered := make(chan struct{})
	finished := make(chan struct{})
	m := &runtimeMaintenance{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), retain: func(ctx context.Context, limit int) (int64, int64, error) {
		close(entered)
		<-ctx.Done()
		close(finished)
		return 0, 0, ctx.Err()
	}, deliver: func(context.Context) (bool, error) { t.Error("delivery after cancellation"); return false, nil }}
	r := &Runtime{maintenance: m}
	if err := r.StartMaintenance(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("maintenance not started")
	}
	if err := r.StartMaintenance(t.Context()); !errors.Is(err, ErrInvalid) {
		t.Fatal("duplicate maintenance accepted")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); r.Close() }()
	}
	wg.Wait()
	select {
	case <-finished:
	default:
		t.Fatal("Close returned before in-flight cancellation")
	}
	if err := r.StartMaintenance(t.Context()); !errors.Is(err, ErrInvalid) {
		t.Fatal("closed runtime restarted")
	}
}
func TestRuntimeMaintenanceSerialBoundsAndSafeErrors(t *testing.T) {
	var active, maxActive, deliveries, retentions atomic.Int32
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	logs := new(bytes.Buffer)
	enter := func() {
		n := active.Add(1)
		for {
			m := maxActive.Load()
			if n <= m || maxActive.CompareAndSwap(m, n) {
				break
			}
		}
	}
	leave := func() {
		active.Add(-1)
		if deliveries.Load() >= 2 && retentions.Load() >= 2 {
			cancel()
		}
	}
	m := &runtimeMaintenance{logger: slog.New(slog.NewJSONHandler(logs, nil)), deliver: func(context.Context) (bool, error) {
		enter()
		defer leave()
		deliveries.Add(1)
		return true, errors.New("private-token-path-error")
	}, retain: func(_ context.Context, limit int) (int64, int64, error) {
		enter()
		defer leave()
		retentions.Add(1)
		if limit != 1000 {
			t.Error("unbounded retention")
		}
		return 0, 0, errors.New("private-token-path-error")
	}}
	m.run(ctx, 3*time.Millisecond, 5*time.Millisecond)
	if deliveries.Load() < 2 || retentions.Load() < 2 || maxActive.Load() != 1 || strings.Contains(logs.String(), "private-token-path-error") || !strings.Contains(logs.String(), "unavailable") {
		t.Fatal("scheduler bounds or error logging failed")
	}
}
func TestRuntimeMaintenanceControlledFileBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controlled-ca.pem")
	for _, raw := range [][]byte{nil, []byte("not-a-ca"), bytes.Repeat([]byte{'x'}, (256<<10)+1)} {
		if os.WriteFile(path, raw, 0600) != nil {
			t.Fatal("write fixture")
		}
		if _, err := maintenanceRoots(path); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), path) {
			t.Fatal("invalid CA accepted or path leaked")
		}
	}
	if _, err := maintenanceRoots(filepath.Dir(path)); !errors.Is(err, ErrUnavailable) {
		t.Fatal("directory CA accepted")
	}
	secret := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{'s'}, 32))
	if _, err := newMaintenanceCore(MaintenanceConfig{true, "https://core.example.invalid", path, secret}); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal("uncontrolled dependency accepted or leaked")
	}
	if _, err := bindRuntimeMaintenance(nil, nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("missing maintenance binding accepted")
	}
}
