package desktopoauth

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

func assemblyOptions(t *testing.T) PublicRuntimeOptions {
	t.Helper()
	dir := t.TempDir()
	gateway := mcp.NewGatewayWithClient(nil)
	t.Cleanup(func() { gateway.Close() })
	pin := mcp.DesktopDomainPolicy{Version: "0.1.0", ToolsSHA256: strings.Repeat("a", 64)}
	return PublicRuntimeOptions{Intents: &connectionIntentFixture{}, Gateway: gateway, Management: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), SourceSaltFile: filepath.Join(dir, "source-salt"), NativeTargetConfigFile: filepath.Join(dir, "targets.json"), Navigation: []BrowserNavigation{{"fixture-provider", "https://provider.example.invalid", "/fixture-login", "fixture_request", "fixture_state", BrowserNavigationQuery}}, ArtifactStoreID: browserTestID(), Policy: mcp.DesktopPolicy{Project: pin, World: pin, Artifact: pin}, ImagePolicy: mcp.DesktopImagePolicy{Version: "0.7.0", ToolsSHA256: strings.Repeat("b", 64)}}
}

func TestPublicRuntimeFactoryBoundary(t *testing.T) {
	base := assemblyOptions(t)
	if _, err := NewPublicRuntimeFactory(base); err != nil {
		t.Fatal("valid controlled options", err)
	}
	for _, mutate := range []func(*PublicRuntimeOptions){
		func(o *PublicRuntimeOptions) { var intent *connectionIntentFixture; o.Intents = intent },
		func(o *PublicRuntimeOptions) { o.Gateway = nil },
		func(o *PublicRuntimeOptions) { o.Management = nil },
		func(o *PublicRuntimeOptions) { var h http.HandlerFunc; o.Management = h },
		func(o *PublicRuntimeOptions) { o.Logger = nil },
		func(o *PublicRuntimeOptions) { o.SourceSaltFile = "relative" },
		func(o *PublicRuntimeOptions) { o.NativeTargetConfigFile = "relative" },
		func(o *PublicRuntimeOptions) { o.ArtifactStoreID = "unknown" },
		func(o *PublicRuntimeOptions) { o.Navigation = nil },
		func(o *PublicRuntimeOptions) {
			o.Navigation = append([]BrowserNavigation{}, o.Navigation[0], o.Navigation[0])
		},
		func(o *PublicRuntimeOptions) { o.TrustedIngress = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")} },
		func(o *PublicRuntimeOptions) { o.Policy.Project.ToolsSHA256 = "bad" },
		func(o *PublicRuntimeOptions) { o.ImagePolicy.Version = "latest" },
	} {
		options := base
		mutate(&options)
		if factory, err := NewPublicRuntimeFactory(options); factory != nil || !errors.Is(err, ErrInvalid) {
			t.Fatal("incomplete or unsafe factory", err)
		}
	}
	nativeOnly := base
	nativeOnly.Intents = nil
	if _, err := NewPublicRuntimeFactory(nativeOnly); err != nil {
		t.Fatal("native-only options require fake release authority", err)
	}
	factory, _ := NewPublicRuntimeFactory(base)
	if store, handler, err := factory(t.Context(), &pgxpool.Pool{}, desktopconnection.RuntimeScope{}); store != nil || handler != nil || !errors.Is(err, ErrUnavailable) {
		t.Fatal("missing Runtime-owned Core accepted")
	}
	for _, ctx := range []context.Context{nil, t.Context()} {
		if store, handler, err := factory(ctx, nil, desktopconnection.RuntimeScope{}); store != nil || handler != nil || !errors.Is(err, ErrUnavailable) {
			t.Fatal("missing pool or context", err)
		}
	}
}

func assemblyTLSFiles(t *testing.T) (string, string) {
	t.Helper()
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	certificate := server.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	if err != nil {
		t.Fatal("fixture key")
	}
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "identity.pem"), filepath.Join(dir, "identity-key.pem")
	for name, data := range map[string][]byte{certFile: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Certificate[0]}), keyFile: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})} {
		if os.WriteFile(name, data, 0600) != nil {
			t.Fatal("fixture TLS file")
		}
	}
	return certFile, keyFile
}

func assemblyConfig(t *testing.T, f *nativeTargetFixture, nativePeer ...ServiceCaller) desktopconnection.RuntimeConfig {
	t.Helper()
	cert, key := assemblyTLSFiles(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal("fixture port")
	}
	address := listener.Addr().String()
	listener.Close()
	cfg := f.f.pool.Config().ConnConfig
	u := url.URL{Scheme: "postgres", Host: net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port))), Path: "/" + cfg.Database, User: url.UserPassword(cfg.User, cfg.Password), RawQuery: "sslmode=disable"}
	secret := serviceidentity.SecretPrefix + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{'k'}, 32))
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("X-Service-Key-Id") != "runtime-core" || r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(401)
			return
		}
		raw, e := io.ReadAll(io.LimitReader(r.Body, (16<<10)+1))
		if e != nil || len(raw) > 16<<10 {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/internal/identity/desktop-credentials/revoke-connection/v1" {
			var in struct {
				OperationID string `json:"operation_id"`
				Epoch       int64  `json:"authorization_epoch"`
			}
			if json.Unmarshal(raw, &in) != nil || !browserID(in.OperationID) || in.Epoch < 1 {
				w.WriteHeader(400)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"operation_id": in.OperationID, "authorization_epoch": in.Epoch, "state": "revoked"})
			return
		}
		var peer ServiceCaller = f.core
		if len(nativePeer) > 0 {
			peer = nativePeer[0]
		}
		out, e := peer.Call(r.Context(), r.URL.Path, json.RawMessage(raw))
		if e != nil {
			w.WriteHeader(503)
			return
		}
		w.Write(out)
	}))
	t.Cleanup(peer.Close)
	dir := t.TempDir()
	ca, credential := filepath.Join(dir, "core-ca.pem"), filepath.Join(dir, "core-credential.json")
	credentialData, _ := json.Marshal(map[string]string{"key_id": "runtime-core", "secret": secret})
	if os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: peer.TLS.Certificates[0].Certificate[0]}), 0600) != nil || os.WriteFile(credential, credentialData, 0600) != nil {
		t.Fatal("fixture Core material")
	}
	return desktopconnection.RuntimeConfig{Enabled: true, Listen: address, CertFile: cert, KeyFile: key, DatabaseURL: u.String(), StationID: f.connection.StationID, PublicOrigin: f.f.store.PublicOrigin(), EnvironmentRef: "dev", Maintenance: desktopconnection.MaintenanceConfig{Enabled: true, CoreOrigin: peer.URL, CAFile: ca, CredentialFile: credential}}
}

func assembledFactory(t *testing.T, f *nativeTargetFixture, nativeOnly ...bool) (desktopconnection.PublicRuntimeFactory, *mcp.Gateway) {
	return assembledFactoryWithVideo(t, f, nil, nativeOnly...)
}

func assembledFactoryWithVideo(t *testing.T, f *nativeTargetFixture, video *mcp.DesktopVideoPolicy, nativeOnly ...bool) (desktopconnection.PublicRuntimeFactory, *mcp.Gateway) {
	return assembledFactoryWithAudio(t, f, video, nil, nativeOnly...)
}

func assembledFactoryWithAudio(t *testing.T, f *nativeTargetFixture, video *mcp.DesktopVideoPolicy, audio *mcp.DesktopAudioPolicy, nativeOnly ...bool) (desktopconnection.PublicRuntimeFactory, *mcp.Gateway) {
	return assembledFactoryWithBlender(t, f, video, audio, nil, nativeOnly...)
}

func assembledFactoryWithBlender(t *testing.T, f *nativeTargetFixture, video *mcp.DesktopVideoPolicy, audio *mcp.DesktopAudioPolicy, blender *mcp.DesktopBlenderPolicy, nativeOnly ...bool) (desktopconnection.PublicRuntimeFactory, *mcp.Gateway) {
	t.Helper()
	options := assemblyOptions(t)
	options.VideoPolicy = video
	options.AudioPolicy = audio
	options.BlenderPolicy = blender
	options.Intents = f.f.intent
	if len(nativeOnly) > 0 && nativeOnly[0] {
		options.Intents = nil
	}
	options.NativeTargetConfigFile = f.path
	options.Navigation = []BrowserNavigation{{f.f.start.ProviderRef, "https://provider.example.invalid", "/fixture-login", "fixture_request", "fixture_state", BrowserNavigationQuery}}
	options.SourceSaltFile = filepath.Join(t.TempDir(), "salt")
	if os.WriteFile(options.SourceSaltFile, bytes.Repeat([]byte{'s'}, 32), 0600) != nil {
		t.Fatal("fixture salt")
	}
	options.TrustedIngress = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	for _, domain := range []string{"PROJECT", "WORLD", "ARTIFACT"} {
		t.Setenv("STUDIO_"+domain+"_SERVICE_TOKEN", strings.Repeat(strings.ToLower(domain[:1]), 32))
	}
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	scope := desktopconnection.RuntimeScope{StationID: f.connection.StationID, PublicOrigin: f.f.store.PublicOrigin(), EnvironmentRef: "dev"}
	configFile := writePublicConfig(t, options, scope)
	factory, err := NewConfiguredPublicRuntimeFactory(t.Context(), configFile, scope, publicDependencies(options))
	if err != nil {
		t.Fatal(err)
	}
	// Caller mutations after factory creation must not alter its boundary.
	options.Navigation[0] = BrowserNavigation{}
	options.TrustedIngress[0] = netip.MustParsePrefix("0.0.0.0/0")
	return factory, options.Gateway
}

// Actual production factory, Runtime, both public/private HTTPS handlers and
// PostgreSQL. Core/browser/release are explicit fixtures; directory is empty.
func TestPublicRuntimeAssemblyBothTLSAndSameConnection(t *testing.T) {
	f := newNativeTargetFixture(t)
	factory, _ := assembledFactory(t, f)
	cfg := assemblyConfig(t, f)
	var store *desktopconnection.Store
	var pool *pgxpool.Pool
	r, err := desktopconnection.OpenRuntimeWithPublic(t.Context(), cfg, "127.0.0.1:8000", func(ctx context.Context, p *pgxpool.Pool, scope desktopconnection.RuntimeScope) (*desktopconnection.Store, http.Handler, error) {
		var h http.Handler
		var e error
		store, h, e = factory(ctx, p, scope)
		pool = p
		return store, h, e
	})
	if err != nil {
		t.Fatal("actual assembly initialization")
	}
	defer r.Close()
	if len(f.core.calls) != 0 || r.PublicHandler() == nil || pool == f.f.pool {
		t.Fatal("constructor side effect or wrong ownership")
	}
	public := httptest.NewTLSServer(r.PublicHandler())
	defer public.Close()
	client := public.Client()
	client.Timeout = 5 * time.Second
	call := func(input *http.Request) (int, []byte) {
		t.Helper()
		request, e := http.NewRequest(input.Method, public.URL+input.URL.RequestURI(), input.Body)
		if e != nil {
			t.Fatal(e)
		}
		request.Host = "studio.example.invalid"
		request.Header = input.Header.Clone()
		request.ContentLength = input.ContentLength
		if input.ContentLength == 0 {
			request.Body = nil
		}
		request.Header.Set("X-Forwarded-For", "203.0.113.5")
		response, e := client.Do(request)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		raw, e := io.ReadAll(response.Body)
		if e != nil {
			t.Fatal(e)
		}
		return response.StatusCode, raw
	}
	create := f.f.create
	create.DeviceID = "assembly-fixture-device"
	create.IntentID = browserTestID()
	create.ScopeID = "workbuddy-b01-v1"
	code, raw := call(f.f.req("POST", ConnectionHTTPRoot, create))
	var connection desktopconnection.Connection
	if code != 201 || json.Unmarshal(raw, &connection) != nil || connection.ConfigSHA256 != nil {
		t.Fatal("assembled public create", code)
	}
	if current, e := store.CurrentContext(t.Context(), connection.ConnectionID); e != nil || current.Status != "active" {
		t.Fatal("returned Store disagrees", e)
	}
	registry, e := serviceidentity.New(pool, cfg.StationID, "studio")
	if e != nil {
		t.Fatal(e)
	}
	secret := serviceidentity.SecretPrefix + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{'c'}, 32))
	digest, _ := serviceidentity.DigestSecret(secret)
	if e = registry.Enroll(t.Context(), serviceidentity.Enrollment{KeyID: "assembly-core", Digest: digest, NotBefore: time.Now().Add(-time.Minute), ExpiresAt: time.Now().Add(time.Hour), Routes: []serviceidentity.Route{{Method: "POST", Path: desktopconnection.ContextPath}}}); e != nil {
		t.Fatal(e)
	}
	private := httptest.NewTLSServer(r.Server.Handler)
	defer private.Close()
	roots := x509.NewCertPool()
	roots.AddCert(private.Certificate())
	core, e := serviceidentity.NewClient(private.URL, "studio", roots, func() (string, string, error) { return "assembly-core", secret, nil })
	if e != nil {
		t.Fatal(e)
	}
	defer core.CloseIdleConnections()
	contextRead := func() desktopconnection.Context {
		t.Helper()
		raw, e := core.Call(t.Context(), desktopconnection.ContextPath, map[string]string{"station_id": cfg.StationID, "connection_id": connection.ConnectionID})
		if e != nil {
			t.Fatal("private TLS context", e)
		}
		var current desktopconnection.Context
		if json.Unmarshal(raw, &current) != nil {
			t.Fatal("private context decode")
		}
		return current
	}
	if current := contextRead(); current.Status != "active" || current.ConnectionID != connection.ConnectionID || current.OwnerUserID != connection.OwnerUserID {
		t.Fatal("private TLS used another Store")
	}
	metadata := f.f.req("GET", DesktopResourceMetadataRoot+connection.ConnectionID, nil)
	metadata.Header.Del("Cookie")
	metadata.Header.Del("X-CSRF-ID")
	metadata.Header.Del("X-CSRF-Token")
	if code, _ := call(metadata); code != 200 {
		t.Fatal("cold metadata", code)
	}
	deletion := f.f.req("DELETE", ConnectionHTTPRoot+"/"+connection.ConnectionID, struct{}{})
	deletion.Header.Set("If-Match", `"1"`)
	deleteCode, deleteRaw := call(deletion)
	if deleteCode != 202 {
		t.Fatal("assembled delete", deleteCode)
	}
	if current := contextRead(); current.Status != "deleted" || current.Revision != 2 || current.AuthorizationEpoch != 2 {
		t.Fatal("private TLS retained old public state")
	}
	var operation desktopconnection.Revocation
	if json.Unmarshal(deleteRaw, &operation) != nil || !browserID(operation.OperationID) {
		t.Fatal("delete operation missing")
	}
	if err := r.StartMaintenance(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		var state string
		if pool.QueryRow(t.Context(), `SELECT status FROM studio.desktop_credential_outbox WHERE operation_id=$1`, operation.OperationID).Scan(&state) != nil {
			t.Fatal("outbox query")
		}
		if state == "applied" {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("shared Core maintenance did not acknowledge original outbox")
		case <-time.After(20 * time.Millisecond):
		}
	}
	r.Close()
	if r.PublicHandler() != nil || pool.Ping(context.Background()) == nil || f.f.pool.Ping(t.Context()) != nil {
		t.Fatal("assembled lifecycle ownership")
	}
}

func TestPublicRuntimeAssemblyMissingInputFailsClosed(t *testing.T) {
	f := newNativeTargetFixture(t)
	factory, _ := assembledFactory(t, f)
	scope := desktopconnection.RuntimeScope{StationID: f.connection.StationID, PublicOrigin: f.f.store.PublicOrigin(), EnvironmentRef: "dev"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s, h, e := factory(ctx, f.f.pool, scope); s != nil || h != nil || e == nil {
		t.Fatal("cancelled construction published resources")
	}
	if os.Remove(f.path) != nil {
		t.Fatal("fixture removal")
	}
	if runtime, e := desktopconnection.OpenRuntimeWithPublic(t.Context(), assemblyConfig(t, f), "127.0.0.1:8000", factory); runtime != nil || e == nil {
		if runtime != nil {
			runtime.Close()
		}
		t.Fatal("missing targets published resources")
	}
	if len(f.core.calls) != 0 || f.f.pool.Ping(t.Context()) != nil {
		t.Fatal("failed factory called Core or closed borrowed pool")
	}
}
