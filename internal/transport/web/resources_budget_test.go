package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopoauth"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
)

type resourceQuotePeer struct {
	*siteBridgePeer
	checks, repairs int
	changeOnRecheck bool
}

func (p *resourceQuotePeer) Call(ctx context.Context, route string, body any) ([]byte, error) {
	switch route {
	case serviceidentity.SiteOAuthRoot + "introspect":
		p.checks++
		if p.changeOnRecheck && p.checks == 2 {
			p.fixture.epoch.Add(1)
		}
	case serviceidentity.SiteOAuthRoot + "database-repair":
		p.repairs++
	}
	return p.siteBridgePeer.Call(ctx, route, body)
}

func TestResourcesBudgetSiteGrant(t *testing.T) {
	const origin = "https://studio.example"
	const quote = `{"tool":"resources.repair_app_database","arguments":{"appId":"fixture"}}`
	for _, tc := range []struct {
		name          string
		wrap, changed bool
		status, used  int
	}{
		{"direct", false, false, 200, 1},
		{"wrapped", true, false, 200, 1},
		{"revoked-during-call", true, true, 403, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBlenderBridgeFixture(t)
			acl := &budgetAccessFixture{}
			f.server.databaseAccess = acl
			station := uuid.Must(uuid.NewV7()).String()
			src, err := desktopoauth.NewSourceKeys(station, func() ([]byte, error) { return bytes.Repeat([]byte{55}, 32), nil }, nil)
			if err != nil {
				t.Fatal(err)
			}
			peer := &resourceQuotePeer{siteBridgePeer: &siteBridgePeer{fixture: f, identity: desktopoauth.SiteActor{GrantID: uuid.Must(uuid.NewV7()).String(), StationID: station, UserID: f.user, OrganizationID: f.org, Resource: origin + "/mcp", Scope: "vf:mcp", Role: "member", ExpiresAt: time.Now().Add(time.Hour)}}, changeOnRecheck: tc.changed}
			h, err := desktopoauth.NewSiteHTTP(origin, []string{"/mcp"}, true, peer, src, func(context.Context, string) (string, bool) { t.Fatal("session fallback"); return "", false }, f.router)
			if err != nil {
				t.Fatal(err)
			}
			f.router = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.Host = "studio.example"; h.ServeHTTP(w, r) })
			name, args := resourcesBudgetTool, quote
			if tc.wrap {
				name = "studio.invoke_tool"
				args = `{"name":"resources.budget","arguments":` + quote + `}`
			}
			res := f.call(t, "tools/call", name, args, "vfma_"+strings.Repeat("x", 43))
			if res.Code != tc.status || peer.checks != 2 || int(peer.used.Load()) != tc.used || peer.repairs != 0 || acl.reads != 0 || acl.writes != 0 {
				t.Fatalf("status %d, grant checks %d, uses %d, repairs %d, installation reads/writes %d/%d", res.Code, peer.checks, peer.used.Load(), peer.repairs, acl.reads, acl.writes)
			}
			if tc.changed {
				if strings.Contains(res.Body.String(), "structuredContent") {
					t.Fatal("returned a quote after grant changed")
				}
				return
			}
			var rpc struct {
				Result struct{ StructuredContent map[string]any }
			}
			if json.Unmarshal(res.Body.Bytes(), &rpc) != nil {
				t.Fatal("invalid result")
			}
			q := rpc.Result.StructuredContent
			items, _ := q["items"].([]any)
			points, ok := q["points"]
			if !ok || points != nil || q["tool"] != databaseRepairTool || q["status"] != "unknown" || q["reason"] == nil || len(items) != 1 || strings.Contains(res.Body.String(), "fixture") {
				t.Fatal("incomplete or disclosing quote")
			}
		})
	}
}

func TestResourcesBudgetCatalogs(t *testing.T) {
	const token = "actual-member-token"
	const quote = `{"tool":"resources.repair_app_database","arguments":{"appId":"fixture"}}`
	for _, tc := range []struct{ profile, header, value, visible string }{
		{"lite", "", "", "studio.invoke_tool"},
		{"full", "X-VF-MCP-Tool-Catalog", "full", resourcesBudgetTool},
		{"portable", "X-VF-MCP-Tool-Names", "portable-v1", "resources__budget"},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			f := newBlenderBridgeFixture(t)
			acl := &budgetAccessFixture{}
			f.server.databaseAccess = acl
			next := f.router
			f.router = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.header != "" {
					r.Header.Set(tc.header, tc.value)
				}
				next.ServeHTTP(w, r)
			})
			list := f.call(t, "tools/list", "", "", token)
			var catalog struct {
				Result struct{ Tools []struct{ Name string } }
			}
			if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &catalog) != nil {
				t.Fatal("catalog", list.Code)
			}
			matches := 0
			for _, tool := range catalog.Result.Tools {
				if tool.Name == tc.visible {
					matches++
				}
			}
			if matches != 1 {
				t.Fatal("directory matches", matches)
			}
			repair := databaseRepairTool
			wrap := func(in string) string { return in }
			if tc.profile == "portable" {
				repair = "resources__repair_uapp_udatabase"
			}
			if tc.profile == "lite" {
				found := f.call(t, "tools/call", "studio.discover_tools", `{"name":"resources.budget"}`, token)
				if found.Code != 200 || !strings.Contains(found.Body.String(), databaseRepairTool) {
					t.Fatal("missing target schema")
				}
				wrap = func(in string) string { return `{"name":"resources.budget","arguments":` + in + `}` }
			}
			if acl.reads != 0 || acl.writes != 0 {
				t.Fatal("directory triggered access")
			}
			for _, name := range []string{"resources.budget", "world.get", "studio.invoke_tool"} {
				res := f.call(t, "tools/call", tc.visible, wrap(strings.Replace(quote, databaseRepairTool, name, 1)), token)
				if res.Code != 404 {
					t.Fatal("unexpected target", name, res.Code)
				}
			}
			for _, field := range []string{"budget_limit", "budget_unit", "price_ceiling", "budget_per_call", "total_budget", "points", "platform_points", "budget", "quote_id", "approval", "approved", "approval_id", "budget_approved"} {
				execArgs := `{"appId":"fixture","` + field + `":null}`
				execName := repair
				if tc.profile == "lite" {
					execName = tc.visible
					wrapper := f.call(t, "tools/call", execName, `{"name":"resources.budget","arguments":`+quote+`,"`+field+`":null}`, token)
					if wrapper.Code != 400 || !strings.Contains(wrapper.Body.String(), "unsupported_parameter: "+field) {
						t.Fatal("wrapper", field, wrapper.Code)
					}
					execArgs = `{"name":"resources.repair_app_database","arguments":` + execArgs + `}`
				}
				reply := f.call(t, "tools/call", execName, execArgs, token)
				if reply.Code != 400 || !strings.Contains(reply.Body.String(), "unsupported_parameter: "+field) {
					t.Fatal("execution", field, reply.Code)
				}
				outer := strings.Replace(quote, `"tool"`, `"`+field+`":null,"tool"`, 1)
				envelope := f.call(t, "tools/call", tc.visible, wrap(outer), token)
				if envelope.Code != 400 || !strings.Contains(envelope.Body.String(), "unsupported_parameter: "+field) {
					t.Fatal("envelope", field, envelope.Code)
				}
				bad := strings.Replace(quote, `"appId"`, `"`+field+`":null,"appId"`, 1)
				res := f.call(t, "tools/call", tc.visible, wrap(bad), token)
				if res.Code != 400 || !strings.Contains(res.Body.String(), "unsupported_parameter: arguments."+field) {
					t.Fatal(field, res.Code)
				}
			}
			if acl.reads != 0 || acl.writes != 0 {
				t.Fatal("invalid target triggered access")
			}
			res := f.call(t, "tools/call", tc.visible, wrap(quote), token)
			if res.Code != 200 || acl.reads != 1 || acl.writes != 0 || !strings.Contains(res.Body.String(), `"points":null`) {
				t.Fatal(res.Code, acl.reads, acl.writes)
			}
		})
	}
}
