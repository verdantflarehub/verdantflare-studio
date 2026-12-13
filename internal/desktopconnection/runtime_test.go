package desktopconnection

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestConnectionListenerRequiresExplicitSeparateTLS(t *testing.T) {
	dir := t.TempDir()
	values := map[string]string{}
	getenv := func(k string) string { return values[k] }
	if c, e := LoadRuntimeConfig(getenv, "127.0.0.1:8000"); e != nil || c.Enabled {
		t.Fatal("existing installation activated identity listener", e)
	}
	values["STUDIO_IDENTITY_LISTEN_ADDR"] = "127.0.0.1:8443"
	if _, e := LoadRuntimeConfig(getenv, "127.0.0.1:8000"); e == nil {
		t.Fatal("partial identity listener configuration accepted")
	}
	values = map[string]string{"STUDIO_IDENTITY_LISTEN_ADDR": "127.0.0.1:8443", "STUDIO_IDENTITY_TLS_CERT_FILE": filepath.Join(dir, "identity.crt"), "STUDIO_IDENTITY_TLS_KEY_FILE": filepath.Join(dir, "identity.key"), "STUDIO_DATABASE_URL": "postgres://fixture:fixture@postgres.example.invalid/studio", "STATION_ID": id(), "STUDIO_PUBLIC_ORIGIN": "https://studio.example.invalid", "STUDIO_IDENTITY_ENVIRONMENT_REF": "dev"}
	if c, e := LoadRuntimeConfig(getenv, "127.0.0.1:8000"); e != nil || !c.Enabled {
		t.Fatal("complete explicit identity configuration refused", e)
	}
	for key, value := range map[string]string{"STUDIO_IDENTITY_LISTEN_ADDR": "127.0.0.1:8000", "STUDIO_IDENTITY_TLS_CERT_FILE": "relative.crt", "STUDIO_IDENTITY_TLS_KEY_FILE": filepath.Join(dir, "identity.crt"), "STUDIO_DATABASE_URL": "http://database.invalid", "STATION_ID": "self-reported", "STUDIO_PUBLIC_ORIGIN": "http://studio.example.invalid", "STUDIO_IDENTITY_ENVIRONMENT_REF": "../env"} {
		old := values[key]
		values[key] = value
		if _, e := LoadRuntimeConfig(getenv, "127.0.0.1:8000"); e == nil || strings.Contains(e.Error(), value) {
			t.Fatal("invalid configuration accepted or echoed", key)
		}
		values[key] = old
	}
	c, e := LoadRuntimeConfig(getenv, "127.0.0.1:8000")
	if e != nil {
		t.Fatal(e)
	}
	// No socket or DB is opened: the intentionally missing controlled certificate
	// fails before any database dial. OS error/path must not escape this boundary.
	if _, e = OpenRuntime(t.Context(), c, "127.0.0.1:8000"); e == nil || strings.Contains(e.Error(), dir) {
		t.Fatal("invalid TLS references opened runtime or leaked path")
	}
}
