package desktopoauth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const ConnectionHTTPRoot = "/studio/desktop-connections/v1"

// A bounded page may legitimately exceed the OAuth 16 KiB response limit.
// Keep the whole page atomic; an overflow never becomes an empty/truncated 200.
type connectionHTTPResponse struct {
	*browserHTTPResponse
	failed bool
}

func newConnectionHTTPResponse() *connectionHTTPResponse {
	return &connectionHTTPResponse{newBrowserHTTPResponse(), false}
}
func (b *connectionHTTPResponse) Write(p []byte) (int, error) {
	if b.body.Len()+len(p) > 256<<10 {
		b.failed = true
		return 0, ErrUnavailable
	}
	if b.status == 0 {
		b.status = 200
	}
	return b.body.Write(p)
}

// This adapter exposes durable connection facts, not a desktop verification
// verdict. Verification batches/projections and installer Bearer consumption
// must be implemented before the full production contract is mounted.
type ConnectionHTTPHandler struct {
	boundary      *BrowserBoundary
	store         *desktopconnection.Store
	flows         *BrowserFlowService
	sources       *SourceKeys
	logger        *slog.Logger
	native        *desktopconnection.NativeConnections
	verifications *desktopconnection.VerificationStore
}

func NewConnectionHTTPHandler(origin string, store *desktopconnection.Store, flows *BrowserFlowService, sources *SourceKeys, logger *slog.Logger) (*ConnectionHTTPHandler, error) {
	b, e := NewBrowserBoundary(origin)
	if e != nil || store == nil || store.PublicOrigin() != origin || flows == nil || flows.station != store.StationID() || sources == nil || sources.station != store.StationID() || logger == nil {
		return nil, ErrInvalid
	}
	return &ConnectionHTTPHandler{boundary: b, store: store, flows: flows, sources: sources, logger: logger}, nil
}

type connectionHTTPError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
	Retryable bool   `json:"retryable"`
}

func connectionHTTPFailure(w http.ResponseWriter, requestID string, e error) {
	status, code, message, retry := 503, "DEPENDENCY_UNAVAILABLE", "request could not be completed", true
	switch {
	case errors.Is(e, ErrBrowserRateLimited):
		status, code, message = 429, "RATE_LIMITED", "request limit exceeded"
	case errors.Is(e, desktopconnection.ErrInvalid), errors.Is(e, ErrInvalid):
		status, code, message, retry = 400, "INVALID_REQUEST", "request is not supported", false
	case errors.Is(e, desktopconnection.ErrUnauthorized):
		status, code, message, retry = 401, "BUSINESS_LOGIN_REQUIRED", "business login required", false
	case errors.Is(e, desktopconnection.ErrForbidden), errors.Is(e, ErrBrowserDenied):
		status, code, message, retry = 403, "REQUEST_DENIED", "request not accepted", false
	case errors.Is(e, desktopconnection.ErrPreparationExpired):
		status, code, message, retry = 410, "PREPARATION_EXPIRED", "connection preparation expired", false
	case errors.Is(e, desktopconnection.ErrNotFound):
		status, code, message, retry = 404, "CONNECTION_NOT_FOUND", "record not found", false
	case errors.Is(e, desktopconnection.ErrExists):
		status, code, message, retry = 409, "CONNECTION_EXISTS", "connection target exists", false
	case errors.Is(e, desktopconnection.ErrIdempotency):
		status, code, message, retry = 409, "IDEMPOTENCY_CONFLICT", "request key already used", false
	case errors.Is(e, desktopconnection.ErrRevision):
		status, code, message, retry = 412, "REVISION_MISMATCH", "connection revision changed", false
	case errors.Is(e, desktopconnection.ErrVerificationStale):
		status, code, message, retry = 409, "VERIFICATION_STALE", "new verification required", false
	case errors.Is(e, desktopconnection.ErrObservationLimit):
		status, code, message, retry = 409, "OBSERVATION_LIMIT", "verification evidence limit reached", false
	}
	writeJSON(w, status, connectionHTTPError{code, message, requestID, retry})
}

func connectionHTTPRoute(path string) (operation, id, methods string) {
	if path == ConnectionHTTPRoot {
		return "collection", "", "GET, POST"
	}
	parts := strings.Split(strings.TrimPrefix(path, ConnectionHTTPRoot+"/"), "/")
	if len(parts) == 1 && browserID(parts[0]) && path == ConnectionHTTPRoot+"/"+parts[0] {
		return "connection", parts[0], "GET, PATCH, DELETE"
	}
	if len(parts) == 2 && parts[0] == "revocations" && browserID(parts[1]) && path == ConnectionHTTPRoot+"/revocations/"+parts[1] {
		return "revocation", parts[1], "GET"
	}
	return "", "", ""
}

func connectionKey(r *http.Request) (string, error) {
	if len(r.Header.Values("Idempotency-Key")) != 1 {
		return "", ErrInvalid
	}
	key := r.Header.Get("Idempotency-Key")
	id, e := uuid.Parse(key)
	if e != nil || id.String() != key || (id.Version() != 4 && id.Version() != 7) {
		return "", ErrInvalid
	}
	return key, nil
}

func connectionRevision(r *http.Request) (int64, error) {
	if len(r.Header.Values("If-Match")) != 1 {
		return 0, ErrInvalid
	}
	raw := r.Header.Get("If-Match")
	if len(raw) < 3 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return 0, ErrInvalid
	}
	value := raw[1 : len(raw)-1]
	n, e := strconv.ParseInt(value, 10, 64)
	if e != nil || n < 1 || strconv.FormatInt(n, 10) != value {
		return 0, ErrInvalid
	}
	return n, nil
}

// Read and mutation checks are separate. No synthetic method change is used to
// bypass the POST-only business-browser boundary. Both use the real CSRF row.
func (h *ConnectionHTTPHandler) proof(ctx context.Context, r *http.Request) error {
	if len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Content-Encoding")) != 0 || len(r.Header.Values("X-CSRF-ID")) != 1 || !browserID(r.Header.Get("X-CSRF-ID")) || len(r.Header.Values("X-CSRF-Token")) != 1 || !browserSecret(r.Header.Get("X-CSRF-Token")) || csrfCookieCount(r) > 4 {
		return ErrBrowserDenied
	}
	if r.Method == "GET" {
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || len(r.Header.Values("Content-Type")) != 0 || len(r.Header.Values("Origin")) > 1 || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != h.boundary.origin) || len(r.Header.Values("Sec-Fetch-Site")) != 1 || r.Header.Get("Sec-Fetch-Site") != "same-origin" || len(r.Header.Values("Sec-Fetch-Dest")) != 1 || r.Header.Get("Sec-Fetch-Dest") != "empty" || len(r.Header.Values("Sec-Fetch-Mode")) != 1 || (r.Header.Get("Sec-Fetch-Mode") != "same-origin" && r.Header.Get("Sec-Fetch-Mode") != "cors") {
			return ErrBrowserDenied
		}
	} else if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != h.boundary.origin || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" || r.URL.RawQuery != "" || r.URL.ForceQuery || len(r.Header.Values("Sec-Fetch-Site")) > 1 || (r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin") {
		return ErrBrowserDenied
	}
	id, proof := r.Header.Get("X-CSRF-ID"), r.Header.Get("X-CSRF-Token")
	binding, e := strictBrowserCookie(r, browserCSRFCookiePrefix+id)
	if e != nil || binding == proof {
		return ErrBrowserDenied
	}
	_, e = h.flows.CheckCSRF(ctx, BrowserCSRFProof{id, binding, proof})
	return e
}

func connectionPageQuery(raw string) (string, int, error) {
	if len(raw) > 1024 {
		return "", 0, ErrInvalid
	}
	q, e := url.ParseQuery(raw)
	if e != nil || len(q) > 2 {
		return "", 0, ErrInvalid
	}
	limit := 20
	for key, values := range q {
		if len(values) != 1 || (key != "limit" && key != "cursor") {
			return "", 0, ErrInvalid
		}
	}
	if value, exists := q["limit"]; exists {
		limit, e = strconv.Atoi(value[0])
		if e != nil || limit < 1 || limit > 100 || strconv.Itoa(limit) != value[0] {
			return "", 0, ErrInvalid
		}
	}
	if len(q.Get("cursor")) > 512 {
		return "", 0, ErrInvalid
	}
	return q.Get("cursor"), limit, nil
}

func (h *ConnectionHTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	response := newConnectionHTTPResponse()
	requestID, _ := flowID()
	op := "unknown"
	defer func() {
		if recover() != nil || response.failed {
			response = newConnectionHTTPResponse()
			connectionHTTPFailure(response, requestID, ErrUnavailable)
		}
		response.header.Set("Cache-Control", "no-store")
		response.header.Set("Referrer-Policy", "no-referrer")
		response.header.Set("X-Content-Type-Options", "nosniff")
		response.header.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		if response.status == 0 {
			response.status = 503
		}
		h.logger.LogAttrs(context.Background(), slog.LevelInfo, "desktop connection request", slog.String("operation", op), slog.Int("status", response.status))
		for k, values := range response.header {
			for _, v := range values {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(response.status)
		_, _ = w.Write(response.body.Bytes())
	}()
	if requestID == "" || r == nil || r.URL == nil || r.URL.RawPath != "" || r.Host != strings.TrimPrefix(h.boundary.origin, "https://") {
		connectionHTTPFailure(response, requestID, ErrBrowserDenied)
		return
	}
	version := 1
	routePath := r.URL.Path
	if publicHTTPNamespace(routePath, ConnectionHTTPV2Root) {
		version = 2
		routePath = ConnectionHTTPRoot + strings.TrimPrefix(routePath, ConnectionHTTPV2Root)
	}
	operation, id, methods := connectionHTTPRoute(routePath)
	if version == 2 && operation == "collection" {
		methods = "GET"
	}
	if r.URL.Path == NativeConnectionHTTPRoot {
		operation, id, methods = "native-create", "", "POST"
	}
	if r.URL.Path == NativeConnectionHTTPRoot+"/preparations" {
		operation, id, methods = "native-preparation", "", "POST"
	}
	verificationID := ""
	if operation == "" {
		operation, id, verificationID = verificationHTTPRoute(routePath)
		if operation != "" {
			methods = "POST"
		}
	}
	if operation == "" {
		response.WriteHeader(404)
		return
	}
	op = operation
	if !strings.Contains(", "+methods+", ", ", "+r.Method+", ") {
		response.Header().Set("Allow", methods)
		response.WriteHeader(405)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline)
	source, e := h.sources.Key(r)
	if e == nil {
		e = h.flows.limitHTTP(ctx, source)
	}
	if e != nil {
		connectionHTTPFailure(response, requestID, e)
		return
	}
	if e = h.proof(ctx, r); e != nil {
		connectionHTTPFailure(response, requestID, e)
		return
	}
	if operation == "native-create" || operation == "native-preparation" {
		h.nativeRequest(ctx, response, r, requestID, operation)
		return
	}
	session, e := h.boundary.BusinessCookie(r)
	if e != nil {
		connectionHTTPFailure(response, requestID, desktopconnection.ErrUnauthorized)
		return
	}
	if version == 1 && id != "" {
		mode, err := h.store.OwnedConnectionMode(ctx, session, id, operation == "revocation")
		if err != nil && !errors.Is(err, desktopconnection.ErrNotFound) {
			connectionHTTPFailure(response, requestID, err)
			return
		}
		if mode == desktopconnection.NativeMCP {
			writeJSON(response, 409, connectionHTTPError{"CLIENT_UPGRADE_REQUIRED", "connection requires version 2", requestID, false})
			return
		}
	}
	if operation == "verification" || operation == "observation" {
		h.verificationRequest(ctx, response, r, requestID, operation, id, verificationID, session)
		return
	}
	if r.Method == "GET" {
		h.read(ctx, response, r, requestID, operation, id, session)
		return
	}
	key, e := connectionKey(r)
	if e != nil {
		connectionHTTPFailure(response, requestID, e)
		return
	}
	var revision int64
	if r.Method == "POST" {
		if len(r.Header.Values("If-Match")) != 0 {
			connectionHTTPFailure(response, requestID, ErrInvalid)
			return
		}
	} else {
		if len(r.Header.Values("If-Match")) == 0 {
			writeJSON(response, 428, connectionHTTPError{"REVISION_REQUIRED", "connection revision required", requestID, false})
			return
		}
		revision, e = connectionRevision(r)
		if e != nil {
			connectionHTTPFailure(response, requestID, e)
			return
		}
	}
	switch r.Method {
	case "POST":
		var input desktopconnection.CreateRequest
		if strictjson.Decode(r.Body, maxBody, &input) != nil {
			connectionHTTPFailure(response, requestID, ErrInvalid)
			return
		}
		out, e := h.store.Create(ctx, session, key, input)
		if errors.Is(e, desktopconnection.ErrExists) {
			ref, re := h.store.ExistingTarget(ctx, session, input)
			if re != nil && !errors.Is(re, desktopconnection.ErrNotFound) {
				connectionHTTPFailure(response, requestID, re)
				return
			}
			writeJSON(response, 409, struct {
				connectionHTTPError
				ConnectionID string `json:"connection_id,omitempty"`
			}{connectionHTTPError{"CONNECTION_EXISTS", "connection target exists", requestID, false}, ref})
			return
		}
		if e != nil {
			connectionHTTPFailure(response, requestID, e)
			return
		}
		h.connectionVersion(response, 201, out, version)
	case "PATCH":
		var input desktopconnection.UpdateRequest
		if strictjson.Decode(r.Body, maxBody, &input) != nil {
			connectionHTTPFailure(response, requestID, ErrInvalid)
			return
		}
		out, e := h.store.Update(ctx, session, key, id, revision, input)
		if e != nil {
			connectionHTTPFailure(response, requestID, e)
			return
		}
		h.connectionVersion(response, 200, out, version)
	case "DELETE":
		var input struct{}
		if strictjson.Decode(r.Body, maxBody, &input) != nil {
			connectionHTTPFailure(response, requestID, ErrInvalid)
			return
		}
		out, e := h.store.Delete(ctx, session, key, id, revision)
		if e != nil {
			connectionHTTPFailure(response, requestID, e)
			return
		}
		response.Header().Set("ETag", `"`+strconv.FormatInt(out.Revision, 10)+`"`)
		writeJSON(response, 202, struct {
			SchemaVersion int `json:"schema_version"`
			desktopconnection.Revocation
		}{version, out})
	}
}

func (h *ConnectionHTTPHandler) connection(w http.ResponseWriter, status int, out desktopconnection.Connection) {
	h.connectionVersion(w, status, out, 1)
}
func (h *ConnectionHTTPHandler) connectionVersion(w http.ResponseWriter, status int, out desktopconnection.Connection, version int) {
	if version == 2 {
		w.Header().Set("ETag", `"`+strconv.FormatInt(out.Revision, 10)+`"`)
		writeJSON(w, status, struct {
			SchemaVersion int `json:"schema_version"`
			connectionV2
			MCPResource string `json:"mcp_resource"`
		}{2, projectConnectionV2(out), h.store.PublicOrigin() + "/mcp/desktop/" + out.ConnectionID})
		return
	}
	w.Header().Set("ETag", `"`+strconv.FormatInt(out.Revision, 10)+`"`)
	writeJSON(w, status, struct {
		SchemaVersion int `json:"schema_version"`
		desktopconnection.Connection
	}{1, out})
}

func (h *ConnectionHTTPHandler) read(ctx context.Context, w http.ResponseWriter, r *http.Request, requestID, op, id, session string) {
	if r.URL.ForceQuery || (op != "collection" && r.URL.RawQuery != "") {
		connectionHTTPFailure(w, requestID, ErrInvalid)
		return
	}
	all := publicHTTPNamespace(r.URL.Path, ConnectionHTTPV2Root)
	version := 1
	if all {
		version = 2
	}
	switch op {
	case "collection":
		cursor, limit, e := connectionPageQuery(r.URL.RawQuery)
		if e != nil {
			connectionHTTPFailure(w, requestID, e)
			return
		}
		if h.verifications != nil {
			var out desktopconnection.MaterialProjectionPage
			if all {
				out, e = h.verifications.ListAllProjections(ctx, session, cursor, limit)
			} else {
				out, e = h.verifications.ListProjections(ctx, session, cursor, limit)
			}
			if e != nil {
				connectionHTTPFailure(w, requestID, e)
				return
			}
			if all {
				items := make([]materialProjectionV2, 0, len(out.Items))
				for _, c := range out.Items {
					items = append(items, projectMaterialV2(c))
				}
				writeJSON(w, 200, struct {
					SchemaVersion int                    `json:"schema_version"`
					Items         []materialProjectionV2 `json:"items"`
					NextCursor    string                 `json:"next_cursor"`
				}{2, items, out.NextCursor})
				return
			}
			writeJSON(w, 200, struct {
				SchemaVersion int `json:"schema_version"`
				desktopconnection.MaterialProjectionPage
			}{1, out})
			return
		}
		var out desktopconnection.ConnectionPage
		if all {
			out, e = h.store.ListAll(ctx, session, cursor, limit)
		} else {
			out, e = h.store.List(ctx, session, cursor, limit)
		}
		if e != nil {
			connectionHTTPFailure(w, requestID, e)
			return
		}
		if all {
			items := make([]connectionV2, 0, len(out.Items))
			for _, c := range out.Items {
				items = append(items, projectConnectionV2(c))
			}
			writeJSON(w, 200, struct {
				SchemaVersion int            `json:"schema_version"`
				Items         []connectionV2 `json:"items"`
				NextCursor    string         `json:"next_cursor"`
			}{2, items, out.NextCursor})
			return
		}
		writeJSON(w, 200, struct {
			SchemaVersion int `json:"schema_version"`
			desktopconnection.ConnectionPage
		}{1, out})
	case "connection":
		if h.verifications != nil {
			out, e := h.verifications.Projection(ctx, session, id)
			if e != nil {
				connectionHTTPFailure(w, requestID, e)
				return
			}
			if all {
				w.Header().Set("ETag", `"`+strconv.FormatInt(out.Revision, 10)+`"`)
				writeJSON(w, 200, struct {
					SchemaVersion int `json:"schema_version"`
					materialProjectionV2
					MCPResource string `json:"mcp_resource"`
				}{2, projectMaterialV2(out), h.store.PublicOrigin() + "/mcp/desktop/" + out.ConnectionID})
				return
			}
			w.Header().Set("ETag", `"`+strconv.FormatInt(out.Revision, 10)+`"`)
			writeJSON(w, 200, struct {
				SchemaVersion int `json:"schema_version"`
				desktopconnection.MaterialProjection
				MCPResource string `json:"mcp_resource"`
			}{1, out, h.store.PublicOrigin() + "/mcp/desktop/" + out.ConnectionID})
			return
		}
		out, e := h.store.Get(ctx, session, id)
		if e != nil {
			connectionHTTPFailure(w, requestID, e)
			return
		}
		if all {
			h.connectionVersion(w, 200, out, 2)
			return
		}
		w.Header().Set("ETag", `"`+strconv.FormatInt(out.Revision, 10)+`"`)
		writeJSON(w, 200, struct {
			SchemaVersion int `json:"schema_version"`
			desktopconnection.Connection
			MCPResource string `json:"mcp_resource"`
		}{1, out, h.store.PublicOrigin() + "/mcp/desktop/" + out.ConnectionID})
	case "revocation":
		out, e := h.store.GetRevocation(ctx, session, id)
		if e != nil {
			connectionHTTPFailure(w, requestID, e)
			return
		}
		writeJSON(w, 200, struct {
			SchemaVersion int `json:"schema_version"`
			desktopconnection.RevocationState
		}{version, out})
	}
}

var _ http.Handler = (*ConnectionHTTPHandler)(nil)
