package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
)

func TestMuseDesktopBoundToActiveSession(t *testing.T) {
	prior := googleFlowRecheckInterval
	googleFlowRecheckInterval = 30 * time.Millisecond
	defer func() { googleFlowRecheckInterval = prior }()
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	user, org, station, session := id(), id(), id(), id()
	var viewer atomic.Value
	viewer.Store(id())
	var deny atomic.Bool
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-session" {
			w.WriteHeader(401)
			return
		}
		scopes := []string{"identity:read", "app:read"}
		if !deny.Load() {
			scopes = append(scopes, "app:manage")
		}
		json.NewEncoder(w).Encode(map[string]any{"station_id": station, "session_id": session, "user_id": user, "organization_id": org, "organization_name": "fixture", "request_id": "fixture", "username": "fixture", "roles": []string{"admin"}, "scopes": scopes, "issued_at": time.Now().Add(-time.Minute).UTC(), "expires_at": time.Now().Add(time.Hour).UTC(), "revocation_version": 0, "policy_version": 1})
	}))
	defer core.Close()
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/desktop" || r.Header.Get("Authorization") != "Bearer private-test" || r.Header.Get("X-Station-Id") != station || r.Header.Get("X-User-Id") != user || r.Header.Get("X-Organization-Id") != org {
			w.WriteHeader(403)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"open": true, "session_id": viewer.Load()})
	}))
	defer management.Close()
	var upgrades atomic.Int32
	desktop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("identity leak")
		}
		if r.URL.Path == "/" {
			w.Write([]byte("viewer"))
			return
		}
		if r.URL.Path != "/websockify" {
			t.Error("unexpected socket path")
			return
		}
		upgrades.Add(1)
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		c.Read(r.Context())
	}))
	defer desktop.Close()
	t.Setenv("STUDIO_MUSE_ORIGIN", management.URL)
	t.Setenv("STUDIO_MUSE_DESKTOP_ORIGIN", desktop.URL)
	t.Setenv("STUDIO_APP_MUSE_TOKEN", "private-test")
	st, err := application.NewStation(core.URL)
	if err != nil {
		t.Fatal(err)
	}
	router, s := NewServer(st, "http://fixture", fstest.MapFS{})
	server := httptest.NewServer(router)
	defer server.Close()
	s.origin = server.URL
	base := server.URL + "/apps/muse/desktop/"
	hdr := http.Header{"Authorization": []string{"Bearer test-session"}}
	get := func(path string, want int) {
		req, _ := http.NewRequest("GET", base+path, nil)
		req.Header = hdr.Clone()
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("got %d want %d", res.StatusCode, want)
		}
	}
	get("", 200)
	get("?path=foreign", 403)
	get("turn", 404)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws := strings.Replace(base, "http", "ws", 1) + "websockify/"
	dial := func(v string, ok bool) *websocket.Conn {
		c, res, err := websocket.Dial(ctx, ws+v, &websocket.DialOptions{HTTPHeader: hdr})
		if ok && err != nil {
			t.Fatal(err)
		}
		if !ok && (err == nil || res == nil || res.StatusCode != 403) {
			t.Fatalf("unexpected handshake %v", err)
		}
		return c
	}
	current := viewer.Load().(string)
	dial(id(), false)
	c := dial(current, true)
	defer c.CloseNow()
	viewer.Store(id())
	if _, _, err = c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("stale viewer remained connected")
	}
	dial(current, false)
	deny.Store(true)
	get("", 403)
	if upgrades.Load() != 1 {
		t.Fatal("unexpected upgrades")
	}
}
