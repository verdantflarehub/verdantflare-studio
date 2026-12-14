package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func makeCountingMockMCPServer(t *testing.T, tag string, hits *atomic.Int64) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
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

func makeMockMCPServer(t *testing.T, tag string) *httptest.Server {
	return makeCountingMockMCPServer(t, tag, nil)
}

func TestGatewayThreeWayIntersectionConflictAndWatchTTL_S4_S5(t *testing.T) {
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", "project-secret-token-0123456789abcdef")
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", "world-secret-token-0123456789abcdef01")
	t.Setenv("STUDIO_WORLD_MCP_SERVICE_TOKEN", "world-mcp-token-0123456789abcdef0123")

	var worldMCPHits atomic.Int64
	worldMCPServer := makeCountingMockMCPServer(t, "world-mcp", &worldMCPHits)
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

	// 3. Installation ID or endpoint mismatch rejects entire registration (both ListTools and CallVerified).
	gwBad := buildGateway([]string{"world-mcp"})
	badID := gwBad.services["world-mcp"]
	badID.InstallationID = "inst-wrong"
	gwBad.services["world-mcp"] = badID
	if got := gwBad.ListTools(); len(got) != 0 {
		t.Fatalf("mismatched installationId must expose 0 tools, got %v", namesOf(got))
	}
	hitsBeforeBadID := worldMCPHits.Load()
	badIDSuccess := 0
	for _, tool := range []string{"world.reconstruct", "world.publish", "world.job_status"} {
		if _, status, err := gwBad.CallVerified(context.Background(), tool, map[string]any{}, principal, ""); err == nil || status == http.StatusOK {
			badIDSuccess++
			t.Fatalf("mismatched installationId tool %q unexpectedly succeeded with status=%d", tool, status)
		} else if status != http.StatusNotFound {
			t.Fatalf("mismatched installationId tool %q expected status 404, got %d (err=%v)", tool, status, err)
		}
	}
	if delta := worldMCPHits.Load() - hitsBeforeBadID; badIDSuccess != 0 || delta != 0 {
		t.Fatalf("mismatched installationId expected success_calls=0 upstream_hits=0, got success=%d hits=%d", badIDSuccess, delta)
	}
	t.Logf("S5 installation_id_mismatch: visible_tools=0 success_calls=%d upstream_hits=%d", badIDSuccess, worldMCPHits.Load()-hitsBeforeBadID)

	badHost := buildGateway([]string{"world-mcp"})
	badHost.UpdateInstalledFacts([]InstalledAppFact{
		{
			AppID: "world-mcp", InstallationID: "inst-world-mcp-1", AppVersion: "0.2.0",
			State: "installed", MCPService: "other-service", MCPTools: []string{"world.reconstruct", "world.publish"},
		},
	})
	if got := badHost.ListTools(); len(got) != 0 {
		t.Fatalf("mismatched endpoint host must expose 0 tools, got %v", namesOf(got))
	}
	hitsBeforeBadHost := worldMCPHits.Load()
	badHostSuccess := 0
	for _, tool := range []string{"world.reconstruct", "world.publish"} {
		if _, status, err := badHost.CallVerified(context.Background(), tool, map[string]any{}, principal, ""); err == nil || status == http.StatusOK {
			badHostSuccess++
			t.Fatalf("mismatched endpoint host tool %q unexpectedly succeeded with status=%d", tool, status)
		} else if status != http.StatusNotFound {
			t.Fatalf("mismatched endpoint host tool %q expected status 404, got %d (err=%v)", tool, status, err)
		}
	}
	if delta := worldMCPHits.Load() - hitsBeforeBadHost; badHostSuccess != 0 || delta != 0 {
		t.Fatalf("mismatched endpoint host expected success_calls=0 upstream_hits=0, got success=%d hits=%d", badHostSuccess, delta)
	}
	t.Logf("S5 endpoint_mismatch: visible_tools=0 success_calls=%d upstream_hits=%d", badHostSuccess, worldMCPHits.Load()-hitsBeforeBadHost)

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

type fakeEtcdKV struct {
	clientv3.KV
	mu       sync.Mutex
	rev      int64
	kvs      []*mvccpb.KeyValue
	getCalls int
}

func (f *fakeEtcdKV) Get(ctx context.Context, key string, opts ...clientv3.OpOption) (*clientv3.GetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getCalls++
	out := make([]*mvccpb.KeyValue, len(f.kvs))
	copy(out, f.kvs)
	return &clientv3.GetResponse{
		Header: &etcdserverpb.ResponseHeader{Revision: f.rev},
		Kvs:    out,
		Count:  int64(len(out)),
	}, nil
}

type fakeEtcdWatcher struct {
	clientv3.Watcher
	mu       sync.Mutex
	streams  []chan clientv3.WatchResponse
	watchCnt int
}

func (f *fakeEtcdWatcher) Watch(ctx context.Context, key string, opts ...clientv3.OpOption) clientv3.WatchChan {
	f.mu.Lock()
	idx := f.watchCnt
	f.watchCnt++
	var ch chan clientv3.WatchResponse
	if idx < len(f.streams) {
		ch = f.streams[idx]
	} else {
		ch = make(chan clientv3.WatchResponse)
		go func() {
			<-ctx.Done()
			close(ch)
		}()
	}
	f.mu.Unlock()
	return ch
}

// TestGatewayFullLoadVsWatchReconnectParity_S4 replays the exact same etcd
// registration dataset through (a) the full snapshot load path and (b) the
// watch stream -> disconnect -> reconnect resync path, asserting per-tool
// owner and sorted tool set identity.
func TestGatewayFullLoadVsWatchReconnectParity_S4(t *testing.T) {
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", "project-secret-token-0123456789abcdef")
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", "world-secret-token-0123456789abcdef01")
	t.Setenv("STUDIO_WORLD_MCP_SERVICE_TOKEN", "world-mcp-token-0123456789abcdef0123")
	t.Setenv("STUDIO_IMAGE_TOKEN", "image-secret-token-0123456789abcdef01")

	worldMCPServer := makeMockMCPServer(t, "world-mcp")
	defer worldMCPServer.Close()
	worldLegacyServer := makeMockMCPServer(t, "world-legacy")
	defer worldLegacyServer.Close()
	imageServer := makeMockMCPServer(t, "image-svc")
	defer imageServer.Close()

	mcpURL, _ := url.Parse(worldMCPServer.URL)
	mcpHost := mcpURL.Hostname()

	principal := project.Principal{
		SubjectID:      "01950000-0000-7000-8000-000000000003",
		OrganizationID: "01950000-0000-7000-8000-000000000002",
		RequestID:      "01950000-0000-7000-8000-000000000099",
	}

	facts := []InstalledAppFact{
		{
			AppID:          "world-mcp",
			InstallationID: "inst-world-mcp-1",
			AppVersion:     "0.1.5",
			State:          "installed",
			MCPService:     mcpHost,
			MCPTools:       []string{"world.reconstruct", "world.job_status", "world.publish"},
		},
	}

	rawReg := func(r ServiceRegistration) []byte {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal registration %s: %v", r.Domain, err)
		}
		return b
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	kvWorldMCP := &mvccpb.KeyValue{
		Key: []byte(ServicesPrefix + "world-mcp"),
		Value: rawReg(ServiceRegistration{
			Domain:         "world-mcp",
			AppID:          "world-mcp",
			InstallationID: "inst-world-mcp-1",
			Endpoint:       worldMCPServer.URL,
			HealthEndpoint: worldMCPServer.URL + "/health",
			Version:        "0.1.5",
			UpdatedAt:      nowStr,
			Tools: []ToolDefinition{
				{Name: "world.reconstruct", Description: "reconstruct", InputSchema: map[string]any{"type": "object"}},
				{Name: "world.publish", Description: "publish", InputSchema: map[string]any{"type": "object"}},
				{Name: "world.secret_extra", Description: "undeclared", InputSchema: map[string]any{"type": "object"}},
			},
		}),
	}
	kvWorld := &mvccpb.KeyValue{
		Key: []byte(ServicesPrefix + "world"),
		Value: rawReg(ServiceRegistration{
			Domain:         "world",
			Endpoint:       worldLegacyServer.URL,
			HealthEndpoint: worldLegacyServer.URL + "/health",
			Version:        "0.1.84",
			UpdatedAt:      nowStr,
			Tools: []ToolDefinition{
				{Name: "world.get", Description: "get", InputSchema: map[string]any{"type": "object"}},
				{Name: "world.reconstruct", Description: "legacy conflicting claim", InputSchema: map[string]any{"type": "object"}},
			},
		}),
	}
	kvImage := &mvccpb.KeyValue{
		Key: []byte(ServicesPrefix + "image"),
		Value: rawReg(ServiceRegistration{
			Domain:         "image",
			Endpoint:       imageServer.URL,
			HealthEndpoint: imageServer.URL + "/health",
			Version:        "0.1.0",
			UpdatedAt:      nowStr,
			Tools: []ToolDefinition{
				{Name: "image.capabilities", Description: "caps", InputSchema: map[string]any{"type": "object"}},
			},
		}),
	}
	fullDataset := []*mvccpb.KeyValue{kvWorld, kvWorldMCP, kvImage}

	// Path A: Full snapshot load via Gateway.snapshot().
	kvA := &fakeEtcdKV{rev: 10, kvs: fullDataset}
	gwFull := NewGatewayWithClient(&clientv3.Client{KV: kvA})
	gwFull.UpdateInstalledFacts(facts)
	revA, err := gwFull.snapshot(context.Background())
	if err != nil || revA != 10 {
		t.Fatalf("full load snapshot failed: rev=%d err=%v", revA, err)
	}

	// Path B: Watch stream receives initial events, drops (Canceled=true),
	// reconnects via Gateway.watch() -> snapshot() resync, then receives steady watch.
	kvB := &fakeEtcdKV{rev: 12, kvs: fullDataset}
	stream1 := make(chan clientv3.WatchResponse, 4)
	stream2 := make(chan clientv3.WatchResponse, 4)
	watcherB := &fakeEtcdWatcher{streams: []chan clientv3.WatchResponse{stream1, stream2}}
	gwWatch := NewGatewayWithClient(&clientv3.Client{KV: kvB, Watcher: watcherB})
	gwWatch.UpdateInstalledFacts(facts)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		gwWatch.watch(ctx, 11)
	}()

	// Deliver partial PUT via watch stream1, then force disconnect (Canceled=true).
	stream1 <- clientv3.WatchResponse{
		Header: &etcdserverpb.ResponseHeader{Revision: 11},
		Events: []*clientv3.Event{
			{Type: clientv3.EventTypePut, Kv: kvWorld},
		},
	}
	stream1 <- clientv3.WatchResponse{Canceled: true}
	close(stream1)

	// Wait for watch loop reconnect snapshot + second Watch stream subscription.
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		watcherB.mu.Lock()
		wc := watcherB.watchCnt
		watcherB.mu.Unlock()
		kvB.mu.Lock()
		gc := kvB.getCalls
		kvB.mu.Unlock()
		if wc >= 2 && gc >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	watcherB.mu.Lock()
	wc := watcherB.watchCnt
	watcherB.mu.Unlock()
	kvB.mu.Lock()
	gc := kvB.getCalls
	kvB.mu.Unlock()
	if wc < 2 || gc < 1 {
		t.Fatalf("expected watch reconnect resync (watchCnt>=2, getCalls>=1), got watchCnt=%d getCalls=%d", wc, gc)
	}

	// Also apply a live PUT on the reconnected stream2 to confirm steady-state watch processing.
	stream2 <- clientv3.WatchResponse{
		Header: &etcdserverpb.ResponseHeader{Revision: 13},
		Events: []*clientv3.Event{
			{Type: clientv3.EventTypePut, Kv: kvWorldMCP},
		},
	}
	time.Sleep(100 * time.Millisecond)

	namesOf := func(tools []ToolDefinition) []string {
		out := make([]string, len(tools))
		for i, td := range tools {
			out[i] = td.Name
		}
		return out
	}
	toolsFull := namesOf(gwFull.ListTools())
	toolsWatch := namesOf(gwWatch.ListTools())
	wantTools := []string{"image.capabilities", "world.get", "world.publish", "world.reconstruct"}
	if !slices.Equal(toolsFull, wantTools) {
		t.Fatalf("full load tools = %v, want %v", toolsFull, wantTools)
	}
	if !slices.Equal(toolsFull, toolsWatch) {
		t.Fatalf("tool set mismatch between full load (%v) and watch reconnect (%v)", toolsFull, toolsWatch)
	}

	callOwner := func(gw *Gateway, tool string) (string, string, int) {
		gw.mu.RLock()
		routeDomain := gw.resolveToolTableLocked()[tool].service.Domain
		gw.mu.RUnlock()
		var (
			res    any
			status int
			cErr   error
		)
		if Managed(tool) {
			res, status, cErr = gw.CallVerified(context.Background(), tool, map[string]any{}, principal, "")
		} else {
			res, status, cErr = gw.CallTool(context.Background(), tool, map[string]any{}, map[string]string{"X-User-Id": principal.SubjectID, "X-Organization-Id": principal.OrganizationID})
		}
		if cErr != nil {
			return routeDomain, "", status
		}
		var out struct {
			Owner string `json:"owner"`
		}
		switch v := res.(type) {
		case json.RawMessage:
			_ = json.Unmarshal(v, &out)
		case map[string]any:
			if s, ok := v["owner"].(string); ok {
				out.Owner = s
			}
		}
		return routeDomain, out.Owner, status
	}

	for _, tool := range toolsFull {
		domFull, ownerFull, stFull := callOwner(gwFull, tool)
		domWatch, ownerWatch, stWatch := callOwner(gwWatch, tool)
		t.Logf("S4 parity tool=%s full=(domain=%s owner=%s status=%d) watch_reconnect=(domain=%s owner=%s status=%d)",
			tool, domFull, ownerFull, stFull, domWatch, ownerWatch, stWatch)
		if stFull != http.StatusOK || stWatch != http.StatusOK {
			t.Fatalf("tool %s expected 200 on both paths, got full=%d watch=%d", tool, stFull, stWatch)
		}
		if domFull != domWatch || ownerFull != ownerWatch || ownerFull == "" {
			t.Fatalf("tool %s owner mismatch: full=(%s,%s) watch=(%s,%s)", tool, domFull, ownerFull, domWatch, ownerWatch)
		}
	}

	cancel()
	close(stream2)
	<-done
}

func TestGatewayBindsLegacyDomainKeyedInClusterMCPHubs(t *testing.T) {
	gw := NewGatewayWithClient(nil)
	gw.UpdateInstalledFacts([]InstalledAppFact{
		{
			AppID:          "speech-mcp",
			InstallationID: "01a15ac5-f8e8-7689-8adc-4099335fddcf",
			AppVersion:     "0.2.18",
			State:          "installed",
			MCPService:     "speech-mcp-server",
			MCPTools:       []string{"speech.create", "speech.list"},
		},
		{
			AppID:          "music-mcp",
			InstallationID: "01a1628e-b77b-759e-9585-e7b31a5305c0",
			AppVersion:     "0.12.15",
			State:          "installed",
			MCPService:     "music-mcp-server",
			MCPTools:       []string{"music.generate", "duet.plan"},
		},
	})
	nowStr := time.Now().UTC().Format(time.RFC3339)
	gw.services["speech"] = ServiceRegistration{
		Domain:         "speech",
		Endpoint:       "http://speech-mcp-server.verdantflare-app.svc.cluster.local:8000/mcp",
		HealthEndpoint: "http://speech-mcp-server.verdantflare-app.svc.cluster.local:8000/health",
		Version:        "0.2.18",
		UpdatedAt:      nowStr,
		Tools: []ToolDefinition{
			{Name: "speech.create", Description: "create", InputSchema: map[string]any{"type": "object"}},
			{Name: "speech.list", Description: "list", InputSchema: map[string]any{"type": "object"}},
			{Name: "speech.undeclared", Description: "drop me", InputSchema: map[string]any{"type": "object"}},
		},
	}
	gw.services["music"] = ServiceRegistration{
		Domain:         "music",
		Endpoint:       "http://music-mcp-server.verdantflare-app.svc.cluster.local:8000/mcp",
		HealthEndpoint: "http://music-mcp-server.verdantflare-app.svc.cluster.local:8000/health",
		Version:        "0.12.15",
		UpdatedAt:      nowStr,
		Tools: []ToolDefinition{
			{Name: "music.generate", Description: "generate", InputSchema: map[string]any{"type": "object"}},
		},
	}
	gw.services["duet"] = ServiceRegistration{
		Domain:         "duet",
		Endpoint:       "http://music-mcp-server.verdantflare-app.svc.cluster.local:8000/mcp",
		HealthEndpoint: "http://music-mcp-server.verdantflare-app.svc.cluster.local:8000/health",
		Version:        "0.12.15",
		UpdatedAt:      nowStr,
		Tools: []ToolDefinition{
			{Name: "duet.plan", Description: "plan", InputSchema: map[string]any{"type": "object"}},
		},
	}

	got := make([]string, 0)
	for _, td := range gw.ListTools() {
		got = append(got, td.Name)
	}
	want := []string{"duet.plan", "music.generate", "speech.create", "speech.list"}
	if !slices.Equal(got, want) {
		t.Fatalf("tools = %v, want %v", got, want)
	}

	// Uninstalling speech-mcp immediately revokes speech.* tools without touching music-mcp.
	gw.UpdateInstalledFacts([]InstalledAppFact{
		{
			AppID:          "music-mcp",
			InstallationID: "01a1628e-b77b-759e-9585-e7b31a5305c0",
			AppVersion:     "0.12.15",
			State:          "installed",
			MCPService:     "music-mcp-server",
			MCPTools:       []string{"music.generate", "duet.plan"},
		},
	})
	gotAfter := make([]string, 0)
	for _, td := range gw.ListTools() {
		gotAfter = append(gotAfter, td.Name)
	}
	if !slices.Equal(gotAfter, []string{"duet.plan", "music.generate"}) {
		t.Fatalf("after speech-mcp uninstall, tools = %v", gotAfter)
	}
}
