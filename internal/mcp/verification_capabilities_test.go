package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func verificationRegistryResponse(t *testing.T, version string) *clientv3.GetResponse {
	t.Helper()
	resp := &clientv3.GetResponse{Header: &pb.ResponseHeader{Revision: 1}, Count: 2}
	for _, domain := range []string{"project", "artifact"} {
		r := ServiceRegistration{Domain: domain, Endpoint: "http://fixture.invalid/mcp", HealthEndpoint: "http://fixture.invalid/health", Version: version, UpdatedAt: "2026-11-21T00:00:00Z", Tools: []ToolDefinition{
			{Name: domain + ".write", Description: "fixture write", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
			{Name: domain + ".read", Description: "fixture read", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
		}}
		raw, e := json.Marshal(r)
		if e != nil {
			t.Fatal(e)
		}
		resp.Kvs = append(resp.Kvs, &mvccpb.KeyValue{Key: []byte(ServicesPrefix + domain), Value: raw})
	}
	return resp
}

func TestVerificationCapabilityBoundaryStableFactsAndChanges(t *testing.T) {
	r := verificationRegistryResponse(t, "1.0.0")
	digest, e := verificationCapabilityDigest(r, []string{"artifact", "project"})
	if e != nil || len(digest) != 64 {
		t.Fatal("valid registry rejected", e)
	}
	for _, kv := range r.Kvs {
		var entry ServiceRegistration
		_ = json.Unmarshal(kv.Value, &entry)
		entry.Endpoint, entry.HealthEndpoint, entry.UpdatedAt = "https://changed.invalid/mcp", "https://changed.invalid/health", "2026-11-21T02:00:00Z"
		entry.Tools[0], entry.Tools[1] = entry.Tools[1], entry.Tools[0]
		kv.Value, _ = json.Marshal(entry)
	}
	r.Kvs[0], r.Kvs[1] = r.Kvs[1], r.Kvs[0]
	r.Header.Revision++
	if other, e := verificationCapabilityDigest(r, []string{"project", "artifact"}); e != nil || other != digest {
		t.Fatal("heartbeat/address/order changed capability facts", e)
	}
	for _, mutate := range []func(*ServiceRegistration){
		func(v *ServiceRegistration) { v.Version = "1.1.0" },
		func(v *ServiceRegistration) { v.Tools[0].Description = "changed tool contract" },
		func(v *ServiceRegistration) { v.Tools[0].InputSchema["required"] = []string{"name"} },
	} {
		r := verificationRegistryResponse(t, "1.0.0")
		var entry ServiceRegistration
		_ = json.Unmarshal(r.Kvs[0].Value, &entry)
		mutate(&entry)
		r.Kvs[0].Value, _ = json.Marshal(entry)
		if other, e := verificationCapabilityDigest(r, []string{"artifact", "project"}); e != nil || other == digest {
			t.Fatal("tool/version change did not change facts", e)
		}
	}
}

func TestVerificationCapabilityBoundaryRejectsIncompleteRegistry(t *testing.T) {
	for _, mutate := range []func(*clientv3.GetResponse){
		func(r *clientv3.GetResponse) { r.Header = nil },
		func(r *clientv3.GetResponse) { r.Header.Revision = 0 },
		func(r *clientv3.GetResponse) { r.More = true },
		func(r *clientv3.GetResponse) { r.Count++ },
		func(r *clientv3.GetResponse) { r.Kvs[0] = nil },
		func(r *clientv3.GetResponse) { r.Kvs = r.Kvs[:1]; r.Count = 1 },
		func(r *clientv3.GetResponse) { r.Kvs[1] = r.Kvs[0] },
		func(r *clientv3.GetResponse) { r.Kvs[0].Key = []byte(ServicesPrefix + "other") },
		func(r *clientv3.GetResponse) { r.Kvs[0].Value = []byte(`null`) },
		func(r *clientv3.GetResponse) { r.Kvs[0].Value = []byte(`{"unexpected":true}`) },
		func(r *clientv3.GetResponse) { r.Kvs[0].Value = []byte(strings.Repeat(" ", 65537)) },
		func(r *clientv3.GetResponse) {
			for len(r.Kvs) < 257 {
				r.Kvs = append(r.Kvs, r.Kvs[0])
			}
			r.Count = 257
		},
	} {
		r := verificationRegistryResponse(t, "1.0.0")
		mutate(r)
		if _, e := verificationCapabilityDigest(r, []string{"project", "artifact"}); !errors.Is(e, ErrVerificationRegistry) {
			t.Fatal("incomplete or malformed directory accepted", e)
		}
	}
	for _, domains := range [][]string{nil, {"project", "project"}, {"https://fixture.invalid"}, {"missing"}} {
		if _, e := verificationCapabilityDigest(verificationRegistryResponse(t, "1.0.0"), domains); !errors.Is(e, ErrVerificationRegistry) {
			t.Fatal("client-selected/missing domains accepted", e)
		}
	}
	var g *Gateway
	if _, e := g.CurrentVerificationCapabilities(t.Context(), []string{"project"}); !errors.Is(e, ErrVerificationRegistry) {
		t.Fatal("nil gateway accepted")
	}
}

// Explicit etcd wire fixture: exercises the real client request, not a real
// registry or a desktop result. All I/O is in-memory, with no socket listener.
type verificationRegistryFixture struct {
	pb.UnimplementedKVServer
	mu       sync.Mutex
	response *clientv3.GetResponse
	denied   bool
	requests []*pb.RangeRequest
}

func (f *verificationRegistryFixture) Range(_ context.Context, r *pb.RangeRequest) (*pb.RangeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r)
	if f.denied {
		return nil, status.Error(codes.PermissionDenied, "fixture denied")
	}
	return (*pb.RangeResponse)(f.response), nil
}

func TestVerificationCapabilityFreshLinearizableWireAndNoCacheFallback(t *testing.T) {
	listener := bufconn.Listen(2 << 20)
	server := grpc.NewServer()
	f := &verificationRegistryFixture{response: verificationRegistryResponse(t, "1.0.0")}
	pb.RegisterKVServer(server, f)
	go server.Serve(listener)
	t.Cleanup(server.Stop)
	t.Cleanup(func() { _ = listener.Close() })
	client, e := clientv3.New(clientv3.Config{Endpoints: []string{"http://fixture.invalid:2379"}, DialTimeout: time.Second, DialOptions: []grpc.DialOption{grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() })}})
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	g := NewGatewayWithClient(client)
	first, e := g.CurrentVerificationCapabilities(t.Context(), []string{"project", "artifact"})
	if e != nil {
		t.Fatal("fresh wire read failed", e)
	}
	f.mu.Lock()
	f.response = verificationRegistryResponse(t, "2.0.0")
	f.mu.Unlock()
	second, e := g.CurrentVerificationCapabilities(t.Context(), []string{"project", "artifact"})
	if e != nil || first == second {
		t.Fatal("old registry success reused", e)
	}
	f.mu.Lock()
	f.denied = true
	f.mu.Unlock()
	g.services["project"] = ServiceRegistration{Domain: "project", Version: "cached-success"}
	if _, e := g.CurrentVerificationCapabilities(t.Context(), []string{"project", "artifact"}); !errors.Is(e, ErrVerificationRegistry) {
		t.Fatal("failure used gateway cache", e)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 3 {
		t.Fatal("missing fresh read or unexpected retry", len(f.requests))
	}
	for _, r := range f.requests {
		if string(r.Key) != ServicesPrefix || string(r.RangeEnd) != clientv3.GetPrefixRangeEnd(ServicesPrefix) || r.Limit != 257 || r.Serializable || r.Revision != 0 {
			t.Fatal("registry read was unbounded, stale or wrong prefix")
		}
	}
}
