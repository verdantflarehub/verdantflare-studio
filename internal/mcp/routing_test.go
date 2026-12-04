package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func makeMockMCPServer(t *testing.T, tag string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     string `json:"id"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      body.ID,
			"result": map[string]any{
				"owner": tag,
				"tool":  body.Params.Name,
			},
		})
	}))
}

func TestGatewayThreeWayIntersectionConflictAndWatchTTL_S4_S5(t *testing.T) {
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", "project-secret-token-0123456789abcdef")
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", "world-secret-token-0123456789abcdef01")
	t.Setenv("STUDIO_WORLD_MCP_SERVICE_TOKEN", "world-mcp-token-0123456789abcdef0123")

	worldMCPServer := makeMockMCPServer(t, "world-mcp")
	defer worldMCPServer.Close()
	worldLegacyServer := makeMockMCPServer(t, "world-legacy")
	defer worldLegacyServer.Close()

	mcpURL, _ := url.Parse(worldMCPServer.URL)
	mcpHost := mcpURL.Hostname() // "127.0.0.1" for httptest

	principal := project.Principal{
		SubjectID:      "01950000-0000-7000-8000-000000000003",
		OrganizationID: "01950000-0000-7000-8000-000000000002",
		RequestID:      "01950000-0000-7000-8000-000000000099",
	}

	buildGateway := func(insertOrder []string) *Gateway {
		gw := NewGatewayWithClient(nil)
		gw.UpdateInstalledFacts([]InstalledAppFact{
			{
				AppID:          "world-mcp",
				InstallationID: "inst-world-mcp-1",
				AppVersion:     "0.2.0",
				State:          "installed",
				MCPService:     mcpHost,
				MCPTools:       []string{"world.reconstruct", "world.job_status", "world.publish"},
			},
		})
		regs := map[string]ServiceRegistration{
			"world-mcp": {
				Domain:         "world-mcp",
				AppID:          "world-mcp",
				InstallationID: "inst-world-mcp-1",
				Endpoint:       worldMCPServer.URL,
				HealthEndpoint: worldMCPServer.URL + "/health",
				Version:        "0.2.0",
				UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
				Tools: []ToolDefinition{
					{Name: "world.reconstruct", Description: "reconstruct", InputSchema: map[string]any{"type": "object"}},
					// Under-reported: world.job_status is omitted -> must not be available
					{Name: "world.publish", Description: "publish", InputSchema: map[string]any{"type": "object"}},
					// Over-reported undeclared tool -> must be dropped
					{Name: "world.secret_extra", Description: "extra", InputSchema: map[string]any{"type": "object"}},
				},
			},
			"world": {
				Domain:         "world",
				Endpoint:       worldLegacyServer.URL,
				HealthEndpoint: worldLegacyServer.URL + "/health",
				Version:        "0.1.77",
				UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
				Tools: []ToolDefinition{
					{Name: "world.get", Description: "get", InputSchema: map[string]any{"type": "object"}},
					// Conflicting claim from legacy app-world -> release-declared world-mcp must win
					{Name: "world.reconstruct", Description: "legacy reconstruct", InputSchema: map[string]any{"type": "object"}},
				},
			},
		}
		for _, k := range insertOrder {
			gw.services[k] = regs[k]
		}
		return gw
	}

	// 1. Order independence: both arrival orders yield identical tool set and owners.
	gwAB := buildGateway([]string{"world-mcp", "world"})
	gwBA := buildGateway([]string{"world", "world-mcp"})

	namesOf := func(tools []ToolDefinition) []string {
		out := make([]string, len(tools))
		for i, td := range tools {
			out[i] = td.Name
		}
		return out
	}
	wantTools := []string{"world.get", "world.publish", "world.reconstruct"}
	if got := namesOf(gwAB.ListTools()); !slices.Equal(got, wantTools) {
		t.Fatalf("gwAB tools = %v, want %v", got, wantTools)
	}
	if got := namesOf(gwBA.ListTools()); !slices.Equal(got, wantTools) {
		t.Fatalf("gwBA tools = %v, want %v", got, wantTools)
	}

	// Verify world.reconstruct routes to world-mcp, world.get routes to world-legacy,
	// and over-reported/under-reported tools fail with 404.
	callOwner := func(gw *Gateway, tool string) (string, int) {
		res, status, err := gw.CallVerified(context.Background(), tool, map[string]any{}, principal, "")
		if err != nil {
			return "", status
		}
		raw, _ := res.(json.RawMessage)
		var out struct {
			Owner string `json:"owner"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.Owner, status
	}
	if owner, status := callOwner(gwAB, "world.reconstruct"); status != 200 || owner != "world-mcp" {
		t.Fatalf("gwAB world.reconstruct routed to owner=%q status=%d", owner, status)
	}
	if owner, status := callOwner(gwBA, "world.reconstruct"); status != 200 || owner != "world-mcp" {
		t.Fatalf("gwBA world.reconstruct routed to owner=%q status=%d", owner, status)
	}
	if owner, status := callOwner(gwAB, "world.get"); status != 200 || owner != "world-legacy" {
		t.Fatalf("gwAB world.get routed to owner=%q status=%d", owner, status)
	}
	if _, status := callOwner(gwAB, "world.secret_extra"); status != 404 {
		t.Fatalf("over-reported tool must fail 404, got %d", status)
	}
	if _, status := callOwner(gwAB, "world.job_status"); status != 404 {
		t.Fatalf("under-reported tool must fail 404, got %d", status)
	}

	// 2. Deleting owner registration does NOT backfill from legacy world registration.
	delete(gwAB.services, "world-mcp")
	if got := namesOf(gwAB.ListTools()); !slices.Equal(got, []string{"world.get"}) {
		t.Fatalf("after deleting owner, legacy must not backfill: got %v", got)
	}
	if _, status := callOwner(gwAB, "world.reconstruct"); status != 404 {
		t.Fatalf("deleted owner tool must return 404, got %d", status)
	}

	// 3. Installation ID or endpoint mismatch rejects entire registration.
	gwBad := buildGateway([]string{"world-mcp"})
	badID := gwBad.services["world-mcp"]
	badID.InstallationID = "inst-wrong"
	gwBad.services["world-mcp"] = badID
	if got := gwBad.ListTools(); len(got) != 0 {
		t.Fatalf("mismatched installationId must expose 0 tools, got %v", namesOf(got))
	}
	badHost := buildGateway([]string{"world-mcp"})
	badHost.UpdateInstalledFacts([]InstalledAppFact{
		{
			AppID: "world-mcp", InstallationID: "inst-world-mcp-1", AppVersion: "0.2.0",
			State: "installed", MCPService: "other-service", MCPTools: []string{"world.reconstruct"},
		},
	})
	if got := badHost.ListTools(); len(got) != 0 {
		t.Fatalf("mismatched endpoint host must expose 0 tools, got %v", namesOf(got))
	}

	// 4. Watch disconnect retains last complete table until staleTTL; retries must NOT extend TTL;
	//    uninstalling during disconnect removes tools immediately.
	gwWatch := buildGateway([]string{"world-mcp", "world"})
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	gwWatch.SetClock(func() time.Time { return now })
	gwWatch.SetStaleTTL(300 * time.Second)

	gwWatch.mu.Lock()
	gwWatch.markWatchLostLocked()
	gwWatch.mu.Unlock()

	// Within TTL (t = 120s): still serving; repeated watch errors do not reset watchLostAt.
	now = now.Add(120 * time.Second)
	gwWatch.mu.Lock()
	gwWatch.markWatchLostLocked()
	gwWatch.mu.Unlock()
	if got := namesOf(gwWatch.ListTools()); !slices.Equal(got, wantTools) {
		t.Fatalf("within staleTTL expected %v, got %v", wantTools, got)
	}
	if owner, status := callOwner(gwWatch, "world.reconstruct"); status != 200 || owner != "world-mcp" {
		t.Fatalf("within staleTTL call failed: owner=%q status=%d", owner, status)
	}

	// Uninstall world-mcp during disconnect -> immediately removed while world.get stays available.
	gwWatch.UpdateInstalledFacts([]InstalledAppFact{})
	if got := namesOf(gwWatch.ListTools()); !slices.Equal(got, []string{"world.get"}) {
		t.Fatalf("uninstalled app during watch disconnect must be removed immediately, got %v", got)
	}
	if _, status := callOwner(gwWatch, "world.reconstruct"); status != 404 {
		t.Fatalf("uninstalled app call must return 404, got %d", status)
	}

	// Advance past original 300s TTL (t = 301s, even though retry happened at t = 120s):
	// expired stale table must drop remaining tools.
	now = now.Add(181 * time.Second)
	if got := gwWatch.ListTools(); len(got) != 0 {
		t.Fatalf("after staleTTL expected 0 tools, got %v", namesOf(got))
	}
	if _, status := callOwner(gwWatch, "world.get"); status != 404 {
		t.Fatalf("after staleTTL call must fail 404, got %d", status)
	}
}
