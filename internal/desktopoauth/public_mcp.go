package desktopoauth

import (
	"net/http"
	pathpkg "path"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

// DesktopContentHandler selects exactly one original handler using a live Core
// classification. It never retries authentication in a different namespace.
type DesktopContentHandler struct {
	boundary   *BrowserBoundary
	flows      *BrowserFlowService
	sources    *SourceKeys
	consumer   *desktopconnection.CredentialConsumer
	business   http.Handler
	management http.Handler
}

func NewDesktopContentHandler(origin string, flows *BrowserFlowService, sources *SourceKeys, consumer *desktopconnection.CredentialConsumer, artifact *mcp.DesktopArtifact, management http.Handler) (*DesktopContentHandler, error) {
	b, err := NewBrowserBoundary(origin)
	if err != nil || flows == nil || sources == nil || consumer == nil || !artifact.UsesConsumer(consumer) || management == nil ||
		flows.station != sources.station || consumer.StationID() != flows.station || consumer.PublicOrigin() != origin {
		return nil, ErrInvalid
	}
	business, err := artifact.TransferHTTPHandler(consumer.ResolveContentRequest)
	if err != nil {
		return nil, err
	}
	return &DesktopContentHandler{b, flows, sources, consumer, business, management}, nil
}

func desktopContentBoundary(origin string, r *http.Request) bool {
	if r == nil || r.URL == nil || r.Host != strings.TrimPrefix(origin, "https://") || r.URL.RawPath != "" || r.URL.ForceQuery || r.URL.Fragment != "" || r.URL.Opaque != "" || len(r.TransferEncoding) != 0 {
		return false
	}
	if len(r.Header.Values("Origin")) > 0 && (len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != origin) {
		return false
	}
	for _, key := range []string{"Cookie", "Content-Encoding", "Range", "X-User-Id", "X-Organization-Id", "X-Organization-Admin", "X-Connection-Id", "X-VF-Include-NSFW", "Mcp-Session-Id"} {
		if len(r.Header.Values(key)) != 0 {
			return false
		}
	}
	scope, err := mcp.TransferScope(r.Method, r.URL.Path, r.URL.RawQuery)
	if err != nil || (len(r.Header.Values("X-Project-Id")) > 0 && (len(r.Header.Values("X-Project-Id")) != 1 || r.Header.Get("X-Project-Id") != scope)) {
		return false
	}
	return (r.Method == "GET" && r.ContentLength == 0) || (r.Method == "PUT" && r.ContentLength >= 0 && r.Body != nil)
}

func (h *DesktopContentHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !desktopContentBoundary(h.boundary.origin, r) {
		w.WriteHeader(400)
		return
	}
	token, ok := desktopMCPBearer(r)
	if !ok {
		w.WriteHeader(401)
		return
	}
	controller := http.NewResponseController(w)
	if controller.SetReadDeadline(time.Now().Add(10*time.Second)) != nil || controller.SetWriteDeadline(time.Now().Add(10*time.Second)) != nil {
		w.WriteHeader(503)
		return
	}
	source, err := h.sources.Key(r)
	if err == nil {
		err = h.flows.limitHTTP(r.Context(), source)
	}
	if err != nil {
		browserHTTPFailure(w, err)
		return
	}
	kind, err := h.consumer.ContentCredentialKind(r.Context(), token)
	if err != nil {
		status := 503
		switch err {
		case desktopconnection.ErrUnauthorized:
			status = 401
		case desktopconnection.ErrCredentialRateLimited:
			status = 429
			w.Header().Set("Retry-After", "1")
		}
		w.WriteHeader(status)
		return
	}
	if kind == "business_mcp" {
		h.business.ServeHTTP(w, r)
		return
	}
	if kind == "management" {
		h.management.ServeHTTP(w, r)
		return
	}
	w.WriteHeader(503)
}

// NewPublicMCPHandler composes existing handlers without starting a listener or
// mounting any private identity route. The management handler is also the
// legacy application fallback, exactly as supplied by controlled construction.
func NewPublicMCPHandler(desktop *DesktopMCPHandler, content *DesktopContentHandler) (http.Handler, error) {
	if desktop == nil || content == nil || desktop.desktop.CredentialConsumer() != content.consumer || desktop.flows != content.flows || desktop.sources != content.sources || desktop.boundary.origin != content.boundary.origin {
		return nil, ErrInvalid
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		// Never send a spelling that another router could canonicalize into a
		// reserved route to that router. Reject aliases rather than rewriting.
		clean := pathpkg.Clean(path)
		if clean != path && reservedPublicMCPPath(clean) {
			w.WriteHeader(400)
			return
		}
		switch {
		case path == "/internal/identity" || strings.HasPrefix(path, "/internal/identity/"):
			w.WriteHeader(404)
		case path == "/v2/artifacts" || strings.HasPrefix(path, "/v2/artifacts/"):
			content.ServeHTTP(w, r)
		case path == "/mcp/desktop" || strings.HasPrefix(path, "/mcp/") || path == "/.well-known/oauth-protected-resource" || strings.HasPrefix(path, "/.well-known/oauth-protected-resource/") || path == "/.well-known/oauth-authorization-server" || strings.HasPrefix(path, "/.well-known/oauth-authorization-server/"):
			desktop.ServeHTTP(w, r)
		case path == "/mcp" && r.URL.RawPath != "":
			w.WriteHeader(400)
		default:
			content.management.ServeHTTP(w, r)
		}
	}), nil
}

func reservedPublicMCPPath(path string) bool {
	for _, root := range []string{"/internal/identity", "/v2/artifacts", "/mcp", "/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}
