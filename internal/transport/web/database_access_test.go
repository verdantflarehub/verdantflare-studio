package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type repairFixture struct{ target string }

func (f repairFixture) DatabaseAccess(ctx context.Context, token string, body []byte) application.Result {
	if token != "actual-member-token" {
		return application.Result{Status: 401}
	}
	if f.target != "" {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, f.target, bytes.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return application.Result{Status: 503}
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return application.Result{Status: resp.StatusCode, Data: raw}
	}
	return application.Result{Status: 200, Data: json.RawMessage(`{"appId":"fixture","status":"verified"}`)}
}

func TestDatabaseRepairDiscovery(t *testing.T) {
	f := newBlenderBridgeFixture(t)
	if os.Getenv("VF_GRANT_STDIN") == "1" {
		fmt.Println("ready")
		scanner := json.NewDecoder(os.Stdin)
		for {
			var row [3]string
			if err := scanner.Decode(&row); err == io.EOF {
				return
			} else if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(row[0], "http://127.0.0.1:") {
				t.Fatal("loopback only")
			}
			checkDatabaseTool(t, f, row[0], row[1], row[2])
		}
	}
	checkDatabaseTool(t, f, "", "fixture", "")
}
func checkDatabaseTool(t *testing.T, f *blenderBridgeFixture, target, app, fail string) {
	f.server.databaseAccess = repairFixture{target}
	dir := f.call(t, "tools/call", "studio.discover_tools", `{"domain":"resources"}`, "actual-member-token")
	if dir.Code != 200 || !strings.Contains(dir.Body.String(), databaseRepairTool) || strings.Contains(dir.Body.String(), "revoke_app_database") {
		t.Fatal("invalid directory", dir.Body.String())
	}
	args, _ := json.Marshal(map[string]any{"name": databaseRepairTool, "arguments": map[string]string{"appId": app}})
	result := f.call(t, "tools/call", "studio.invoke_tool", string(args), "actual-member-token")

	if result.Code != 200 || !strings.Contains(result.Body.String(), `"isError":`+map[bool]string{false: "false", true: "true"}[fail != ""]) || !strings.Contains(result.Body.String(), fail) {
		t.Fatal(result.Code, result.Body.String())
	}
	fmt.Println("verified", strings.TrimSpace(result.Body.String()))
}

type budgetAccessFixture struct {
	reads, writes int
	denied        bool
}

func (f *budgetAccessFixture) DatabaseAccess(_ context.Context, token string, body []byte) application.Result {
	if body != nil {
		f.writes++
		return application.Result{Status: 500}
	}
	f.reads++
	if token != "actual-member-token" || f.denied {
		return application.Result{Status: 403}
	}
	return application.Result{Status: 200, Data: json.RawMessage(`[{"appId":"fixture","installed":true,"purpose":"private"}]`)}
}
func TestResourcesBudget(t *testing.T) {
	f := newBlenderBridgeFixture(t)
	acl := &budgetAccessFixture{}
	f.server.databaseAccess = acl
	dir := f.call(t, "tools/call", "studio.discover_tools", `{"domain":"resources"}`, "actual-member-token")
	if !strings.Contains(dir.Body.String(), resourcesBudgetTool) {
		t.Fatal("budget not discovered")
	}
	const envelope = `{"tool":"resources.repair_app_database","arguments":{"appId":"fixture"}}`
	result := f.call(t, "tools/call", "studio.invoke_tool", `{"name":"resources.budget","arguments":`+envelope+`}`, "actual-member-token")
	if result.Code != 200 || !strings.Contains(result.Body.String(), `"points":null`) || strings.Contains(result.Body.String(), "private") || acl.reads != 1 {
		t.Fatal(result.Code, result.Body.String())
	}
	for _, bad := range []string{strings.ReplaceAll(envelope, "fixture", "other"), strings.ReplaceAll(envelope, "repair_app_database", "budget"), strings.ReplaceAll(envelope, `"appId"`, `"budget_limit":3,"appId"`)} {
		if w := f.call(t, "tools/call", resourcesBudgetTool, bad, "actual-member-token"); w.Code == 200 {
			t.Fatal("invalid quote", w.Body.String())
		}
	}
	acl.denied = true
	if w := f.call(t, "tools/call", resourcesBudgetTool, envelope, "actual-member-token"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if acl.writes != 0 {
		t.Fatal("repair invoked")
	}
}
