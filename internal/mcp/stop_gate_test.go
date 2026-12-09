package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestGatewayStopGateAndTombstone(t *testing.T) {
	var hits atomic.Int32
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"ok":true}}`))
	}))
	defer downstream.Close()

	gw := NewGatewayWithClient(nil)
	gw.mu.Lock()
	gw.services["imagesr"] = ServiceRegistration{
		Domain:   "imagesr",
		AppID:    "image-sr",
		Endpoint: downstream.URL,
		Version:  "1.0.0",
		Tools:    []ToolDefinition{{Name: "imagesr.upscale", Description: "upscale"}},
	}
	gw.mu.Unlock()
	gw.RecordToolOwnership("imagesr.upscale", "image-sr")

	// 1. Mark app stopped -> CallTool must return 409 APP_STOPPED without hitting downstream.
	gw.SetAppDesiredState("image-sr", "stopped")
	if !gw.IsAppStopped("image-sr") {
		t.Fatal("expected IsAppStopped=true")
	}
	_, status, err := gw.CallTool(context.Background(), "imagesr.upscale", map[string]any{}, map[string]string{"X-Request-Id": "req-1"})
	if status != 409 || !errors.Is(err, ErrAppStopped) {
		t.Fatalf("expected 409 APP_STOPPED while registered, got %d %v", status, err)
	}
	if hits.Load() != 0 {
		t.Fatalf("stopped app downstream was called %d times", hits.Load())
	}

	// 2. Remove live etcd/service registration (Pod scaled to 0) -> tombstone still returns 409 APP_STOPPED (never 404).
	gw.mu.Lock()
	delete(gw.services, "imagesr")
	gw.mu.Unlock()
	_, status, err = gw.CallTool(context.Background(), "imagesr.upscale", map[string]any{}, map[string]string{"X-Request-Id": "req-2"})
	if status != 409 || !errors.Is(err, ErrAppStopped) {
		t.Fatalf("expected 409 APP_STOPPED from tombstone after unregister, got %d %v", status, err)
	}

	// 3. Resume app -> stop gate cleared.
	gw.SetAppDesiredState("image-sr", "running")
	if gw.IsAppStopped("image-sr") {
		t.Fatal("expected IsAppStopped=false after resume")
	}
}
