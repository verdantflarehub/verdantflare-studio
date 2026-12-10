package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// MCP credential actions accepted by the browser facade. Each maps to exactly
// one Core method and path; no other combination reaches Core.
const (
	MCPCredentialList   = "list"
	MCPCredentialCreate = "create"
	MCPCredentialRevoke = "revoke"
	MCPCredentialProbe  = "probe"
	MCPCredentialSecret = "secret"
	MCPCredentialDelete = "delete"
)

// MCPCredentialProbeResult is Core's verified probe answer for one owned credential.
type MCPCredentialProbeResult struct {
	CredentialID string `json:"credential_id"`
	ExpiresAt    string `json:"expires_at"`
}

// MCPCredentials uses only the fixed Core target and a server-owned browser
// session. The one-time secret is returned only to its same-origin UI handler.
func (s *Station) MCPCredentials(ctx context.Context, token, action, credentialID, key, revision, after string, body []byte) Result {
	if token == "" {
		return Error(401, "UNAUTHENTICATED")
	}
	path, method := "/identity/mcp-credentials/v1", ""
	switch action {
	case MCPCredentialList:
		if credentialID != "" || key != "" || revision != "" || (after != "" && !project.ValidID(after)) || len(body) != 0 {
			return Error(400, "INVALID_ARGUMENT")
		}
		q := url.Values{"limit": []string{"50"}}
		if after != "" {
			q.Set("after", after)
		}
		method, path = http.MethodGet, path+"?"+q.Encode()
	case MCPCredentialCreate:
		if credentialID != "" || revision != "" || after != "" || len(body) > 4096 || !json.Valid(body) {
			return Error(400, "INVALID_ARGUMENT")
		}
		method = http.MethodPost
	case MCPCredentialRevoke, MCPCredentialProbe, MCPCredentialSecret:
		if !project.ValidID(credentialID) || key != "" || after != "" || !bytes.Equal(body, []byte("{}")) || ((action == MCPCredentialProbe || action == MCPCredentialSecret) && revision != "") || (action == MCPCredentialRevoke && revision == "") {
			return Error(400, "INVALID_ARGUMENT")
		}
		method, path = http.MethodPost, path+"/"+credentialID+"/"+action
	case MCPCredentialDelete:
		if !project.ValidID(credentialID) || key != "" || revision == "" || after != "" || len(body) != 0 {
			return Error(400, "INVALID_ARGUMENT")
		}
		method, path = http.MethodDelete, path+"/"+credentialID
	default:
		return Error(405, "METHOD_NOT_ALLOWED")
	}
	var reader io.Reader = http.NoBody
	if method == http.MethodPost {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, reader)
	if err != nil {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	id := ID()
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Request-ID", id)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if revision != "" {
		req.Header.Set("If-Match", revision)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10+1))
	if err != nil || len(b) > 128<<10 || !json.Valid(b) {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	return Result{Status: resp.StatusCode, Data: b, RequestID: id}
}

// MCPCredentialProbe asks Core whether the caller's own credential is active.
// A Core 200 is accepted only for the same ID with a future expiry; anything
// else that is not a relayed client error fails closed with 503.
func (s *Station) MCPCredentialProbe(ctx context.Context, token, credentialID string) (MCPCredentialProbeResult, Result) {
	out := s.MCPCredentials(ctx, token, MCPCredentialProbe, credentialID, "", "", "", []byte("{}"))
	if out.Status != 200 {
		return MCPCredentialProbeResult{}, out
	}
	// Core owns the probe document; Studio needs only the verified ID and
	// expiry. Explicit negative validity markers fail closed.
	var core map[string]json.RawMessage
	if json.Unmarshal(out.Data, &core) != nil || core == nil {
		return MCPCredentialProbeResult{}, Error(503, "SERVICE_UNAVAILABLE")
	}
	var got MCPCredentialProbeResult
	if json.Unmarshal(core["credential_id"], &got.CredentialID) != nil || json.Unmarshal(core["expires_at"], &got.ExpiresAt) != nil || got.CredentialID != credentialID {
		return MCPCredentialProbeResult{}, Error(503, "SERVICE_UNAVAILABLE")
	}
	for _, flag := range []string{"ok", "valid", "active"} {
		if raw, ok := core[flag]; ok {
			var v bool
			if json.Unmarshal(raw, &v) != nil || !v {
				return MCPCredentialProbeResult{}, Error(503, "SERVICE_UNAVAILABLE")
			}
		}
	}
	if raw, ok := core["status"]; ok {
		var v string
		if json.Unmarshal(raw, &v) != nil || v != "active" {
			return MCPCredentialProbeResult{}, Error(503, "SERVICE_UNAVAILABLE")
		}
	}
	expires, err := time.Parse(time.RFC3339Nano, got.ExpiresAt)
	if err != nil || !expires.After(time.Now()) {
		return MCPCredentialProbeResult{}, Error(503, "SERVICE_UNAVAILABLE")
	}
	return got, out
}
