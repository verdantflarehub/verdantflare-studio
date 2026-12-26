package mcp

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
)

func TestDesktopVideoRegistryBoundaryActualDefinitions(t *testing.T) {
	r := desktopVideoRegistration(t)
	r.Endpoint, r.HealthEndpoint, r.UpdatedAt = "https://video.test/mcp", "https://video.test/health", "2026-11-24T00:00:00Z"
	if !validRegistration(ServicesPrefix+"video", r) {
		t.Fatal("actual Video definitions rejected by production discovery")
	}
	for _, name := range []string{"video..status", "video.", ".video.status", "video.depth/generate", "video.Depth.generate", "video.depth-generate", "video.depth.generate\n", "other.status", "video.hidden"} {
		bad := r
		bad.Tools = []ToolDefinition{{Name: name, InputSchema: map[string]any{"type": "object"}}}
		if validRegistration(ServicesPrefix+"video", bad) {
			t.Fatal("invalid name or unknown empty description accepted", name)
		}
	}
	for _, domain := range []string{"project", "image", "speech", "music"} {
		bad := r
		bad.Domain = domain
		bad.Tools = []ToolDefinition{{Name: domain + ".status", InputSchema: map[string]any{"type": "object"}}}
		if validRegistration(ServicesPrefix+domain, bad) {
			t.Fatal("unrelated empty-description policy changed", domain)
		}
	}
	duplicate := r
	duplicate.Tools = append(append([]ToolDefinition{}, r.Tools...), r.Tools[0])
	if validRegistration(ServicesPrefix+"video", duplicate) || validRegistration(ServicesPrefix+"other", r) {
		t.Fatal("duplicate or wrong key accepted")
	}
}

type videoRegistryFixture struct {
	pb.UnimplementedKVServer
	registration ServiceRegistration
}

func (f *videoRegistryFixture) Range(_ context.Context, in *pb.RangeRequest) (*pb.RangeResponse, error) {
	raw, _ := json.Marshal(f.registration)
	return &pb.RangeResponse{Header: &pb.ResponseHeader{Revision: 1}, Kvs: []*mvccpb.KeyValue{{Key: []byte(ServicesPrefix + "video"), Value: raw}}}, nil
}

// Real clientv3 snapshot and real Gateway TLS dispatch, with explicit registry
// and media protocol fixtures. This does not claim deployed-service acceptance.
func TestDesktopVideoRegistryDiscoveryAndMultisegmentDispatch(t *testing.T) {
	r := desktopVideoRegistration(t)
	var calls int
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls++
		if request.Header.Get("Authorization") != "Bearer "+strings.Repeat("v", 32) {
			t.Error("wrong internal service identity")
		}
		var rpc struct {
			ID     string `json:"id"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if json.NewDecoder(request.Body).Decode(&rpc) != nil || rpc.Params.Name != "video.depth.status" {
			t.Error("multisegment name did not reach the original peer")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": map[string]any{"content": []any{}, "structuredContent": map[string]any{"task_id": "original-task"}}})
	}))
	defer peer.Close()
	r.Endpoint, r.HealthEndpoint, r.UpdatedAt = peer.URL+"/mcp", peer.URL+"/health", "2026-11-24T00:00:00Z"
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	pb.RegisterKVServer(server, &videoRegistryFixture{registration: r})
	go server.Serve(listener)
	t.Cleanup(server.Stop)
	t.Cleanup(func() { _ = listener.Close() })
	client, err := clientv3.New(clientv3.Config{Endpoints: []string{"http://registry.test:2379"}, DialTimeout: time.Second, DialOptions: []grpc.DialOption{grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() })}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	g := NewGatewayWithClient(client)
	g.httpClient = peer.Client()
	if _, err = g.snapshot(t.Context()); err != nil || len(g.ListTools()) != 44 {
		t.Fatal("real snapshot failed to admit actual full directory", err)
	}
	_, expected, _ := videoDefinitions(r)
	_, actual, err := videoDefinitions(g.videoSnapshot())
	if err != nil || actual != expected {
		t.Fatal("registry changed original tool definitions")
	}
	t.Setenv("STUDIO_VIDEO_TOKEN", strings.Repeat("v", 32))
	definition := ToolDefinition{}
	for _, tool := range r.Tools {
		if tool.Name == "video.depth.status" {
			definition = tool
		}
	}
	if _, status, err := g.callPinned(t.Context(), definition.Name, map[string]any{"video_task_id": "original-task"}, map[string]string{"X-Request-Id": "original-request"}, r.Version, imageDefinitionSHA(definition)); err != nil || status != 200 || calls != 1 {
		t.Fatal("registered multisegment dispatch failed", status, err)
	}
	for _, name := range []string{"video..status", "video.hidden", "video.depth.status.extra"} {
		if _, _, err := g.callPinned(t.Context(), name, nil, nil, r.Version, ""); err == nil || calls != 1 {
			t.Fatal("invalid or unregistered call reached peer")
		}
	}
}
