package web

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/artifactclient"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
)

// Real Core identity/credential HTTP + Studio browser/MCP + Project PostgreSQL.
// Discovery is an explicit registry fixture; Artifact is forbidden on this
// read-only path. This does not claim production or desktop client acceptance.
func TestMCPConnectionRealCoreAndProject(t *testing.T) {
	dir := os.Getenv("VF_SELF_MCP_PEER_DIR")
	if dir == "" {
		t.Skip("explicit real Core peer required")
	}
	defer os.WriteFile(filepath.Join(dir, "done"), nil, 0600)
	file := filepath.Join(dir, "peer.json")
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private peer input required")
	}
	data, err := os.ReadFile(file)
	var peer struct {
		CoreURL        string `json:"core_url"`
		AdminUsername  string `json:"admin_username"`
		AdminPassword  string `json:"admin_password"`
		Username       string `json:"username"`
		OtherUsername  string `json:"other_username"`
		Password       string `json:"password"`
		UserID         string `json:"user_id"`
		OtherUserID    string `json:"other_user_id"`
		OrganizationID string `json:"organization_id"`
	}
	if err != nil || json.Unmarshal(data, &peer) != nil || !strings.HasPrefix(peer.CoreURL, "http://127.0.0.1:") {
		t.Fatal("invalid Core peer")
	}
	ctx := t.Context()
	db := testdb.New(t)
	if migrations.Apply(ctx, db) != nil {
		t.Fatal("Project migration failed")
	}
	var artifactCalls atomic.Int64
	artifact := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { artifactCalls.Add(1); w.WriteHeader(503) }))
	defer artifact.Close()
	content, err := artifactclient.New(artifact.URL, strings.Repeat("r", 32))
	if err != nil {
		t.Fatal("Artifact client configuration failed")
	}
	service, err := project.NewService(ctx, db, content, nil)
	if err != nil {
		t.Fatal("Project initialization failed")
	}
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	seed := func(org, owner, title string) string {
		t.Helper()
		pid, revision, commit := id(), id(), id()
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO studio.projects(project_id,organization_id,owner_id,name,category) VALUES($1,$2,$3,$4,'test')`, []any{pid, org, owner, title}},
			{`INSERT INTO studio.project_members(organization_id,project_id,subject_id,role) VALUES($1,$2,$3,'owner')`, []any{org, pid, owner}},
			{`INSERT INTO studio.project_commits(organization_id,project_id,commit_id,created_by,request_sha256,revision_id,state,plan,result) VALUES($1,$2,$3,$4,$5,$6,'committed','{}','{}')`, []any{org, pid, commit, owner, strings.Repeat("0", 64), revision}},
			{`INSERT INTO studio.project_revisions(revision_id,organization_id,project_id,manifest_ref,manifest_json,created_by,commit_id) VALUES($1,$2,$3,'{}','{}',$4,$5)`, []any{revision, org, pid, owner, commit}},
			{`UPDATE studio.projects SET head_revision_id=$2 WHERE project_id=$1`, []any{pid, revision}},
		} {
			if _, err := db.Exec(ctx, q.sql, q.args...); err != nil {
				t.Fatal("isolated Project fixture failed", err)
			}
		}
		return pid
	}
	visible := seed(peer.OrganizationID, peer.UserID, "Visible fixture")
	private := seed(peer.OrganizationID, peer.OtherUserID, "Private fixture")
	foreign := seed(id(), peer.UserID, "Foreign fixture")
	internalToken := strings.Repeat("s", 32)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", internalToken)
	projectHandler, err := service.MCPHandler(internalToken, strings.Repeat("a", 32))
	if err != nil {
		t.Fatal(err)
	}
	var businessCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { businessCalls.Add(1); projectHandler.ServeHTTP(w, r) }))
	defer upstream.Close()
	definitions := []mcp.ToolDefinition{}
	for _, tool := range project.MCPTools() {
		if strings.HasPrefix(tool.Name, "project.") {
			definitions = append(definitions, mcp.ToolDefinition{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema})
		}
	}
	registration, _ := json.Marshal(mcp.ServiceRegistration{Domain: "project", Endpoint: upstream.URL + "/mcp", HealthEndpoint: upstream.URL + "/health", Version: "1.0.0", UpdatedAt: time.Now().UTC().Format(time.RFC3339), Tools: definitions})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	registry := grpc.NewServer()
	fixture := &projectRegistry{videoRegistry{registration: registration}}
	pb.RegisterKVServer(registry, fixture)
	pb.RegisterWatchServer(registry, fixture)
	go registry.Serve(listener)
	defer registry.Stop()
	cli, err := clientv3.New(clientv3.Config{Endpoints: []string{listener.Addr().String()}, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	gateway := mcp.NewGatewayWithClient(cli)
	if gateway.StartDiscovery(ctx) != nil {
		t.Fatal("discovery failed")
	}
	station, err := application.NewStation(peer.CoreURL)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewUnstartedServer(nil)
	origin := "http://" + httpServer.Listener.Addr().String()
	var assets fs.FS = fstest.MapFS{}
	if os.Getenv("VF_MCP_BROWSER_HOLD") == "1" {
		assets = os.DirFS(filepath.Join(dir, "web"))
	}
	router, server := NewServer(station, origin, assets)
	server.SetMCPGateway(gateway)
	httpServer.Config.Handler = router
	httpServer.Start()
	defer httpServer.Close()
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	call := func(client *http.Client, method, path string, body any, headers map[string]string) (int, map[string]json.RawMessage) {
		t.Helper()
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		r, err := http.NewRequestWithContext(ctx, method, httpServer.URL+path, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Origin", origin)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		response, err := client.Do(r)
		if err != nil {
			t.Fatal("test HTTP request failed")
		}
		defer response.Body.Close()
		var out map[string]json.RawMessage
		if json.NewDecoder(response.Body).Decode(&out) != nil {
			t.Fatal("invalid HTTP response", response.StatusCode)
		}
		return response.StatusCode, out
	}
	status, login := call(browser, "POST", "/api/login", map[string]string{"username": peer.Username, "password": peer.Password}, nil)
	if status != 201 || login["access_token"] != nil {
		t.Fatal("member browser login failed or leaked secret", status)
	}
	status, me := call(browser, "GET", "/api/me", nil, nil)
	if status != 200 || !strings.Contains(string(me["roles"]), "member") || strings.Contains(string(me["roles"]), "admin") {
		t.Fatal("member UI identity failed", status)
	}
	type issuance struct {
		Credential struct {
			ID       string `json:"credential_id"`
			Revision int    `json:"revision"`
		} `json:"credential"`
		Secret  string `json:"secret"`
		Created bool   `json:"created"`
	}
	create := func(client *http.Client) issuance {
		t.Helper()
		status, out := call(client, "POST", "/studio/mcp-credentials/v1", map[string]any{"label": "Integration", "client_id": "workbuddy", "ttl_days": 7}, map[string]string{"Idempotency-Key": uuid.NewString()})
		b, _ := json.Marshal(out)
		var v issuance
		_ = json.Unmarshal(b, &v)
		if status != 201 || !v.Created || v.Secret == "" {
			t.Fatal("browser credential issuance failed", status)
		}
		return v
	}
	one, two := create(browser), create(browser)
	status, metadata := call(browser, "GET", "/studio/mcp-credentials/v1", nil, nil)
	listed, _ := json.Marshal(metadata)
	if status != 200 || bytes.Contains(listed, []byte(one.Secret)) || bytes.Contains(listed, []byte(two.Secret)) {
		t.Fatal("metadata leaked secret", status)
	}
	rpc := func(token, path, method string, params any) (int, map[string]json.RawMessage) {
		return call(&http.Client{Timeout: 10 * time.Second}, "POST", path, map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}, map[string]string{"Authorization": "Bearer " + token})
	}
	for _, path := range []string{"/mcp", "/studio/mcp/portable-v1"} {
		for _, method := range []string{"initialize", "tools/list"} {
			params := map[string]any{}
			if method == "initialize" {
				params["protocolVersion"] = "2025-06-18"
			}
			status, result := rpc(one.Secret, path, method, params)
			if method == "tools/list" {
				directory, _ := json.Marshal(result)
				visibleName := "project.list"
				if path != "/mcp" {
					visibleName = "project__list"
				}
				if !bytes.Contains(directory, []byte(visibleName)) {
					t.Fatal("expected Project tool not discovered")
				}
			}
			if status != 200 {
				t.Fatal("new credential protocol failed", path, method, status)
			}
		}
		name := "project.list"
		if path != "/mcp" {
			name = "project__list"
		}
		status, result := rpc(one.Secret, path, "tools/call", map[string]any{"name": name, "arguments": map[string]any{}})
		raw, _ := json.Marshal(result)
		if status != 200 || !bytes.Contains(raw, []byte(visible)) || bytes.Contains(raw, []byte(private)) || bytes.Contains(raw, []byte(foreign)) {
			t.Fatal("real Project visibility failed", path, status)
		}
	}
	for _, pid := range []string{private, foreign} {
		status, _ := rpc(one.Secret, "/mcp", "tools/call", map[string]any{"name": "project.open", "arguments": map[string]any{"project_id": pid}})
		if status != 403 {
			t.Fatal("Project ACL failed", status)
		}
	}
	status, _ = call(&http.Client{}, "POST", "/studio/mcp-credentials/v1", map[string]any{"label": "recursive", "client_id": "workbuddy", "ttl_days": 7}, map[string]string{"Authorization": "Bearer " + one.Secret, "Idempotency-Key": uuid.NewString()})
	if status < 400 {
		t.Fatal("MCP credential minted another credential")
	}
	status, _ = call(browser, "POST", "/studio/mcp-credentials/v1/"+one.Credential.ID+"/revoke", map[string]any{}, map[string]string{"If-Match": "\"1\""})
	if status != 200 {
		t.Fatal("browser revoke failed", status)
	}
	before := businessCalls.Load()
	status, _ = rpc(one.Secret, "/mcp", "tools/call", map[string]any{"name": "project.list", "arguments": map[string]any{}})
	if status != 401 || businessCalls.Load() != before {
		t.Fatal("revoked credential dispatched business work", status)
	}
	status, _ = rpc(two.Secret, "/mcp", "tools/call", map[string]any{"name": "project.list", "arguments": map[string]any{}})
	if status != 200 {
		t.Fatal("unrelated credential revoked", status)
	}
	status, _ = call(browser, "GET", "/api/me", nil, nil)
	if status != 200 {
		t.Fatal("browser session revoked", status)
	}

	// The new member is created and activated through the actual Studio/Core
	// boundary. No SQL identity insertion or role conversion supplies this actor.
	adminJar, _ := cookiejar.New(nil)
	adminBrowser := &http.Client{Jar: adminJar, Timeout: 10 * time.Second}
	status, _ = call(adminBrowser, "POST", "/api/login", map[string]string{"username": peer.AdminUsername, "password": peer.AdminPassword}, nil)
	if status != 201 {
		t.Fatal("administrator browser login failed", status)
	}
	status, createdMember := call(adminBrowser, "POST", "/studio/local-members/v1", map[string]string{"username": "studio-new-member"}, map[string]string{"Idempotency-Key": uuid.NewString()})
	if status != 201 {
		t.Fatal("Studio member creation failed", status)
	}
	var newMember struct {
		UserID   string `json:"user_id"`
		Revision int    `json:"revision"`
	}
	var activationCode string
	if json.Unmarshal(createdMember["member"], &newMember) != nil || json.Unmarshal(createdMember["activation_code"], &activationCode) != nil || activationCode == "" {
		t.Fatal("invalid member creation response")
	}
	status, roster := call(adminBrowser, "GET", "/studio/local-members/v1", nil, nil)
	rawRoster, _ := json.Marshal(roster)
	if status != 200 || bytes.Contains(rawRoster, []byte(activationCode)) {
		t.Fatal("member roster leaked activation", status)
	}
	newPassword := uuid.NewString()
	status, _ = call(&http.Client{Timeout: 10 * time.Second}, "POST", "/studio/member-activation/v1", map[string]string{"username": "studio-new-member", "activation_code": activationCode, "password": newPassword}, nil)
	if status != 201 {
		t.Fatal("Studio activation failed", status)
	}
	newJar, _ := cookiejar.New(nil)
	newBrowser := &http.Client{Jar: newJar, Timeout: 10 * time.Second}
	status, _ = call(newBrowser, "POST", "/api/login", map[string]string{"username": "studio-new-member", "password": newPassword}, nil)
	if status != 201 {
		t.Fatal("new member could not use normal login", status)
	}
	status, newMe := call(newBrowser, "GET", "/api/me", nil, nil)
	if status != 200 || !strings.Contains(string(newMe["roles"]), "member") || strings.Contains(string(newMe["roles"]), "admin") {
		t.Fatal("new member role mismatch", status)
	}
	status, _ = call(newBrowser, "GET", "/studio/local-members/v1", nil, nil)
	if status != 403 {
		t.Fatal("new member could read manager roster", status)
	}
	fresh := create(newBrowser)
	status, newProjects := rpc(fresh.Secret, "/mcp", "tools/call", map[string]any{"name": "project.list", "arguments": map[string]any{}})
	rawProjects, _ := json.Marshal(newProjects)
	if status != 200 || bytes.Contains(rawProjects, []byte(visible)) || bytes.Contains(rawProjects, []byte(private)) || bytes.Contains(rawProjects, []byte(foreign)) || !bytes.Contains(rawProjects, []byte(`"items":[]`)) {
		t.Fatal("new member empty authorized project query failed", status)
	}
	status, _ = call(adminBrowser, "POST", "/studio/local-members/v1/"+newMember.UserID+"/disable", map[string]any{}, map[string]string{"If-Match": "\"2\""})
	if status != 200 {
		t.Fatal("administrator member disable failed", status)
	}
	before = businessCalls.Load()
	status, _ = rpc(fresh.Secret, "/mcp", "tools/call", map[string]any{"name": "project.list", "arguments": map[string]any{}})
	if status != 401 || businessCalls.Load() != before {
		t.Fatal("disabled new member reached project", status)
	}
	status, _ = call(browser, "GET", "/api/me", nil, nil)
	if status != 200 {
		t.Fatal("other member session was affected", status)
	}

	if os.Getenv("VF_MCP_BROWSER_HOLD") == "1" {
		nonce := uuid.NewString()
		config, _ := json.Marshal(map[string]string{"url": httpServer.URL, "username": peer.Username, "password": peer.Password, "nonce": nonce, "admin_username": peer.AdminUsername, "admin_password": peer.AdminPassword})
		pending := filepath.Join(dir, "browser.pending")
		if os.WriteFile(pending, config, 0600) != nil || os.Rename(pending, filepath.Join(dir, "browser.json")) != nil {
			t.Fatal("private browser handoff failed")
		}
		defer os.Remove(filepath.Join(dir, "browser.json"))
		timer := time.NewTimer(12 * time.Minute)
		defer timer.Stop()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		finished := false
		for !finished {
			select {
			case <-timer.C:
				t.Fatal("browser verification timed out")
			case <-ctx.Done():
				t.Fatal("browser context expired")
			case <-tick.C:
				b, e := os.ReadFile(filepath.Join(dir, "browser-result.json"))
				if e != nil {
					continue
				}
				var receipt struct {
					Nonce  string `json:"nonce"`
					Passed bool   `json:"passed"`
				}
				if json.Unmarshal(b, &receipt) != nil || receipt.Nonce != nonce || !receipt.Passed {
					t.Fatal("browser verification failed")
				}
				finished = true
			}
		}
		status, rows := call(browser, "GET", "/studio/mcp-credentials/v1", nil, nil)
		var items []struct {
			Label     string     `json:"label"`
			RevokedAt *time.Time `json:"revoked_at"`
		}
		if status != 200 || json.Unmarshal(rows["items"], &items) != nil {
			t.Fatal("browser state could not be read back")
		}
		found := false
		for _, item := range items {
			if item.Label == "Browser verification" && item.RevokedAt != nil {
				found = true
			}
		}
		if !found {
			t.Fatal("browser-created credential revocation was not persisted")
		}
	}
	if artifactCalls.Load() != 0 {
		t.Fatal("read-only verification invoked Artifact")
	}
}
