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

// LocalMembers has fixed Core routes; the browser cannot choose a target,
// organization or upstream credential. Activation intentionally has no actor.
func (s *Station) LocalMembers(ctx context.Context, token, method, id, action, key, revision, after string, body []byte) Result {
	path := "/identity/local-members/v1"
	if action == "activate" {
		if token != "" || method != http.MethodPost || id != "" || key != "" || revision != "" || after != "" {
			return Error(400, "INVALID_ARGUMENT")
		}
		path = "/identity/member-activation/v1"
	} else {
		if token == "" {
			return Error(401, "UNAUTHENTICATED")
		}
		if id != "" {
			if !project.ValidID(id) || (action != "activation" && action != "disable") || method != http.MethodPost {
				return Error(400, "INVALID_ARGUMENT")
			}
			path += "/" + id + "/" + action
		} else if action != "" {
			return Error(400, "INVALID_ARGUMENT")
		}
	}
	if method == http.MethodGet {
		if id != "" || action != "" || len(body) != 0 || (after != "" && !project.ValidID(after)) {
			return Error(400, "INVALID_ARGUMENT")
		}
		q := url.Values{"limit": []string{"50"}}
		if after != "" {
			q.Set("after", after)
		}
		path += "?" + q.Encode()
	} else if method != http.MethodPost || len(body) > 4096 || !json.Valid(body) || after != "" {
		return Error(400, "INVALID_ARGUMENT")
	}
	request, err := http.NewRequestWithContext(ctx, method, s.base+path, bytes.NewReader(body))
	if err != nil {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	requestID := ID()
	request.Header.Set("X-Request-ID", requestID)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
		if key != "" {
			request.Header.Set("Idempotency-Key", key)
		}
		if revision != "" {
			request.Header.Set("If-Match", revision)
		}
	}
	response, err := s.client.Do(request)
	if err != nil {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	defer response.Body.Close()
	if response.StatusCode >= 500 {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (128<<10)+1))
	if err != nil || len(data) > 128<<10 || !json.Valid(data) {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	return Result{Status: response.StatusCode, Data: data, RequestID: requestID}
}
