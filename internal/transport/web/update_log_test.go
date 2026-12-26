package web

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func (stubAppCenterV2Service) UpdateLog(_ context.Context, token, appID string) application.Result {
	if token != "tok-1" || appID != "apimart" {
		return application.Result{}
	}
	return application.Result{Status: 200, RequestID: "log", Data: []byte(`{"items":[]}`)}
}
func TestUpdateLogRoute(t *testing.T) {
	r := gin.New()
	s := &Server{origin: "https://studio.test", sessions: map[string]session{"sid-1": {token: "tok-1", expires: time.Now().Add(time.Hour)}}}
	s.EnableAppCenter(r, stubAppCenterV2Service{})
	for _, tc := range []struct {
		app   string
		login bool
		want  int
	}{{"apimart", true, 200}, {"apimart", false, 401}, {"apimart?other=x", true, 400}, {"INVALID", true, 400}} {
		req := httptest.NewRequest("GET", "/studio/appcenter/v2/logs/"+tc.app, nil)
		if tc.login {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: "sid-1"})
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("%+v: %d", tc, w.Code)
		}
	}
}
