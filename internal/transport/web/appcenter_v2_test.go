package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
)

type stubAppCenterV2Service struct{}

func (stubAppCenterV2Service) Get(context.Context, string) application.Result {
	return application.Result{Status: 200, Data: []byte(`{}`), RequestID: "r1"}
}
func (stubAppCenterV2Service) Open(context.Context, string, appcenter.OpenRequest) application.Result {
	return application.Result{Status: 200, Data: []byte(`{}`), RequestID: "r1"}
}
func (stubAppCenterV2Service) Prepare(context.Context, string, appcenter.CommandPrepare) application.Result {
	return application.Result{Status: 200, Data: []byte(`{}`), RequestID: "r1"}
}
func (stubAppCenterV2Service) Submit(context.Context, string, appcenter.CommandSubmit) application.Result {
	return application.Result{Status: 200, Data: []byte(`{}`), RequestID: "r1"}
}
func (stubAppCenterV2Service) GetV2(context.Context, string) application.Result {
	return application.Result{Status: 200, Data: []byte(`{"schemaVersion":2,"items":[]}`), RequestID: "req-v2"}
}
func (stubAppCenterV2Service) RefreshV2(context.Context, string) application.Result {
	return application.Result{Status: 200, Data: []byte(`{"schemaVersion":2,"coalesced":false}`), RequestID: "req-ref"}
}
func (stubAppCenterV2Service) SubmitV2(context.Context, string, []byte) application.Result {
	return application.Result{Status: 202, Data: []byte(`{"schemaVersion":2,"status":"accepted"}`), RequestID: "req-cmd"}
}
func (stubAppCenterV2Service) OpenV2(_ context.Context, token string, body []byte) application.Result {
	if token != "tok-1" || !strings.Contains(string(body), `"expectedBindingRevision"`) {
		return application.Result{Status: 400, Data: []byte(`{"code":"INVALID_APPCENTER_REQUEST"}`), RequestID: "req-open"}
	}
	return application.Result{Status: 200, Data: []byte(`{"schemaVersion":2,"transport":"dashboard","opened":{}}`), RequestID: "req-open"}
}
func (stubAppCenterV2Service) OpenEventsV2(context.Context, string) (*http.Response, string, error) {
	body := "event: snapshot\ndata: {\"schemaVersion\":2,\"type\":\"snapshot\"}\n\n"
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, "req-sse", nil
}

func TestAppCenterV2WebRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	s := &Server{
		origin: "https://studio.test",
		sessions: map[string]session{
			"sid-1": {token: "tok-1", expires: time.Now().Add(time.Hour)},
		},
	}
	s.EnableAppCenter(r, stubAppCenterV2Service{})
	for _, scenario := range []string{"valid", "no-session", "foreign-origin", "wrong-type"} {
		req := httptest.NewRequest(http.MethodPost, "/studio/appcenter/v2/open", strings.NewReader(`{"schemaVersion":2,"cardKey":"sample","expectedBindingRevision":"revision"}`))
		req.Header.Set("Origin", "https://studio.test")
		req.Header.Set("Content-Type", "application/json")
		want := 200
		if scenario != "no-session" {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: "sid-1"})
		} else {
			want = 401
		}
		if scenario == "foreign-origin" {
			req.Header.Set("Origin", "https://foreign.invalid")
			want = 403
		}
		if scenario == "wrong-type" {
			req.Header.Set("Content-Type", "text/plain")
			want = 400
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s open: %d %s", scenario, w.Code, w.Body.String())
		}
	}

	// 1. GET /studio/appcenter/v2/view
	req := httptest.NewRequest(http.MethodGet, "/studio/appcenter/v2/view", nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: "sid-1"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"schemaVersion":2`) {
		t.Fatalf("v2 view failed: %d %s", w.Code, w.Body.String())
	}

	// 2. POST /studio/appcenter/v2/refresh
	reqRef := httptest.NewRequest(http.MethodPost, "/studio/appcenter/v2/refresh", nil)
	reqRef.Header.Set("Origin", "https://studio.test")
	reqRef.AddCookie(&http.Cookie{Name: cookieName, Value: "sid-1"})
	wRef := httptest.NewRecorder()
	r.ServeHTTP(wRef, reqRef)
	if wRef.Code != 200 || !strings.Contains(wRef.Body.String(), `"coalesced":false`) {
		t.Fatalf("v2 refresh failed: %d %s", wRef.Code, wRef.Body.String())
	}

	// 3. GET /studio/appcenter/v2/events SSE passthrough
	reqSSE := httptest.NewRequest(http.MethodGet, "/studio/appcenter/v2/events", nil)
	reqSSE.AddCookie(&http.Cookie{Name: cookieName, Value: "sid-1"})
	wSSE := httptest.NewRecorder()
	r.ServeHTTP(wSSE, reqSSE)
	if wSSE.Code != 200 || !strings.HasPrefix(wSSE.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(wSSE.Body.String(), "event: snapshot") {
		t.Fatalf("v2 events failed: %d %s %s", wSSE.Code, wSSE.Header().Get("Content-Type"), wSSE.Body.String())
	}
}
