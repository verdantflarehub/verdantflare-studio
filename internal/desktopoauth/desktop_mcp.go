package desktopoauth

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcprpc"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

const DesktopMCPRoot = "/mcp/desktop/"
const DesktopResourceMetadataRoot = "/.well-known/oauth-protected-resource/mcp/desktop/"
const DesktopAuthorizationMetadataPath = "/.well-known/oauth-authorization-server/identity/desktop/oauth"

// DesktopMCPHandler is inert until the complete runtime explicitly mounts it.
// Its credential resolver is owned by the real business dispatcher, not the
// legacy management authenticator. Metadata never queries a connection record.
type DesktopMCPHandler struct {
	boundary *BrowserBoundary
	flows    *BrowserFlowService
	sources  *SourceKeys
	desktop  DesktopMCPDispatcher
}

// Implemented by mcp.Desktop in the runtime. Test doubles are explicit peers;
// this is controlled construction, never a user-selectable resolver.
type DesktopMCPDispatcher interface {
	StationID() string
	PublicOrigin() string
	CredentialConsumer() *desktopconnection.CredentialConsumer
	Resolve(context.Context, string, string, string) (*desktopconnection.CredentialAuthorization, error)
	Check(context.Context, mcp.DesktopArtifactIdentity, *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error)
	Tools(context.Context, mcp.DesktopArtifactIdentity) ([]mcp.ToolDefinition, error)
	Call(context.Context, mcp.DesktopArtifactIdentity, string, []byte) (any, int, error)
}

func NewDesktopMCPHandler(origin string, flows *BrowserFlowService, sources *SourceKeys, desktop DesktopMCPDispatcher) (*DesktopMCPHandler, error) {
	b, e := NewBrowserBoundary(origin)
	if e != nil || flows == nil || sources == nil || desktop == nil || flows.station != sources.station || desktop.StationID() != flows.station || desktop.PublicOrigin() != origin {
		return nil, ErrInvalid
	}
	return &DesktopMCPHandler{b, flows, sources, desktop}, nil
}

func desktopMCPConnection(path, prefix string) (string, bool) {
	id := strings.TrimPrefix(path, prefix)
	return id, path == prefix+id && strings.HasPrefix(path, prefix) && browserID(id)
}
func desktopMCPBoundary(origin string, r *http.Request) bool {
	if r == nil || r.URL == nil || r.Host != strings.TrimPrefix(origin, "https://") || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.Fragment != "" || r.URL.Opaque != "" {
		return false
	}
	if len(r.Header.Values("Origin")) > 0 && (len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != origin) {
		return false
	}
	for _, key := range []string{"Cookie", "Content-Encoding", "X-User-Id", "X-Organization-Id", "X-Connection-Id", "X-Project-Id", "X-VF-Include-NSFW", "Mcp-Session-Id"} {
		if len(r.Header.Values(key)) != 0 {
			return false
		}
	}
	return true
}
func desktopMCPBearer(r *http.Request) (string, bool) {
	header := r.Header.Get("Authorization")
	if len(r.Header.Values("Authorization")) != 1 || !strings.HasPrefix(header, "Bearer ") {
		return "", false
	}
	token := strings.TrimPrefix(header, "Bearer ")
	if len(token) < 1 || len(token) > 4096 {
		return "", false
	}
	for _, b := range []byte(token) {
		if b < 33 || b > 126 {
			return "", false
		}
	}
	return token, true
}

func (h *DesktopMCPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	var empty mcprpc.Request
	if !desktopMCPBoundary(h.boundary.origin, r) {
		mcprpc.Error(w, empty, 403, -32000, "Request denied")
		return
	}
	connection, business := desktopMCPConnection(r.URL.Path, DesktopMCPRoot)
	metadataConnection, resourceMetadata := desktopMCPConnection(r.URL.Path, DesktopResourceMetadataRoot)
	authorizationMetadata := r.URL.Path == DesktopAuthorizationMetadataPath
	if !business && !resourceMetadata && !authorizationMetadata {
		w.WriteHeader(404)
		return
	}
	method := "GET"
	if business {
		method = "POST"
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		w.WriteHeader(405)
		return
	}
	id, e := uuid.NewV7()
	if e != nil {
		mcprpc.Error(w, empty, 503, -32603, "Service unavailable")
		return
	}
	requestID := id.String()
	w.Header().Set("X-Request-Id", requestID)
	controller := http.NewResponseController(w)
	if controller.SetReadDeadline(time.Now().Add(10*time.Second)) != nil || controller.SetWriteDeadline(time.Now().Add(10*time.Second)) != nil {
		mcprpc.Error(w, empty, 503, -32603, "Service unavailable")
		return
	}
	source, e := h.sources.Key(r)
	if e == nil {
		e = h.flows.limitHTTP(r.Context(), source)
	}
	if e != nil {
		desktopMCPFailure(w, empty, e)
		return
	}
	issuer := h.boundary.origin + "/identity/desktop/oauth"
	if !business {
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || len(r.Header.Values("Authorization")) != 0 {
			mcprpc.Error(w, empty, 400, -32600, "Invalid request")
			return
		}
		if resourceMetadata {
			writeJSON(w, 200, map[string]any{"resource": h.boundary.origin + DesktopMCPRoot + metadataConnection, "authorization_servers": []string{issuer}, "bearer_methods_supported": []string{"header"}, "scopes_supported": []string{"vf:mcp"}})
		} else {
			writeJSON(w, 200, map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "registration_endpoint": issuer + "/register", "revocation_endpoint": issuer + "/revoke", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code"}, "token_endpoint_auth_methods_supported": []string{"none"}, "revocation_endpoint_auth_methods_supported": []string{"none"}, "code_challenge_methods_supported": []string{"S256"}, "scopes_supported": []string{"vf:mcp"}})
		}
		return
	}
	challenge := `Bearer resource_metadata="` + h.boundary.origin + DesktopResourceMetadataRoot + connection + `", scope="vf:mcp"`
	fail := func(request mcprpc.Request, e error) int {
		if errors.Is(e, desktopconnection.ErrUnauthorized) {
			w.Header().Set("WWW-Authenticate", challenge)
		}
		return desktopMCPFailure(w, request, e)
	}
	token, ok := desktopMCPBearer(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", challenge)
		mcprpc.Error(w, empty, 401, -32000, "Business authorization required")
		return
	}
	if len(r.Header.Values("X-VF-MCP-Tool-Names")) != 0 {
		mcprpc.Error(w, empty, 400, -32602, "Unsupported tool-name profile")
		return
	}
	if len(r.Header.Values("MCP-Protocol-Version")) > 0 && (len(r.Header.Values("MCP-Protocol-Version")) != 1 || (r.Header.Get("MCP-Protocol-Version") != "2025-03-26" && r.Header.Get("MCP-Protocol-Version") != "2025-06-18")) {
		mcprpc.Error(w, empty, 400, -32602, "Unsupported protocol version")
		return
	}
	mt, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || mt != "application/json" || len(r.Header.Values("Content-Type")) != 1 || r.ContentLength > mcprpc.MaxBytes {
		mcprpc.Error(w, empty, 400, -32600, "Invalid request")
		return
	}
	var first *desktopconnection.CredentialAuthorization
	resolve := func(ctx context.Context) (*desktopconnection.CredentialAuthorization, error) {
		a, e := h.desktop.Resolve(ctx, token, connection, requestID)
		if e != nil {
			return nil, e
		}
		if a == nil || a.Principal().RequestID != requestID || (first != nil && !first.SameRequestBinding(a)) {
			return nil, desktopconnection.ErrForbidden
		}
		if first == nil {
			first = a
		}
		return a, nil
	}
	// Authenticate before touching the body. Error replies never drain an
	// unauthenticated stream or forward its token to an application service.
	if _, e = resolve(r.Context()); e != nil {
		if errors.Is(e, desktopconnection.ErrUnauthorized) {
			w.Header().Set("WWW-Authenticate", challenge)
		}
		fail(empty, e)
		return
	}
	request, e := mcprpc.Decode(r.Body)
	if e != nil {
		mcprpc.Error(w, empty, 400, -32700, "Invalid JSON-RPC request")
		return
	}
	// Reading may take longer than the initial dispatch lease. Fresh resolve
	// keeps the ORIGINAL request context and binding for all later checks.
	if _, e = h.desktop.Check(r.Context(), resolve, first); e != nil {
		fail(request, e)
		return
	}
	deadline := time.Now().Add(mcp.ImageFaceSwapTimeout + 5*time.Second)
	if controller.SetReadDeadline(time.Time{}) != nil || controller.SetWriteDeadline(deadline) != nil {
		mcprpc.Error(w, request, 503, -32603, "Service unavailable")
		return
	}
	modern, valid := mcp.DirectoryVersion(r.Header.Values(mcp.DirectoryHeader))
	if !valid {
		mcprpc.Error(w, request, 400, -32602, "Unsupported directory version")
		return
	}
	if mcprpc.CommonWithInstructions(w, request, "verdantflare-desktop", "0.1.0", "Use the installed VF skills and explicit project context. Channel setup is managed in VF administration.") {
		return
	}
	switch request.Method {
	case "tools/list":
		if len(request.ID) == 0 {
			mcprpc.Error(w, request, 400, -32600, "Request ID required")
			return
		}
		tools, e := h.desktop.Tools(r.Context(), resolve)
		if e != nil {
			fail(request, e)
			return
		}
		mcprpc.Result(w, request, map[string]any{"tools": mcp.BusinessDirectory(mcp.WithDirectorMarker(tools), modern)})
	case "tools/call":
		name, args, raw, e := request.Call()
		if e != nil {
			mcprpc.Error(w, request, 400, -32602, "Invalid tool parameters")
			return
		}
		if mcp.IsBusinessAlias(name) {
			tools, err := h.desktop.Tools(r.Context(), resolve)
			if err != nil {
				fail(request, err)
				return
			}
			name = mcp.ResolveBusinessName(name, tools)
			if name == "" {
				mcprpc.Error(w, request, 403, -32602, "Tool unavailable")
				return
			}
		}
		if field := mcp.BudgetControlField(name, args); field != "" {
			mcprpc.Error(w, request, 400, -32602, mcp.UnsupportedControl(field).Error())
			return
		}
		size := len(args)
		usage := mcp.DirectorMarker(request.Params, name, args)
		if len(args) != size {
			raw, e = json.Marshal(args)
			if e != nil {
				mcprpc.Error(w, request, 400, -32602, "Invalid tool parameters")
				return
			}
		}
		result, status, e := usage.DispatchProject(name, args, func(op string, data map[string]any) (any, int, error) {
			if _, auto := args["vf_destination"]; auto && name == "project.create" {
				b, err := json.Marshal(data)
				if err != nil {
					return nil, 400, project.ErrInvalid
				}
				return h.desktop.Call(r.Context(), resolve, op, b)
			}
			return h.desktop.Call(r.Context(), resolve, name, raw)
		})
		defer func() { usage.Record(r.Context(), first.Principal(), name, status) }()
		if e != nil {
			status = fail(request, e)
			return
		}
		if status != 200 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
		}
		mcprpc.Result(w, request, result)
	default:
		mcprpc.Error(w, request, 404, -32601, "Method not found")
	}
}

func desktopMCPFailure(w http.ResponseWriter, r mcprpc.Request, e error) int {
	status, code, message := 503, -32603, "Service unavailable"
	switch {
	case errors.Is(e, desktopconnection.ErrUnauthorized):
		status, code, message = 401, -32000, "Business authorization required"
	case errors.Is(e, desktopconnection.ErrForbidden), errors.Is(e, desktopconnection.ErrNotFound), errors.Is(e, project.ErrForbidden), errors.Is(e, project.ErrNotFound):
		status, code, message = 403, -32000, "Request denied"
	case errors.Is(e, desktopconnection.ErrInvalid), errors.Is(e, project.ErrInvalid):
		status, code, message = 400, -32602, "Invalid tool parameters"
	case errors.Is(e, ErrBrowserRateLimited), errors.Is(e, desktopconnection.ErrCredentialRateLimited):
		status, code, message = 429, -32000, "Request limit exceeded"
	case errors.Is(e, project.ErrIdempotency), errors.Is(e, project.ErrConflict), errors.Is(e, project.ErrNotReady):
		status, code, message = 409, -32000, "Operation state conflict"
	}
	if status == 429 {
		w.Header().Set("Retry-After", "1")
	}
	mcprpc.Error(w, r, status, code, message)
	return status
}
