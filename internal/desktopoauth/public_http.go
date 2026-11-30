package desktopoauth

import (
	"net/http"
	pathpkg "path"
	"reflect"
	"strings"
)

// PublicHandlers contains already constructed adapters. This does not install
// default authorities, migrate a database, mount production routes or listen.
type PublicHandlers struct {
	Browser      *BrowserHTTPHandler
	OAuth        *OAuthBrowserHTTPHandler
	Registration *RegistrationHandler
	Forms        *FormHandler
	Connections  *ConnectionHTTPHandler
	MCP          *DesktopMCPHandler
	Content      *DesktopContentHandler
}

func sameCoreCaller(a, b ServiceCaller) bool {
	if a == nil || b == nil {
		return false
	}
	x, y := reflect.ValueOf(a), reflect.ValueOf(b)
	return x.Kind() == reflect.Pointer && !x.IsNil() && x == y
}

// NewPublicHTTPHandler binds all public adapters to the same runtime instances.
// Matching Station IDs alone cannot prove matching identity or persistence.
func NewPublicHTTPHandler(h PublicHandlers) (http.Handler, error) {
	if h.Browser == nil || h.OAuth == nil || h.Registration == nil || h.Forms == nil || h.Connections == nil || h.MCP == nil || h.Content == nil {
		return nil, ErrInvalid
	}
	if h.Browser.boundary == nil || h.OAuth.boundary == nil || h.Connections.boundary == nil || h.MCP.boundary == nil || h.Content.boundary == nil || h.Content.consumer == nil || h.MCP.desktop == nil {
		return nil, ErrInvalid
	}
	flows, sources, origin := h.Browser.flows, h.Browser.sources, h.Browser.boundary.origin
	if flows == nil || flows.core == nil || h.OAuth.service == nil || h.OAuth.service.core == nil || h.Connections.verifications == nil ||
		h.OAuth.flows != flows || h.Connections.flows != flows || h.MCP.flows != flows || h.Content.flows != flows ||
		h.OAuth.sources != sources || h.Connections.sources != sources || h.MCP.sources != sources || h.Content.sources != sources || h.Forms.sources != sources || h.Registration.sources != sources ||
		h.OAuth.boundary.origin != origin || h.Connections.boundary.origin != origin || h.MCP.boundary.origin != origin || h.Content.boundary.origin != origin || h.Forms.origin != origin ||
		h.OAuth.service.pool != flows.pool || !h.Connections.store.UsesRuntime(flows.pool, flows.core) ||
		h.Connections.verifications.ConnectionStore() != h.Connections.store || h.Content.consumer.ConnectionStore() != h.Connections.store ||
		h.Forms.station != flows.station || h.Registration.station != flows.station ||
		!sameCoreCaller(flows.core.core, h.OAuth.service.core.core) || !sameCoreCaller(flows.core.core, h.Forms.core) || !sameCoreCaller(flows.core.core, h.Registration.core) || !sameCoreCaller(flows.core.core, h.Content.consumer.CoreCaller()) {
		return nil, ErrInvalid
	}
	if target, ok := h.Browser.targets.(*OAuthBrowserTargets); ok {
		if target == nil || target.service != h.OAuth.service || target.connections != h.Connections.store {
			return nil, ErrInvalid
		}
	}
	if target, ok := h.Browser.targets.(*NativeBrowserTargets); ok {
		if target == nil || target.oauth == nil || target.native == nil || target.oauth.service != h.OAuth.service || target.oauth.connections != h.Connections.store || target.native.ConnectionStore() != h.Connections.store || h.Connections.native != target.native {
			return nil, ErrInvalid
		}
	} else if h.Connections.native != nil {
		return nil, ErrInvalid
	}
	mcp, err := NewPublicMCPHandler(h.MCP, h.Content)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r == nil || r.URL == nil {
			publicHTTPReject(w, 400)
			return
		}
		path := r.URL.Path
		clean := pathpkg.Clean(path)
		reserved := reservedPublicHTTPPath(path)
		if clean != path && (reserved || reservedPublicHTTPPath(clean)) {
			publicHTTPReject(w, 400)
			return
		}
		if reserved && !publicHTTPBoundary(origin, r) {
			publicHTTPReject(w, 400)
			return
		}
		switch {
		case publicHTTPNamespace(path, "/internal/identity"):
			publicHTTPReject(w, 404)
		case publicHTTPNamespace(path, "/identity/business-browser"):
			h.Browser.ServeHTTP(w, r)
		case publicHTTPNamespace(path, "/identity/desktop/oauth"):
			switch path {
			case RegistrationPath:
				h.Registration.ServeHTTP(w, r)
			case TokenPath, RevokePath:
				h.Forms.ServeHTTP(w, r)
			case OAuthAuthorizePath, OAuthConfirmationPath:
				h.OAuth.ServeHTTP(w, r)
			default:
				publicHTTPReject(w, 404)
			}
		case publicHTTPNamespace(path, "/studio/desktop-connections"):
			// Do not hand an unknown API version to the original application.
			if !publicHTTPNamespace(path, ConnectionHTTPRoot) && !publicHTTPNamespace(path, ConnectionHTTPV2Root) && !publicHTTPNamespace(path, NativeConnectionHTTPRoot) {
				publicHTTPReject(w, 404)
				return
			}
			h.Connections.ServeHTTP(w, r)
		case publicOAuthDecisionNamespace(path):
			h.OAuth.ServeHTTP(w, r)
		default:
			// Pass the original writer through: streaming aborts stay aborts.
			mcp.ServeHTTP(w, r)
		}
	}), nil
}

func publicHTTPNamespace(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

func publicOAuthDecisionNamespace(path string) bool {
	parts := strings.Split(path, "/")
	return len(parts) >= 4 && parts[1] == "connections" && parts[3] == "oauth"
}

func reservedPublicHTTPPath(path string) bool {
	return reservedPublicMCPPath(path) || publicOAuthDecisionNamespace(path) ||
		publicHTTPNamespace(path, "/identity/business-browser") || publicHTTPNamespace(path, "/identity/desktop/oauth") || publicHTTPNamespace(path, "/studio/desktop-connections")
}

func publicHTTPBoundary(origin string, r *http.Request) bool {
	return r.Host == strings.TrimPrefix(origin, "https://") && r.URL.RawPath == "" && r.URL.Fragment == "" && r.URL.Opaque == "" &&
		(len(r.Header.Values("Origin")) == 0 || (len(r.Header.Values("Origin")) == 1 && r.Header.Get("Origin") == origin))
}

func publicHTTPReject(w http.ResponseWriter, status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
}
