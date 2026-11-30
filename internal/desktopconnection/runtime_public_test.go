package desktopconnection

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRuntimePublicBoundaryAndClosedAccess(t *testing.T) {
	if _, err := OpenRuntimeWithPublic(t.Context(), RuntimeConfig{}, "127.0.0.1:8000", nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil factory fallback", err)
	}
	if _, err := OpenRuntimeWithPublic(t.Context(), RuntimeConfig{}, "127.0.0.1:8000", func(context.Context, *pgxpool.Pool, RuntimeScope) (*Store, http.Handler, error) {
		t.Error("disabled maintenance reached factory")
		return nil, nil, nil
	}); !errors.Is(err, ErrInvalid) {
		t.Fatal("public runtime accepted disabled maintenance", err)
	}
	if _, err := OpenRuntime(nil, RuntimeConfig{}, "127.0.0.1:8000"); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil context", err)
	}
	var r *Runtime
	if r.PublicHandler() != nil {
		t.Fatal("nil runtime handler")
	}
	r = &Runtime{publicHandler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}
	if r.PublicHandler() == nil {
		t.Fatal("ready handler missing")
	}
	r.Close()
	if r.PublicHandler() != nil {
		t.Fatal("closed runtime exposed handler")
	}
	var browser *browserFixture
	var handler http.HandlerFunc
	if runtimePresent(browser) || runtimePresent(handler) || runtimePresent(nil) {
		t.Fatal("typed nil accepted")
	}
}

func publicRuntimeTestConfig(t *testing.T, s *Store, pool *pgxpool.Pool) RuntimeConfig {
	t.Helper()
	server, ca, cert, key := maintenanceTLSFixture(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("constructor made external request") }))
	cfg := pool.Config().ConnConfig
	u := url.URL{Scheme: "postgres", Host: net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port))), Path: "/" + cfg.Database, User: url.UserPassword(cfg.User, cfg.Password), RawQuery: "sslmode=disable"}
	credential := filepath.Join(t.TempDir(), "service.json")
	raw, _ := json.Marshal(map[string]string{"key_id": "runtime-core", "secret": serviceidentity.SecretPrefix + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))})
	if os.WriteFile(credential, raw, 0600) != nil {
		t.Fatal("fixture service credential")
	}
	return RuntimeConfig{Enabled: true, Listen: maintenancePort(t), CertFile: cert, KeyFile: key, DatabaseURL: u.String(), StationID: s.station, PublicOrigin: s.origin, EnvironmentRef: s.environment, Maintenance: MaintenanceConfig{true, server.URL, ca, credential}}
}

func TestRuntimePublicOwnsOnePoolAndPrivateStore(t *testing.T) {
	s, browser, intent, borrowed, request := newFixture(t)
	c := publicRuntimeTestConfig(t, s, borrowed)
	var captured *Store
	var owned *pgxpool.Pool
	var core *serviceidentity.Client
	calls := 0
	public := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	r, err := OpenRuntimeWithPublic(t.Context(), c, "127.0.0.1:8000", func(ctx context.Context, pool *pgxpool.Pool, scope RuntimeScope) (*Store, http.Handler, error) {
		calls++
		if ctx.Err() != nil || (scope.StationID != s.station || scope.PublicOrigin != s.origin || scope.EnvironmentRef != s.environment || scope.Core == nil) || pool == borrowed {
			t.Fatal("wrong startup context or pool")
		}
		var err error
		captured, err = New(pool, scope.StationID, scope.PublicOrigin, scope.EnvironmentRef, browser, intent)
		owned = pool
		core = scope.Core
		return captured, public, err
	})
	if err != nil {
		t.Fatal("shared runtime initialization")
	}
	defer r.Close()
	private, ok := r.Server.Handler.(*ContextHandler)
	if !ok || private.store != captured || r.pool != owned || r.maintenance == nil || r.maintenance.core != core || r.PublicHandler() == nil || r.started || calls != 1 {
		t.Fatal("separate Store/pool or startup side effects")
	}
	connection, err := captured.Create(t.Context(), "browser-fixture", id(), request)
	if err != nil {
		t.Fatal(err)
	}
	current, err := private.store.CurrentContext(t.Context(), connection.ConnectionID)
	if err != nil || current.ConnectionID != connection.ConnectionID || current.Status != "active" {
		t.Fatal("private and public Store disagree", err)
	}
	r.Close()
	if r.PublicHandler() != nil || owned.Ping(context.Background()) == nil || borrowed.Ping(t.Context()) != nil {
		t.Fatal("runtime resource ownership")
	}
}

func TestRuntimePublicRejectsSubstitutionAndCleansPool(t *testing.T) {
	s, browser, intent, borrowed, _ := newFixture(t)
	c := publicRuntimeTestConfig(t, s, borrowed)
	for _, kind := range []string{"nil-store", "foreign-pool", "station", "origin", "environment", "browser", "intent", "handler", "typed-handler", "error", "panic", "cancelled"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var owned *pgxpool.Pool
			r, err := OpenRuntimeWithPublic(ctx, c, "127.0.0.1:8000", func(_ context.Context, pool *pgxpool.Pool, scope RuntimeScope) (*Store, http.Handler, error) {
				owned = pool
				store, e := New(pool, scope.StationID, scope.PublicOrigin, scope.EnvironmentRef, browser, intent)
				if e != nil {
					t.Fatal(e)
				}
				var handler http.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
				switch kind {
				case "nil-store":
					store = nil
				case "foreign-pool":
					store = s
				case "station":
					store.station = id()
				case "origin":
					store.origin = "https://other.example.invalid"
				case "environment":
					store.environment = "other"
				case "browser":
					var empty *browserFixture
					store.browser = empty
				case "intent":
					store.intents = nil
				case "handler":
					handler = nil
				case "typed-handler":
					var empty http.HandlerFunc
					handler = empty
				case "error":
					e = errors.New("private-dsn-service-secret")
				case "panic":
					panic("private-dsn-service-secret")
				case "cancelled":
					cancel()
				}
				return store, handler, e
			})
			if r != nil {
				r.Close()
				t.Fatal("partial runtime published")
			}
			if err == nil || strings.Contains(err.Error(), "private-dsn-service-secret") || owned == nil || owned.Ping(context.Background()) == nil || borrowed.Ping(t.Context()) != nil {
				t.Fatal("substitution accepted, leaked error or wrong pool cleanup")
			}
		})
	}
}
