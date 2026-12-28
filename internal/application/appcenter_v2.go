package application

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
)

// GetV2 attaches Studio-owned entry bindings to the Core lifecycle view.
func (a *AppCenter) GetV2(ctx context.Context, token string) Result {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return a.bindV2(ctx, token, a.proxyV2JSON(ctx, http.MethodGet, "/appcenter/v2/view", token, nil))
}

// RefreshV2 proxies POST /appcenter/v2/refresh to Station Core (10s coalesced).
func (a *AppCenter) RefreshV2(ctx context.Context, token string) Result {
	return a.proxyV2JSON(ctx, http.MethodPost, "/appcenter/v2/refresh", token, nil)
}

// SubmitV2 proxies POST /appcenter/v2/commands to Station Core.
func (a *AppCenter) SubmitV2(ctx context.Context, token string, rawBody []byte) Result {
	return a.proxyV2JSON(ctx, http.MethodPost, "/appcenter/v2/commands", token, rawBody)
}

// OpenEventsV2 opens the upstream Core SSE stream GET /appcenter/v2/events.
// Caller owns closing the returned http.Response.Body when err == nil.
func (a *AppCenter) OpenEventsV2(ctx context.Context, token string) (*http.Response, string, error) {
	id := uuid.Must(uuid.NewV7()).String()
	if a == nil || a.station == nil {
		return nil, id, http.ErrHandlerTimeout
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.station.base+"/appcenter/v2/events", nil)
	if err != nil {
		return nil, id, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Request-ID", id)
	req.Header.Set("Accept", "text/event-stream")
	// Use a client without a short Timeout so SSE stays open until ctx cancels.
	sseClient := &http.Client{Transport: a.station.client.Transport}
	resp, err := sseClient.Do(req)
	if err != nil {
		return nil, id, err
	}
	return resp, id, nil
}

func (a *AppCenter) proxyV2JSON(ctx context.Context, method, path, token string, body []byte) Result {
	id := uuid.Must(uuid.NewV7()).String()
	if a == nil || a.station == nil {
		return appCenterError(503, "APPCENTER_DEPENDENCY_UNAVAILABLE", id)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.station.base+path, reader)
	if err != nil {
		return appCenterError(503, "APPCENTER_DEPENDENCY_UNAVAILABLE", id)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Request-ID", id)
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.station.client.Do(req)
	if err != nil {
		return appCenterError(503, "APPCENTER_DEPENDENCY_UNAVAILABLE", id)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil || len(data) > 4<<20 {
		return appCenterError(503, "APPCENTER_LIMIT_EXCEEDED", id)
	}
	return Result{Status: resp.StatusCode, Data: data, RequestID: id}
}

func (a *AppCenter) UpdateLog(ctx context.Context, token, appID string) Result {
	return a.proxyV2JSON(ctx, http.MethodGet, "/appcenter/v2/logs?appId="+url.QueryEscape(appID), token, nil)
}

func (a *AppCenter) DatabaseAccess(ctx context.Context, token string, body []byte) Result {
	if body == nil {
		return a.proxyV2JSON(ctx, http.MethodGet, "/appcenter/v2/database-access", token, nil)
	}
	return a.proxyV2JSON(ctx, http.MethodPost, "/appcenter/v2/database-repair", token, body)
}

func (a *AppCenter) UpgradeV2(ctx context.Context, token, phase string, body []byte) Result {
	if phase != "preview" && phase != "status" {
		return appCenterError(400, "INVALID_ARGUMENT", ID())
	}
	return a.proxyV2JSON(ctx, http.MethodPost, "/appcenter/v2/upgrade-"+phase, token, body)
}
