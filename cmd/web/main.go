package main

import (
	"context"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/frontend"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/appstatehints"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopoauth"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/transport/web"
)

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
func run() error {
	runCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listenerFailures := make(chan error, 2)
	reportListenerFailure := func(message string) {
		select {
		case listenerFailures <- errors.New(message):
		default:
		}
		stop()
	}
	webListen := env("STUDIO_LISTEN", "127.0.0.1:8000")
	identityConfig, err := desktopconnection.LoadRuntimeConfig(os.Getenv, webListen)
	if err != nil {
		return errors.New("Studio identity listener configuration invalid")
	}
	s, err := application.NewStation(env("STATION_CORE_URL", "http://127.0.0.1:5050"))
	if err != nil {
		return errors.New("Studio Station configuration invalid")
	}

	videoConfig := web.VideoConfig{URL: os.Getenv("STUDIO_VIDEO_URL"), Token: os.Getenv("STUDIO_VIDEO_TOKEN")}
	imageConfig := web.ImageConfig{URL: env("STUDIO_IMAGE_URL", "http://image-mcp-server.verdantflare-app.svc.cluster.local:8000"), Token: os.Getenv("STUDIO_IMAGE_TOKEN")}
	handler, webServer := web.NewServer(s, env("STUDIO_PUBLIC_ORIGIN", "http://127.0.0.1:8000"), frontend.Assets(), videoConfig)
	dashboards := application.NewDashboards(s, os.Getenv("STUDIO_DASHBOARD_REGISTRY"))
	defer dashboards.Shutdown()
	webServer.EnableDashboards(handler, dashboards)
	appCenter := application.NewAppCenter(s, os.Getenv("STUDIO_APPCENTER_PRESENTATION_REGISTRY")).WithDashboards(dashboards, os.Getenv("STUDIO_APPCENTER_DECLARATIONS_DIR")).WithPreinstalled(os.Getenv("STUDIO_PREINSTALLED_CONFIG")).WithSnapshotCache()
	appCenter.WithLegacy(os.Getenv("STUDIO_APPCENTER_LEGACY_REGISTRY"), webServer.LegacyBackends(imageConfig, videoConfig))
	webServer.EnableAppCenter(handler, appCenter)
	navigation := application.NewNavigation(s, os.Getenv("STUDIO_NAVIGATION_REGISTRY"), os.Getenv("STUDIO_DASHBOARD_REGISTRY"), webServer.NavigationPreferences(), webServer.NavigationKV()).WithDashboards(dashboards).WithAppCenter(appCenter)
	appCenter.WithNavigation(navigation)
	defer navigation.Shutdown()
	webServer.EnableNavigation(handler, navigation)
	preinstalled := application.NewPreinstalled(s, os.Getenv("STUDIO_PREINSTALLED_CONFIG"), webServer.PreinstalledStore())
	webServer.EnablePreinstalled(handler, preinstalled)

	webServer.EnableImage(handler, imageConfig)

	etcdRaw := env("ETCD_ENDPOINTS", "http://etcd.verdantflare-station.svc.cluster.local:2379")
	var etcdEndpoints []string
	for _, ep := range strings.Split(etcdRaw, ",") {
		if trimmed := strings.TrimSpace(ep); trimmed != "" {
			etcdEndpoints = append(etcdEndpoints, trimmed)
		}
	}

	var desktopGateway *mcp.Gateway
	if len(etcdEndpoints) > 0 {
		gw, err := mcp.NewGateway(etcdEndpoints)
		if err != nil {
			log.Printf("[MCP Gateway Warning] invalid or unavailable registry configuration")
		} else {
			ctx, cancel := context.WithCancel(runCtx)
			defer cancel()
			defer gw.Close()
			desktopGateway = gw
			// Mount the empty gateway before serving. A registry startup race must
			// recover without restarting Studio or replacing the handler pointer.
			webServer.SetMCPGateway(gw)
			appCenter.WithMCPGateway(gw)
			go func() {
				for ctx.Err() == nil {
					if err := gw.StartDiscovery(ctx); err == nil {
						log.Printf("[MCP Gateway] Registry discovery started")
						return
					}
					log.Printf("[MCP Gateway Warning] Registry unavailable; retrying discovery")
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
					}
				}
			}()
			if cli := gw.Client(); cli != nil {
				log.Printf("[Session] Connected to etcd for persistent sessions")
				webServer.SetEtcdClient(cli)
				navigation.SyncCatalog(ctx)
				appCenter.WatchOrganizations(appstatehints.NewOrganizationWatcher(ctx, cli, appCenter.InvalidateOrganization).Ensure)
			}
		}
	}

	publicConfigFile := os.Getenv("STUDIO_DESKTOP_PUBLIC_CONFIG_FILE")
	if publicConfigFile != "" && !identityConfig.Enabled {
		return errors.New("Studio desktop public runtime requires controlled identity listener")
	}
	var publicHandler http.Handler = handler
	if identityConfig.Enabled {
		var identityRuntime *desktopconnection.Runtime
		var initErr error
		if publicConfigFile != "" {
			if desktopGateway == nil {
				return errors.New("Studio desktop gateway unavailable")
			}
			scope := desktopconnection.RuntimeScope{StationID: identityConfig.StationID, PublicOrigin: identityConfig.PublicOrigin, EnvironmentRef: identityConfig.EnvironmentRef}
			factory, e := desktopoauth.NewConfiguredPublicRuntimeFactory(runCtx, publicConfigFile, scope, desktopoauth.PublicRuntimeDependencies{Gateway: desktopGateway, Management: handler, Logger: slog.Default()})
			if e != nil {
				return errors.New("Studio desktop public configuration unavailable")
			}
			identityRuntime, initErr = desktopconnection.OpenRuntimeWithPublic(runCtx, identityConfig, webListen, factory)
		} else {
			identityRuntime, initErr = desktopconnection.OpenRuntime(runCtx, identityConfig, webListen)
		}
		if initErr != nil {
			return errors.New("Studio identity initialization unavailable; check current migrations and controlled configuration")
		}
		defer identityRuntime.Close()
		if publicConfigFile != "" {
			publicHandler = identityRuntime.PublicHandler()
			if publicHandler == nil {
				return errors.New("Studio desktop public runtime unavailable")
			}
		}
		if startErr := identityRuntime.StartMaintenance(runCtx); startErr != nil {
			return errors.New("Studio identity maintenance initialization unavailable")
		}
		go func() { <-runCtx.Done(); _ = identityRuntime.Server.Close() }()
		go func() {
			if serveErr := identityRuntime.Server.ListenAndServeTLS("", ""); serveErr != nil && serveErr != http.ErrServerClosed {
				reportListenerFailure("Studio identity listener unavailable")
			}
		}()
	}
	if file := os.Getenv("STUDIO_MCP_OAUTH_CONFIG_FILE"); file != "" {
		site, closeSite, err := webServer.OpenSiteOAuth(file, publicHandler)
		if err != nil {
			return errors.New("Studio single-site OAuth configuration unavailable")
		}
		defer closeSite()
		publicHandler = site
	}
	server := &http.Server{
		Addr:              webListen,
		Handler:           publicHandler,
		ErrorLog:          web.NewHTTPErrorLog(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	servers := []*http.Server{server}
	if addr := os.Getenv("STUDIO_BLENDER_CONTENT_LISTEN"); addr != "" {
		content := &http.Server{Addr: addr, Handler: webServer.BlenderContentHandler(), ErrorLog: web.NewHTTPErrorLog(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Minute, WriteTimeout: 5 * time.Minute, IdleTimeout: 30 * time.Second}
		servers = append(servers, content)
		go func() {
			if err := content.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				reportListenerFailure("Studio content listener unavailable")
			}
		}()
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-runCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, current := range servers {
			if err := current.Shutdown(shutdownCtx); err != nil {
				_ = current.Close()
			}
		}
	}()
	serveErr := server.ListenAndServe()
	stop()
	<-shutdownDone
	select {
	case listenerErr := <-listenerFailures:
		return listenerErr
	default:
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return errors.New("Studio web listener unavailable")
	}
	return nil

}
