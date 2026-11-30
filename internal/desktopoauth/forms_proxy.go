package desktopoauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const TokenPath = "/identity/desktop/oauth/token"
const RevokePath = "/identity/desktop/oauth/revoke"
const invalidFormField = "invalid_public_request"

type FormHandler struct {
	station, origin string
	core            ServiceCaller
	sources         *SourceKeys
}

func NewFormHandler(station, origin string, core ServiceCaller, sources *SourceKeys) (*FormHandler, error) {
	u, e := url.Parse(origin)
	if e != nil || u.Scheme != "https" || u.Host == "" || origin != "https://"+u.Host || u.User != nil || u.RawPath != "" || strings.ContainsAny(origin, "\\% \t\r\n?#") || strings.ToLower(u.Host) != u.Host || core == nil || core.Receiver() != "core" || sources == nil || sources.station != station {
		return nil, ErrInvalid
	}
	return &FormHandler{station, origin, core, sources}, nil
}
func boundedForm(contentType string, raw []byte, operation, origin string) (map[string]string, error) {
	media, params, e := mime.ParseMediaType(contentType)
	if e != nil || media != "application/x-www-form-urlencoded" || len(params) > 1 || strings.Count(contentType, ";") > 1 || len(raw) == 0 || len(raw) > maxBody {
		return nil, ErrInvalid
	}
	for k, v := range params {
		if k != "charset" || !strings.EqualFold(v, "utf-8") {
			return nil, ErrInvalid
		}
	}
	values, e := url.ParseQuery(string(raw))
	if e != nil {
		return nil, ErrInvalid
	}
	required := []string{"client_id", "token"}
	optional := map[string]bool{"token_type_hint": true}
	if operation == "token" {
		required = []string{"grant_type", "client_id", "code", "redirect_uri", "code_verifier", "resource"}
		optional = map[string]bool{}
	}
	allowed := map[string]bool{}
	for _, key := range required {
		allowed[key] = true
		if len(values[key]) != 1 || values[key][0] == "" {
			return nil, ErrInvalid
		}
	}
	for key := range optional {
		allowed[key] = true
	}
	out := map[string]string{}
	for key, v := range values {
		if !allowed[key] || len(v) != 1 || v[0] == "" {
			return nil, ErrInvalid
		}
		out[key] = v[0]
	}
	// Preserve unsupported grant types for Core's standard protocol response.
	// An invalid native resource is normalized instead of becoming another origin.
	if operation == "token" {
		id := strings.TrimPrefix(out["resource"], origin+"/mcp/desktop/")
		parsed, e := uuid.Parse(id)
		if e != nil || parsed.Version() != 7 || parsed.String() != id || out["resource"] != origin+"/mcp/desktop/"+id {
			return nil, ErrInvalid
		}
	}
	return out, nil
}
func (h *FormHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if (r.URL.Path != TokenPath && r.URL.Path != RevokePath) || r.URL.RawPath != "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline)
	source, e := h.sources.Key(r)
	if e != nil {
		failure(w, 503, "temporarily_unavailable")
		return
	}
	requestID, e := uuid.NewV7()
	if e != nil {
		failure(w, 503, "temporarily_unavailable")
		return
	}
	operation := "token"
	if r.URL.Path == RevokePath {
		operation = "revoke"
	}
	// Bounded raw bytes, no ParseForm merge with the URL query and no secret logs.
	var raw bytes.Buffer
	_, e = raw.ReadFrom(http.MaxBytesReader(w, r.Body, maxBody))
	invalid := e != nil || r.URL.RawQuery != "" || r.URL.ForceQuery || len(r.Header.Values("Content-Type")) != 1 || len(r.Header.Values("Content-Encoding")) != 0 || len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Origin")) > 1 || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != h.origin)
	form, parseErr := boundedForm(r.Header.Get("Content-Type"), raw.Bytes(), operation, h.origin)
	invalid = invalid || parseErr != nil
	if invalid {
		form = map[string]string{invalidFormField: "true"}
	}
	in := struct {
		RequestID string            `json:"request_id"`
		StationID string            `json:"station_id"`
		Form      map[string]string `json:"form"`
		Source    string            `json:"source_rate_key"`
	}{requestID.String(), h.station, form, source}
	encoded, e := json.Marshal(in)
	if e != nil || len(encoded) > maxBody {
		invalid = true
		in.Form = map[string]string{invalidFormField: "true"}
	}
	rawReply, e := h.core.Call(ctx, "/internal/identity/desktop-oauth/v1/"+operation, in)
	if e != nil {
		status := 503
		if errors.Is(e, serviceidentity.ErrRateLimited) {
			status = 429
		}
		failure(w, status, "temporarily_unavailable")
		return
	}
	status, body, e := formResponse(rawReply, operation)
	if e != nil {
		failure(w, 503, "temporarily_unavailable")
		return
	}
	if invalid && status != 429 && status != 503 {
		if status == 200 {
			failure(w, 503, "temporarily_unavailable")
			return
		}
		failure(w, 400, "invalid_request")
		return
	}
	writeJSON(w, status, body)
}

type nativeToken struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
	Scope       string `json:"scope"`
}

func formResponse(raw []byte, operation string) (int, any, error) {
	var envelope map[string]json.RawMessage
	if _, e := strictjson.ReadValue(bytes.NewReader(raw), maxBody); e != nil {
		return 0, nil, ErrUnavailable
	}
	if json.Unmarshal(raw, &envelope) != nil || len(envelope) != 3 || string(bytes.TrimSpace(envelope["redirect_uri"])) != "null" {
		return 0, nil, ErrUnavailable
	}
	var status int
	if json.Unmarshal(envelope["status"], &status) != nil {
		return 0, nil, ErrUnavailable
	}
	if status == 200 {
		if operation == "revoke" {
			var empty map[string]json.RawMessage
			if json.Unmarshal(envelope["body"], &empty) != nil || empty == nil || len(empty) != 0 {
				return 0, nil, ErrUnavailable
			}
			return 200, struct{}{}, nil
		}
		var token nativeToken
		if strictjson.Decode(bytes.NewReader(envelope["body"]), maxBody, &token) != nil || token.TokenType != "Bearer" || token.ExpiresIn < 1 || token.ExpiresIn > 28800 || token.Scope != "vf:mcp" {
			return 0, nil, ErrUnavailable
		}
		decoded, e := base64.RawURLEncoding.Strict().DecodeString(token.AccessToken)
		if e != nil || len(decoded) != 32 || base64.RawURLEncoding.EncodeToString(decoded) != token.AccessToken {
			return 0, nil, ErrUnavailable
		}
		return 200, token, nil
	}
	var p protocolError
	if strictjson.Decode(bytes.NewReader(envelope["body"]), maxBody, &p) != nil {
		return 0, nil, ErrUnavailable
	}
	if status == 400 && (p.Code == "invalid_request" || (operation == "token" && (p.Code == "invalid_grant" || p.Code == "unsupported_grant_type"))) {
		return status, protocolError{p.Code, "request is not supported"}, nil
	}
	if (status == 429 || status == 503) && p.Code == "temporarily_unavailable" {
		return status, protocolError{p.Code, "request could not be completed"}, nil
	}
	return 0, nil, ErrUnavailable
}
