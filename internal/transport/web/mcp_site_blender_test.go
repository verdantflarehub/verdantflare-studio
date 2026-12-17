package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopoauth"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

type siteBridgePeer struct {
	fixture  *blenderBridgeFixture
	identity desktopoauth.SiteActor
	used     atomic.Int32
}

func (*siteBridgePeer) Receiver() string { return "core" }
func (p *siteBridgePeer) Call(_ context.Context, route string, _ any) ([]byte, error) {
	switch route {
	case serviceidentity.SiteOAuthRoot + "introspect":
		if p.fixture.revoked.Load() {
			return []byte(`{"error":"invalid_grant"}`), nil
		}
		actor := p.identity
		actor.RevocationVersion = int64(p.fixture.epoch.Load())
		return json.Marshal(actor)
	case serviceidentity.SiteOAuthRoot + "used":
		p.used.Add(1)
		return []byte("{}"), nil
	}
	return nil, desktopoauth.ErrInvalid
}

func TestSiteBlenderBridge(t *testing.T) {
	const origin = "https://studio.example"
	token := "vfma_" + strings.Repeat("x", 43)
	for _, mode := range []string{"", "revoke-after-directory", "epoch-after-directory", "target-after-directory", "business-error"} {
		t.Run("call-"+mode, func(t *testing.T) {
			f := newBlenderBridgeFixture(t)
			f.mode.Store(mode)
			station := uuid.Must(uuid.NewV7()).String()
			src, err := desktopoauth.NewSourceKeys(station, func() ([]byte, error) { return bytes.Repeat([]byte{55}, 32), nil }, nil)
			if err != nil {
				t.Fatal(err)
			}
			peer := &siteBridgePeer{fixture: f, identity: desktopoauth.SiteActor{GrantID: uuid.Must(uuid.NewV7()).String(), StationID: station, UserID: f.user, OrganizationID: f.org, Resource: origin + "/mcp", Scope: "vf:mcp", Role: "member", ExpiresAt: time.Now().Add(time.Hour)}}
			h, err := desktopoauth.NewSiteHTTP(origin, []string{"/mcp"}, true, peer, src, func(context.Context, string) (string, bool) { t.Fatal("session fallback"); return "", false }, f.router)
			if err != nil {
				t.Fatal(err)
			}
			f.router = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.Host = "studio.example"; h.ServeHTTP(w, r) })
			manual := f.call(t, "tools/list", "", "", "actual-member-token")
			authorized := f.call(t, "tools/list", "", "", token)
			if manual.Code != 200 || authorized.Code != 200 || manual.Body.String() != authorized.Body.String() || !strings.Contains(authorized.Body.String(), `"name":"studio.invoke_tool"`) || strings.Contains(authorized.Body.String(), `"name":"blender.`) {
				t.Fatal("tool directory mismatch")
			}
			response := f.call(t, "tools/call", "studio.invoke_tool", `{"name":"blender.call","arguments":`+bridgeCreateArguments+`}`, token)
			switch mode {
			case "":
				if response.Code != 200 || f.writes.Load() != 1 || peer.used.Load() != 1 {
					t.Fatal("authorized call failed", response.Code)
				}
			case "business-error":
				if response.Code != 200 || !strings.Contains(response.Body.String(), `"isError":true`) || f.writes.Load() != 1 || peer.used.Load() != 0 {
					t.Fatal("incorrect business failure")
				}
			default:
				want := map[string]int{"revoke-after-directory": 401, "epoch-after-directory": 403, "target-after-directory": 503}[mode]
				if response.Code != want || f.writes.Load() != 0 || peer.used.Load() != 0 {
					t.Fatal("guard failed", response.Code)
				}
				if want == 401 && !strings.Contains(response.Header().Get("WWW-Authenticate"), "invalid_token") {
					t.Fatal("missing challenge")
				}
			}
		})
	}
}
