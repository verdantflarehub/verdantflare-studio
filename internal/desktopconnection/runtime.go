package desktopconnection

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
)

type RuntimeConfig struct {
	Enabled                                              bool
	Listen, CertFile, KeyFile                            string
	DatabaseURL, StationID, PublicOrigin, EnvironmentRef string
	Maintenance                                          MaintenanceConfig
}

// LoadRuntimeConfig only enables a listener when all explicit identity options
// are supplied. Existing installations have no new database or socket behavior.
func LoadRuntimeConfig(getenv func(string) string, webListen string) (RuntimeConfig, error) {
	var c RuntimeConfig
	if getenv == nil {
		return c, ErrInvalid
	}
	var maintenanceErr error
	c.Maintenance, maintenanceErr = loadMaintenanceConfig(getenv)
	if maintenanceErr != nil {
		return RuntimeConfig{}, ErrInvalid
	}
	c.Listen = getenv("STUDIO_IDENTITY_LISTEN_ADDR")
	c.CertFile = getenv("STUDIO_IDENTITY_TLS_CERT_FILE")
	c.KeyFile = getenv("STUDIO_IDENTITY_TLS_KEY_FILE")
	if c.Listen == "" && c.CertFile == "" && c.KeyFile == "" {
		if c.Maintenance.Enabled {
			return RuntimeConfig{}, ErrInvalid
		}
		return c, nil
	}
	c.Enabled = true
	c.DatabaseURL = getenv("STUDIO_DATABASE_URL")
	c.StationID = getenv("STATION_ID")
	c.PublicOrigin = getenv("STUDIO_PUBLIC_ORIGIN")
	c.EnvironmentRef = getenv("STUDIO_IDENTITY_ENVIRONMENT_REF")
	if e := c.validate(webListen); e != nil {
		return RuntimeConfig{}, e
	}
	return c, nil
}
func listenPort(addr string) (int, bool) {
	h, p, e := net.SplitHostPort(addr)
	n, parse := strconv.Atoi(p)
	return n, e == nil && parse == nil && h != "" && n > 0 && n <= 65535 && strconv.Itoa(n) == p
}
func (c RuntimeConfig) validate(webListen string) error {
	port, ok := listenPort(c.Listen)
	webPort, webOK := listenPort(webListen)
	u, e := url.Parse(c.DatabaseURL)
	if c.Maintenance.validate() != nil || !c.Enabled || !ok || !webOK || port == webPort || !filepath.IsAbs(c.CertFile) || !filepath.IsAbs(c.KeyFile) || c.CertFile == c.KeyFile || e != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" || !validID(c.StationID) || !validOrigin(c.PublicOrigin) || !reference.MatchString(c.EnvironmentRef) {
		return errors.New("invalid Studio identity listener configuration")
	}
	return nil
}

type Runtime struct {
	Server          *http.Server
	pool            *pgxpool.Pool
	maintenance     *runtimeMaintenance
	publicHandler   http.Handler
	mu              sync.Mutex
	closed, started bool
	cancel          context.CancelFunc
	done            chan struct{}
	closeOnce       sync.Once
}

// OpenRuntime prepares but NEVER starts the listener. It checks current schema,
// not migrations.Apply, and attaches no administrator or public browser routes.
func OpenRuntime(ctx context.Context, c RuntimeConfig, webListen string) (*Runtime, error) {
	return openRuntime(ctx, c, webListen, nil)
}

// RuntimeScope deliberately excludes the database DSN and TLS file locations.
type RuntimeScope struct {
	StationID, PublicOrigin, EnvironmentRef string
	Core                                    *serviceidentity.Client
}

// PublicRuntimeFactory only borrows the Runtime-owned pool. It must construct
// inert handlers, not start listeners, migrate data or close shared resources.
type PublicRuntimeFactory func(context.Context, *pgxpool.Pool, RuntimeScope) (*Store, http.Handler, error)

func OpenRuntimeWithPublic(ctx context.Context, c RuntimeConfig, webListen string, factory PublicRuntimeFactory) (*Runtime, error) {
	if factory == nil || !c.Maintenance.Enabled {
		return nil, ErrInvalid
	}
	return openRuntime(ctx, c, webListen, factory)
}

func runtimePresent(value any) bool {
	if value == nil {
		return false
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return !v.IsNil()
	default:
		return true
	}
}

func (r *Runtime) PublicHandler() http.Handler {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	return r.publicHandler
}

func openRuntime(ctx context.Context, c RuntimeConfig, webListen string, factory PublicRuntimeFactory) (*Runtime, error) {
	if ctx == nil || ctx.Err() != nil {
		return nil, ErrInvalid
	}
	if e := c.validate(webListen); e != nil {
		return nil, e
	}
	certificate, e := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if e != nil {
		return nil, errors.New("Studio identity TLS configuration unavailable")
	}
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pool, e := pgxpool.New(startup, c.DatabaseURL)
	if e != nil {
		return nil, errors.New("Studio identity database configuration invalid")
	}
	constructed := false
	var core *serviceidentity.Client
	defer func() {
		if !constructed {
			if core != nil {
				core.CloseIdleConnections()
			}
			pool.Close()
		}
	}()
	fail := func() (*Runtime, error) {
		return nil, errors.New("Studio identity initialization unavailable; check current migrations and controlled configuration")
	}
	if pool.Ping(startup) != nil || migrations.Check(startup, pool) != nil {
		return fail()
	}
	if c.Maintenance.Enabled {
		core, e = newMaintenanceCore(c.Maintenance)
		if e != nil {
			return fail()
		}
	}
	registry, e := serviceidentity.New(pool, c.StationID, "studio")
	if e != nil {
		return fail()
	}
	var store *Store
	var public http.Handler
	if factory == nil {
		store, e = New(pool, c.StationID, c.PublicOrigin, c.EnvironmentRef, nil, nil)
	} else {
		store, public, e = constructPublicRuntime(factory, startup, pool, RuntimeScope{c.StationID, c.PublicOrigin, c.EnvironmentRef, core})
		if store == nil || store.pool != pool || store.station != c.StationID || store.origin != c.PublicOrigin || store.environment != c.EnvironmentRef || !runtimePresent(store.browser) || !store.hasCreationAuthority() || !runtimePresent(public) {
			return fail()
		}
	}
	if e != nil || startup.Err() != nil {
		return fail()
	}
	handler, e := NewContextHandler(registry, store)
	if e != nil {
		return fail()
	}
	server := &http.Server{Addr: c.Listen, Handler: handler, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}}, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	server.BaseContext = func(net.Listener) context.Context { return ctx }
	var maintenance *runtimeMaintenance
	if c.Maintenance.Enabled {
		maintenance, e = bindRuntimeMaintenance(store, core)
		if e != nil {
			return fail()
		}
	}
	if startup.Err() != nil {
		return fail()
	}
	constructed = true
	return &Runtime{Server: server, pool: pool, maintenance: maintenance, publicHandler: public}, nil
}

func constructPublicRuntime(factory PublicRuntimeFactory, ctx context.Context, pool *pgxpool.Pool, scope RuntimeScope) (store *Store, handler http.Handler, err error) {
	defer func() {
		if recover() != nil {
			store, handler, err = nil, nil, ErrUnavailable
		}
	}()
	return factory(ctx, pool, scope)
}
func (r *Runtime) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		cancel, done := r.cancel, r.done
		r.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if r.Server != nil {
			_ = r.Server.Close()
		}
		if done != nil {
			<-done
		}
		if r.maintenance != nil && r.maintenance.core != nil {
			r.maintenance.core.CloseIdleConnections()
		}
		if r.pool != nil {
			r.pool.Close()
		}
	})
}
