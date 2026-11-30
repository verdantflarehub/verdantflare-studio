package desktopoauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const RegistrationPath = "/identity/desktop/oauth/register"
const internalRegistrationPath = "/internal/identity/desktop-oauth/v1/register"
const maxBody = 16 << 10
const invalidMetadata = `{"invalid_public_request":true}`

// ServiceCaller is implemented in production by the fixed-authority TLS
// serviceidentity.Client. It never receives the public HTTP request or headers.
type ServiceCaller interface {
	Receiver() string
	Call(context.Context, string, any) ([]byte, error)
}

type RegistrationHandler struct {
	station string
	core    ServiceCaller
	sources *SourceKeys
}

func NewRegistrationHandler(station string, core ServiceCaller, sources *SourceKeys) (*RegistrationHandler, error) {
	if sources == nil || sources.station != station || core == nil || core.Receiver() != "core" {
		return nil, ErrInvalid
	}
	return &RegistrationHandler{station, core, sources}, nil
}

type registerRequest struct {
	RequestID     string          `json:"request_id"`
	StationID     string          `json:"station_id"`
	Metadata      json.RawMessage `json:"metadata"`
	SourceRateKey string          `json:"source_rate_key"`
}
type protocolError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	if status == 429 {
		w.Header().Set("Retry-After", "60")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func failure(w http.ResponseWriter, status int, code string) {
	description := "request could not be completed"
	if code == "invalid_request" {
		description = "request is not supported"
	}
	if code == "invalid_redirect_uri" {
		description = "redirect_uri is not supported; use 127.0.0.1 loopback"
	}
	writeJSON(w, status, protocolError{code, description})
}

func (h *RegistrationHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path != RegistrationPath || r.URL.RawPath != "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	// A context deadline alone cannot interrupt a slow incoming request body.
	// Real HTTP servers support these per-request socket deadlines. Recorder
	// tests have no sockets and return ErrNotSupported.
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline)
	source, e := h.sources.Key(r)
	if e != nil {
		failure(w, 503, "temporarily_unavailable")
		return
	}
	id, e := uuid.NewV7()
	if e != nil {
		failure(w, 503, "temporarily_unavailable")
		return
	}
	raw, parseErr := strictjson.ReadValue(r.Body, maxBody)
	invalid := parseErr != nil || r.URL.RawQuery != "" || r.URL.ForceQuery ||
		len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" ||
		len(r.Header.Values("Content-Encoding")) != 0
	if !invalid {
		var value any
		invalid = json.Unmarshal(raw, &value) != nil || hasNull(value)
	}
	if invalid {
		raw = []byte(invalidMetadata)
	}
	in := registerRequest{id.String(), h.station, raw, source}
	encoded, e := json.Marshal(in)
	if e != nil || len(encoded) > maxBody {
		invalid = true
		in.Metadata = json.RawMessage(invalidMetadata)
	}
	// Invalid public JSON still consumes Core's shared source quota. Do not
	// forward syntactically invalid JSON inside the service envelope.
	out, e := h.core.Call(ctx, internalRegistrationPath, in)
	if e != nil {
		status := 503
		if errors.Is(e, serviceidentity.ErrRateLimited) {
			status = 429
		}
		failure(w, status, "temporarily_unavailable")
		return
	}
	status, body, e := registrationResponse(out)
	if e != nil {
		failure(w, 503, "temporarily_unavailable")
		return
	}
	if invalid && status != 429 && status != 503 {
		if status == 201 {
			failure(w, 503, "temporarily_unavailable")
			return
		}
		failure(w, 400, "invalid_request")
		return
	}
	writeJSON(w, status, body)
}

type registeredClient struct {
	Name          string   `json:"client_name,omitempty"`
	RedirectURIs  []string `json:"redirect_uris"`
	GrantTypes    []string `json:"grant_types"`
	ResponseTypes []string `json:"response_types"`
	AuthMethod    string   `json:"token_endpoint_auth_method"`
	Scope         string   `json:"scope"`
	ClientID      string   `json:"client_id"`
	IssuedAt      int64    `json:"client_id_issued_at"`
}

func loopback(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != "/oauth/callback" {
		return false
	}
	port, e := strconv.Atoi(u.Port())
	return e == nil && port > 0 && port <= 65535 && strconv.Itoa(port) == u.Port() && raw == "http://127.0.0.1:"+u.Port()+"/oauth/callback"
}

// Never forward unknown JSON fields, service headers, redirects or arbitrary
// error descriptions. In particular the register endpoint cannot return tokens.
func registrationResponse(raw []byte) (int, any, error) {
	if _, e := strictjson.ReadValue(bytes.NewReader(raw), maxBody); e != nil {
		return 0, nil, ErrUnavailable
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil || len(envelope) != 3 ||
		string(bytes.TrimSpace(envelope["redirect_uri"])) != "null" {
		return 0, nil, ErrUnavailable
	}
	var status int
	if json.Unmarshal(envelope["status"], &status) != nil {
		return 0, nil, ErrUnavailable
	}
	if status == 201 {
		var c registeredClient
		if strictjson.Decode(bytes.NewReader(envelope["body"]), maxBody, &c) != nil {
			return 0, nil, ErrUnavailable
		}
		id, e := base64.RawURLEncoding.DecodeString(c.ClientID)
		if e != nil || len(id) != 32 || base64.RawURLEncoding.EncodeToString(id) != c.ClientID || c.IssuedAt <= 0 ||
			len(c.RedirectURIs) != 1 || !loopback(c.RedirectURIs[0]) || c.AuthMethod != "none" || c.Scope != "vf:mcp" ||
			len(c.GrantTypes) != 1 || c.GrantTypes[0] != "authorization_code" || len(c.ResponseTypes) != 1 || c.ResponseTypes[0] != "code" || len(c.Name) > 128 {
			return 0, nil, ErrUnavailable
		}
		for _, b := range []byte(c.Name) {
			if b < 32 || b > 126 {
				return 0, nil, ErrUnavailable
			}
		}
		return status, c, nil
	}
	var p protocolError
	if strictjson.Decode(bytes.NewReader(envelope["body"]), maxBody, &p) != nil {
		return 0, nil, ErrUnavailable
	}
	if status == 400 && (p.Code == "invalid_request" || p.Code == "invalid_redirect_uri") {
		p.Description = "request is not supported"
		if p.Code == "invalid_redirect_uri" {
			p.Description = "redirect_uri is not supported; use 127.0.0.1 loopback"
		}
		return status, p, nil
	}
	if (status == 429 || status == 503) && p.Code == "temporarily_unavailable" {
		return status, protocolError{p.Code, "request could not be completed"}, nil
	}
	return 0, nil, ErrUnavailable
}

// Core's closed service envelope rejects null at every depth. Normalize these
// invalid public values before transport so they cannot bypass source quotas.
func hasNull(value any) bool {
	if value == nil {
		return true
	}
	switch v := value.(type) {
	case map[string]any:
		for _, x := range v {
			if hasNull(x) {
				return true
			}
		}
	case []any:
		for _, x := range v {
			if hasNull(x) {
				return true
			}
		}
	}
	return false
}
