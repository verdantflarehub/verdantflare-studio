package application

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/google/uuid"
)

const maxAppSnapshotResponseBytes = 2 << 20 // 2 MiB

var appSnapshotIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// AppSnapshot forwards an authenticated admin read-only snapshot request to
// Station Core and protects against old-Core 404/405 version mismatch.
func (a *AppCenter) AppSnapshot(ctx context.Context, token, appID string) Result {
	id := uuid.Must(uuid.NewV7()).String()
	if !appSnapshotIDPattern.MatchString(appID) {
		return appCenterError(400, "INVALID_APP_ID", id)
	}
	if a == nil || a.station == nil {
		return appCenterError(503, "SNAPSHOT_UNAVAILABLE", id)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.station.base+"/api/v1/apps/"+appID+"/snapshot", nil)
	if err != nil {
		return appCenterError(503, "SNAPSHOT_UNAVAILABLE", id)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Request-ID", id)
	req.Header.Set("Accept", "application/json")

	resp, err := a.station.client.Do(req)
	if err != nil {
		return appCenterError(503, "SNAPSHOT_UNAVAILABLE", id)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAppSnapshotResponseBytes+1))
	if err != nil || len(body) > maxAppSnapshotResponseBytes {
		return appCenterError(502, "SNAPSHOT_INVALID_PAYLOAD", id)
	}

	if resp.StatusCode == http.StatusOK {
		if !json.Valid(body) {
			return appCenterError(502, "SNAPSHOT_INVALID_PAYLOAD", id)
		}
		return Result{Status: http.StatusOK, Data: body, RequestID: id}
	}

	var errPayload struct {
		Code string `json:"code"`
	}
	hasCode := json.Unmarshal(body, &errPayload) == nil && errPayload.Code != ""

	// Old Station Core without /api/v1/apps/:app_id/snapshot returns a generic
	// 404/405 without the APP_NOT_INSTALLED business code; map to 501.
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		if !hasCode || errPayload.Code != "APP_NOT_INSTALLED" {
			return appCenterError(http.StatusNotImplemented, "SNAPSHOT_UNSUPPORTED", id)
		}
		return Result{Status: http.StatusNotFound, Data: body, RequestID: id}
	}

	if hasCode && json.Valid(body) {
		return Result{Status: resp.StatusCode, Data: body, RequestID: id}
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return appCenterError(http.StatusUnauthorized, "UNAUTHENTICATED", id)
	case http.StatusForbidden:
		return appCenterError(http.StatusForbidden, "FORBIDDEN", id)
	case http.StatusBadRequest:
		return appCenterError(http.StatusBadRequest, "INVALID_REQUEST", id)
	case http.StatusConflict:
		return appCenterError(http.StatusConflict, "SNAPSHOT_BINDING_MISMATCH", id)
	case http.StatusNotImplemented:
		return appCenterError(http.StatusNotImplemented, "SNAPSHOT_UNSUPPORTED", id)
	case http.StatusBadGateway:
		return appCenterError(http.StatusBadGateway, "SNAPSHOT_INVALID_PAYLOAD", id)
	default:
		return appCenterError(http.StatusServiceUnavailable, "SNAPSHOT_UNAVAILABLE", id)
	}
}
