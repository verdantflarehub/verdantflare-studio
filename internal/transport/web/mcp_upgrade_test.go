package web

import (
	"context"
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"testing"
)

type upgradeSpy struct {
	writes       int
	stale, stuck bool
	refreshes    int
	body         []byte
}

func (s *upgradeSpy) RefreshV2(context.Context, string) application.Result {
	s.refreshes++
	s.stale = s.stuck
	return application.Result{Status: 200}
}
func (s *upgradeSpy) GetV2(context.Context, string) application.Result {
	if s.stale {
		return application.Result{Status: 200, Data: []byte(`{"stale":true}`)}
	}
	return application.Result{Status: 200, Data: []byte(`{"stale":false,"items":[{"appId":"image-mcp","cardKey":"image-mcp","revision":"rev","candidateVersion":"1.0.1","installedVersion":"1.0.0"}]}`)}
}
func (s *upgradeSpy) SubmitV2(_ context.Context, token string, b []byte) application.Result {
	s.writes++
	s.body = b
	return application.Result{Status: 202, Data: []byte(`{"operationId":"op"}`)}
}
func (s *upgradeSpy) UpgradeV2(_ context.Context, token, phase string, b []byte) application.Result {
	s.body = b
	return application.Result{Status: 200, Data: []byte(`{}`)}
}
func TestStationUpgradeWithoutBrowserSubscriber(t *testing.T) {
	for _, stuck := range []bool{true, false} {
		s := &upgradeSpy{stale: true, stuck: stuck}
		out := callUpgrade(context.Background(), s, "verified", []byte(`{"phase":"preview","appId":"image-mcp","targetVersion":"1.0.1"}`))
		if out["isError"] != stuck || s.refreshes != 1 || s.writes != 0 {
			t.Fatal("preview must refresh at most once and never submit")
		}
	}
}
func TestStationUpgradeDirectory(t *testing.T) {
	tools := []mcp.ToolDefinition{upgradeTool()}
	if len(mcp.SiteTools(tools)) != 0 {
		t.Fatal("site grant gained management")
	}
	if _, _, _, err := mcp.UnwrapInvocation(nil, map[string]any{"name": upgradeName, "arguments": map[string]any{"phase": "status"}}); err == nil {
		t.Fatal("missing registration")
	}
	result, err := mcp.DiscoverCatalog(tools, map[string]any{"name": upgradeName}, false)
	if err != nil || result.(map[string]any)["structuredContent"].(map[string]any)["total"] != 1 {
		t.Fatal(result, err)
	}
	spy := new(upgradeSpy)
	for _, input := range []string{
		`{"phase":"preview","appId":"image-mcp","targetVersion":"1.0.1"}`,
		`{"phase":"apply","appId":"image-mcp","targetVersion":"1.0.1","expectedRevision":"rev","previewToken":"ref","idempotencyKey":"key","requireIdle":true}`,
		`{"phase":"status","operationId":"op"}`} {
		var args map[string]any
		_ = json.Unmarshal([]byte(input), &args)
		_, _, raw, e := mcp.UnwrapInvocation(tools, map[string]any{"name": upgradeName, "arguments": args})
		if e != nil {
			t.Fatal(e)
		}
		if callUpgrade(context.Background(), spy, "verified", raw)["isError"] != false {
			t.Fatal(input)
		}
	}
	if spy.writes != 1 {
		t.Fatal(spy.writes)
	}
	for _, body := range []string{`{"phase":"apply","admin":true}`, `{"phase":"apply","appId":"image-mcp","force":true}`, `{"phase":"apply","appId":"image-mcp","targetVersion":"1.0.1","idempotencyKey":"key"}`} {
		if callUpgrade(context.Background(), spy, "verified", []byte(body))["isError"] != true || spy.writes != 1 {
			t.Fatal("invalid write")
		}
	}
}
