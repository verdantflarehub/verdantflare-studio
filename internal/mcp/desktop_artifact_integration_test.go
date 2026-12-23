package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
)

// Runs the separately compiled production Artifact executable on 5090 only,
// with its own disposable PostgreSQL database and local filesystem backend.
// It does not replace the deployed Artifact service, S3 or public routes.
func desktopRealArtifact(t *testing.T, requestID ...func() string) (*DesktopArtifact, func() *desktopconnection.CredentialAuthorization, *desktopArtifactAuthority, desktopconnection.BrowserIdentity) {
	t.Helper()
	registry, auth, authority, identity := desktopArtifactRegistryFixture(t, requestID...)
	return desktopRealArtifactUsingRegistry(t, registry, auth, authority, identity)
}

func desktopRealArtifactUsingRegistry(t *testing.T, registry *desktopconnection.UploadRegistry, auth func() *desktopconnection.CredentialAuthorization, authority *desktopArtifactAuthority, identity desktopconnection.BrowserIdentity, projectAuthority ...http.Handler) (*DesktopArtifact, func() *desktopconnection.CredentialAuthorization, *desktopArtifactAuthority, desktopconnection.BrowserIdentity) {
	t.Helper()
	binary := os.Getenv("STUDIO_TEST_ARTIFACT_BINARY")
	if binary == "" {
		t.Fatal("source-bound Artifact binary required; remote integration only")
	}
	ctx := t.Context()
	artifactDB := testdb.New(t)
	store := desktopArtifactID()
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal("test listener unavailable")
	}
	address := listener.Addr().String()
	listener.Close()
	env := append(os.Environ(),
		"ARTIFACT_DATABASE_URL="+testdb.ConnString(artifactDB), "ARTIFACT_STORE_ID="+store,
		"ARTIFACT_SERVICE_TOKEN="+strings.Repeat("r", 32), "ARTIFACT_STORAGE_BACKEND=local", "ARTIFACT_CONTENT_ROOT="+t.TempDir(),
		"ARTIFACT_LISTEN_ADDR="+address, "ARTIFACT_MCP_LISTEN_ADDR=", "ARTIFACT_MCP_ADVERTISE_URL=", "ETCD_ENDPOINTS=",
		"ARTIFACT_TLS_CERT_FILE=", "ARTIFACT_TLS_KEY_FILE=", "ARTIFACT_MAX_CONTENT_BYTES=1048576")
	if len(projectAuthority) > 0 {
		if len(projectAuthority) != 1 || projectAuthority[0] == nil {
			t.Fatal("one explicit Project authority required")
		}
		peer := httptest.NewServer(projectAuthority[0])
		t.Cleanup(peer.Close)
		env = append(env, "ARTIFACT_AUTHORITY_URL="+peer.URL, "ARTIFACT_AUTHORITY_TOKEN="+strings.Repeat("a", 32))
	}
	var logs bytes.Buffer
	migrate := exec.CommandContext(ctx, binary, "migrate")
	migrate.Env = env
	migrate.Stdout = &logs
	migrate.Stderr = &logs
	if e = migrate.Run(); e != nil {
		t.Fatal("real Artifact migration failed")
	}
	logs.Reset()
	command := exec.Command(binary, "serve")
	command.Env = env
	command.Stdout = &logs
	command.Stderr = &logs
	if e = command.Start(); e != nil {
		t.Fatal("real Artifact failed to start")
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	t.Cleanup(func() {
		// Windows cannot send os.Interrupt to a child process. Reap only
		// the disposable test server that this fixture started.
		if runtime.GOOS == "windows" {
			if err := command.Process.Kill(); err != nil {
				t.Errorf("test server shutdown: %v", err)
			}
			<-done
			return
		}
		_ = command.Process.Signal(os.Interrupt)
		select {
		case e := <-done:
			if e != nil {
				t.Error("real Artifact did not exit cleanly")
			}
		case <-time.After(5 * time.Second):
			_ = command.Process.Kill()
			<-done
			t.Error("real Artifact shutdown timed out")
		}
	})
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Transport: transport, Timeout: 200 * time.Millisecond}
	defer transport.CloseIdleConnections()
	origin := "http://" + address
	ready := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		r, e := client.Get(origin + "/health")
		if e == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				ready = true
				break
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal("integration canceled")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !ready {
		t.Fatal("real Artifact never became ready")
	}
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_ARTIFACT_URL", origin)
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("r", 32))
	g := NewGatewayWithClient(nil)
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: origin + "/mcp", Tools: []ToolDefinition{{Name: "artifact.write"}, {Name: "artifact.read"}}}
	d, e := NewDesktopArtifact(g, registry, store)
	if e != nil {
		t.Fatal(e)
	}
	return d, auth, authority, identity
}

func TestDesktopArtifactRealServiceLocalStorage(t *testing.T) {
	ctx := t.Context()
	d, auth, authority, _ := desktopRealArtifact(t)
	store := d.storeID
	data := "persisted by real Artifact service"
	sum := sha256.Sum256([]byte(data))
	i := desktopconnection.UploadIntent{ProjectID: desktopArtifactID(), RevisionID: desktopArtifactID(), WriteID: desktopArtifactID(), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	u, e := d.PrepareNew(ctx, auth(), i, "user_import", "text/plain")
	if e != nil {
		t.Fatal("real prepare", e)
	}
	// Simulate losing the successful Prepare reply: same key must recover the
	// original persisted Artifact upload and original Studio registration.
	again, e := d.PrepareNew(ctx, auth(), i, "user_import", "text/plain")
	if e != nil || again != u {
		t.Fatal("real prepare replay", e)
	}
	if _, e = d.Commit(ctx, auth(), u.UploadID); !errors.Is(e, project.ErrNotReady) {
		t.Fatal("real empty upload committed", e)
	}
	if _, e = d.Put(ctx, auth(), u.UploadID, strings.NewReader(data), i.Size); e != nil {
		t.Fatal("real put", e)
	}
	v, e := d.Commit(ctx, auth(), u.UploadID)
	if e != nil {
		t.Fatal("real commit", e)
	}
	if v.StoreID != store || v.ArtifactID != u.ArtifactID || v.VersionID != u.VersionID || v.SHA256 != i.SHA256 {
		t.Fatal("real storage receipt mismatch")
	}
	if status, e := d.Status(ctx, auth(), u.UploadID); e != nil || status.State != "committed" {
		t.Fatal("real status", e)
	}
	if b, e := d.ReadCompleted(ctx, auth(), v.ContentRef, 1<<20); e != nil || string(b) != data {
		t.Fatal("real bytes readback", e)
	}
	// Completed retry reconciles metadata instead of performing another write.
	if again, e = d.PrepareNew(ctx, auth(), i, "user_import", "text/plain"); e != nil || again.State != "committed" {
		t.Fatal("completed retry", e)
	}
	authority.mu.Lock()
	authority.denied = true
	authority.mu.Unlock()
	if _, e = d.ReadCompleted(ctx, auth(), v.ContentRef, 1<<20); !errors.Is(e, desktopconnection.ErrForbidden) {
		t.Fatal("revoked project read returned bytes", e)
	}
}
