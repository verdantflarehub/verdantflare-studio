package application

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAppCenterAppSnapshotForwardingAndVersionMismatch(t *testing.T) {
	var statusToReturn int
	var bodyToReturn string
	var gotAuth, gotReqID, gotPath string

	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotReqID = r.Header.Get("X-Request-ID")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusToReturn)
		_, _ = w.Write([]byte(bodyToReturn))
	}))
	defer core.Close()

	st := &Station{base: core.URL, client: core.Client()}
	ac := NewAppCenter(st, "")

	// 1. 200 OK pass-through
	statusToReturn = http.StatusOK
	bodyToReturn = `{"schemaVersion":1,"app":"chatgpt","category":"channel"}`
	res := ac.AppSnapshot(context.Background(), "tok-123", "chatgpt")
	if res.Status != 200 || gotAuth != "Bearer tok-123" || gotReqID == "" || gotPath != "/api/v1/apps/chatgpt/snapshot" {
		t.Fatalf("unexpected 200 forward result: status=%d path=%s auth=%s", res.Status, gotPath, gotAuth)
	}

	// 2. Old Core generic 404 (without APP_NOT_INSTALLED) -> 501 SNAPSHOT_UNSUPPORTED
	statusToReturn = http.StatusNotFound
	bodyToReturn = `{"code":"NOT_FOUND","message":"route not found"}`
	res = ac.AppSnapshot(context.Background(), "tok-123", "chatgpt")
	var errObj struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(res.Data, &errObj)
	if res.Status != http.StatusNotImplemented || errObj.Code != "SNAPSHOT_UNSUPPORTED" {
		t.Fatalf("expected 501 SNAPSHOT_UNSUPPORTED for old Core 404, got %d / %s", res.Status, string(res.Data))
	}

	// 3. New Core business 404 APP_NOT_INSTALLED -> preserved as 404 APP_NOT_INSTALLED
	statusToReturn = http.StatusNotFound
	bodyToReturn = `{"code":"APP_NOT_INSTALLED","message":"Application is not installed"}`
	res = ac.AppSnapshot(context.Background(), "tok-123", "missing-app")
	_ = json.Unmarshal(res.Data, &errObj)
	if res.Status != http.StatusNotFound || errObj.Code != "APP_NOT_INSTALLED" {
		t.Fatalf("expected 404 APP_NOT_INSTALLED preserved, got %d / %s", res.Status, string(res.Data))
	}

	// 4. Core 501 SNAPSHOT_UNSUPPORTED (e.g. old Runtime Unimplemented) -> preserved as 501 SNAPSHOT_UNSUPPORTED
	statusToReturn = http.StatusNotImplemented
	bodyToReturn = `{"code":"SNAPSHOT_UNSUPPORTED","message":"Runtime does not support application snapshots"}`
	res = ac.AppSnapshot(context.Background(), "tok-123", "chatgpt")
	_ = json.Unmarshal(res.Data, &errObj)
	if res.Status != http.StatusNotImplemented || errObj.Code != "SNAPSHOT_UNSUPPORTED" {
		t.Fatalf("expected 501 SNAPSHOT_UNSUPPORTED preserved, got %d / %s", res.Status, string(res.Data))
	}

	// 5. Invalid app_id -> 400 INVALID_APP_ID without calling Core
	gotPath = ""
	res = ac.AppSnapshot(context.Background(), "tok-123", "../bad")
	_ = json.Unmarshal(res.Data, &errObj)
	if res.Status != http.StatusBadRequest || errObj.Code != "INVALID_APP_ID" || gotPath != "" {
		t.Fatalf("expected 400 INVALID_APP_ID without calling Core, got %d / %s / %s", res.Status, string(res.Data), gotPath)
	}
}
