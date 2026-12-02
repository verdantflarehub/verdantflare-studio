package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// MCPCredentials uses only the fixed Core target and a server-owned browser
// session. The one-time secret is returned only to its same-origin UI handler.
func (s *Station) MCPCredentials(ctx context.Context, token, method, credentialID, key, revision, after string, body []byte) Result {
	if token == "" {
		return Error(401, "UNAUTHENTICATED")
	}
	path := "/identity/mcp-credentials/v1"
	if method == http.MethodGet {
		if credentialID != "" || (after != "" && !project.ValidID(after)) || len(body) != 0 {
			return Error(400, "INVALID_ARGUMENT")
		}
		q := url.Values{"limit": []string{"50"}}
		if after != "" {
			q.Set("after", after)
		}
		path += "?" + q.Encode()
	} else if method == http.MethodPost {
		if credentialID != "" {
			if !project.ValidID(credentialID) {
				return Error(400, "INVALID_ARGUMENT")
			}
			path += "/" + credentialID + "/revoke"
		}
		if len(body) > 4096 || !json.Valid(body) {
			return Error(400, "INVALID_ARGUMENT")
		}
	} else {
		return Error(405, "METHOD_NOT_ALLOWED")
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, bytes.NewReader(body))
	if err != nil {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	id := ID()
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Request-ID", id)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		if revision != "" {
			req.Header.Set("If-Match", revision)
		}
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
