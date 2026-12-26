package web

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
)

func TestArtifactWebUploadScope(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	draft, upload := id(), id()
	base := "/v2/artifacts/uploads/" + upload
	var denied atomic.Bool
	var puts atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := r.Header.Get("X-Request-Id")
		w.Header().Set("X-Request-Id", rid)
		w.Header().Set("Content-Type", "application/json")
		reply := json.NewEncoder(w)
		switch r.URL.Path {
		case base + "/scope":
			if r.Method != "GET" || r.Header.Get("X-World-Draft-Id") != "" || r.Header.Get("X-Studio-Client") != "" {
				t.Error("untrusted scope")
			}
			reply.Encode(map[string]any{"upload_id": upload, "world_draft_id": draft, "size": 4})
		case "/internal/v1/world/authorize_draft_media":
			if denied.Load() {
				w.WriteHeader(403)
				reply.Encode(map[string]string{"request_id": rid, "code": "PERMISSION_DENIED", "message": "internal"})
				return
			}
			reply.Encode(map[string]any{"allowed": true, "world_draft_id": draft, "action": "write"})
		case base + "/content":
			puts.Add(1)
			b, _ := io.ReadAll(r.Body)
			if r.Method != "PUT" || r.Header.Get("X-World-Draft-Id") != draft || r.Header.Get("X-Project-Id") != "" || string(b) != "data" {
				t.Error("wrong transfer")
			}
			reply.Encode(map[string]string{"upload_id": upload, "version_id": id(), "artifact_id": id(), "state": "prepared", "content_path": base + "/content"})
		default:
			t.Error("unexpected upstream request", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer backend.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_ARTIFACT_URL", backend.URL)
	t.Setenv("STUDIO_WORLD_SERVICE_URL", backend.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
	reg, _ := json.Marshal(mcp.ServiceRegistration{Domain: "artifact", Endpoint: backend.URL + "/mcp", HealthEndpoint: backend.URL + "/health", Version: "0.3.5", UpdatedAt: time.Now().UTC().Format(time.RFC3339), Tools: []mcp.ToolDefinition{{Name: "artifact.write", Description: "fixture", InputSchema: map[string]any{"type": "object"}}}})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	registry := grpc.NewServer()
	data := &domainRegistry{videoRegistry: videoRegistry{registration: reg}, domain: "artifact"}
	pb.RegisterKVServer(registry, data)
	pb.RegisterWatchServer(registry, data)
	go registry.Serve(listener)
	defer registry.Stop()
	cli, err := clientv3.New(clientv3.Config{Endpoints: []string{listener.Addr().String()}, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	g := mcp.NewGatewayWithClient(cli)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err = g.StartDiscovery(ctx); err != nil {
		t.Fatal(err)
	}
	engine, s := NewServer(bearerStation(t, "fixture"), "https://studio.example", fstest.MapFS{})
	s.SetMCPGateway(g)
	server := httptest.NewServer(engine)
	defer server.Close()
	check := func(method, path, header string, want int, code string) {
		t.Helper()
		req, _ := http.NewRequest(method, server.URL+path, strings.NewReader("data"))
		req.Header.Set("Authorization", "Bearer fixture")
		if header != "" {
			req.Header.Set(header, id())
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want || !strings.Contains(string(b), code) || strings.Contains(string(b), "internal") {
			t.Fatalf("%s: %d %s", path, res.StatusCode, b)
		}
	}
	check("GET", base+"/scope", "", 400, "INVALID_ARGUMENT")
	check("PUT", base+"/content", "X-Project-Id", 400, "INVALID_ARGUMENT")
	check("PUT", base+"/content", "X-World-Draft-Id", 400, "INVALID_ARGUMENT")
	denied.Store(true)
	check("PUT", base+"/content", "", 403, "PERMISSION_DENIED")
	denied.Store(false)
	check("PUT", base+"/content", "", 200, upload)
	if puts.Load() != 1 {
		t.Fatal("unexpected content writes", puts.Load())
	}
}
