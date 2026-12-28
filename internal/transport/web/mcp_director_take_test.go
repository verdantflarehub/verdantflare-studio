package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopoauth"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
)

type directorReadRegistry struct {
	videoRegistry
	entries []*mvccpb.KeyValue
}

func (r *directorReadRegistry) Range(context.Context, *pb.RangeRequest) (*pb.RangeResponse, error) {
	return &pb.RangeResponse{Header: &pb.ResponseHeader{Revision: 1}, Kvs: r.entries}, nil
}

// Verify the site route with a real gateway and local test peers. The only
// business call allowed is a read of the authorized, immutable document.
func TestSiteDirectorHandoff(t *testing.T) {
	const origin = "https://studio.example"
	f := newBlenderBridgeFixture(t)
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
	load := func(file string) []byte {
		b, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	const task = "vec-20260101010101-9999"
	doc := []byte(`{"kind":"project-content","schema_version":1,"category":"ai_short_drama","overview":"DO_NOT_ECHO",
        "ai_short_drama":{"episodes":[{"key":"EP1","scenes":[{"key":"SC1","shots":[{"key":"S1",
        "run_ref":{"service_id":"video","run_id":"` + task + `"},"versions":[{"purpose":"keyframe"}]}]}]}]}}`)
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	ref := map[string]any{"store_id": id(), "artifact_id": id(), "version_id": id()}
	acl := map[string]any{"project_id": id(), "project_revision_id": id()}
	args := map[string]any{"mode": "text", "content_ref": ref, "access": acl}
	in, err := json.Marshal(map[string]any{"name": "artifact.read", "arguments": args, "director_take": task})
	if err != nil {
		t.Fatal(err)
	}
	argText, _ := json.Marshal(args)
	var count, checks atomic.Int32
	var deny, readError atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", r.Header.Get("X-Request-Id"))
		payload, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-User-Id") != f.user || r.Header.Get("X-Organization-Id") != f.org {
			t.Error("authority")
		}
		if r.URL.Path == "/internal/v1/project/authorize_content" {
			checks.Add(1)
			if !bytes.Contains(payload, []byte(acl["project_revision_id"].(string))) || !bytes.Contains(payload, []byte(ref["version_id"].(string))) {
				t.Error("wrong authority")
			}
			fmt.Fprintf(w, `{"allowed":%t}`, !deny.Load())
			return
		}
		if r.URL.Path != "/mcp" || bytes.Contains(payload, []byte("director_take")) {
			t.Error("unknown call or leaked selector", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		var rpc struct {
			ID     any
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if json.Unmarshal(payload, &rpc) != nil || rpc.Params.Name != "artifact.read" {
			t.Error("unexpected action")
			w.WriteHeader(400)
			return
		}
		count.Add(1)
		a, _ := json.Marshal(rpc.Params.Arguments)
		if !bytes.Equal(a, argText) {
			t.Error("forward arguments")
		}
		v := map[string]any{"store_id": ref["store_id"], "artifact_id": ref["artifact_id"], "version_id": ref["version_id"], "sha256": fmt.Sprintf("%x", sha256.Sum256(doc)), "size": len(doc), "mime": "application/json"}
		data := map[string]any{"mode": "text", "text": string(doc), "version": v}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": map[string]any{"isError": readError.Load(), "structuredContent": data}})
	}))
	defer backend.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", backend.URL)
	t.Setenv("STUDIO_ARTIFACT_URL", backend.URL)
	r := &directorReadRegistry{}
	for _, d := range []string{"project", "artifact"} {
		t.Setenv("STUDIO_"+strings.ToUpper(d)+"_SERVICE_TOKEN", strings.Repeat("z", 32))
		var defs []mcp.ToolDefinition
		if e := json.Unmarshal(load("../../mcp/testdata/desktop-"+d+"-tools.json"), &defs); e != nil {
			t.Fatal(e)
		}
		reg, _ := json.Marshal(mcp.ServiceRegistration{Domain: d, Endpoint: backend.URL + "/mcp", HealthEndpoint: backend.URL + "/health", Version: "1.0.0", UpdatedAt: time.Now().UTC().Format(time.RFC3339), Tools: defs})
		r.entries = append(r.entries, &mvccpb.KeyValue{Key: []byte(mcp.ServicesPrefix + d), Value: reg})
	}
	conn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	registry := grpc.NewServer()
	pb.RegisterKVServer(registry, r)
	pb.RegisterWatchServer(registry, r)
	go registry.Serve(conn)
	defer registry.Stop()
	cli, err := clientv3.New(clientv3.Config{Endpoints: []string{conn.Addr().String()}, DialTimeout: 4 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	g := mcp.NewGatewayWithClient(cli)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if e := g.StartDiscovery(ctx); e != nil {
		t.Fatal(e)
	}
	f.server.SetMCPGateway(g)
	token := "vfma_" + strings.Repeat("x", 43)
	dir := f.call(t, "tools/list", "", "", token)
	if dir.Code != 200 || !strings.Contains(dir.Body.String(), "director_take") {
		t.Fatalf("catalog %d length %d", dir.Code, dir.Body.Len())
	}
	disc := f.call(t, "tools/call", "studio.discover_tools", `{"query":"导演收片"}`, token)
	if !strings.Contains(disc.Body.String(), "director_take") {
		t.Fatal("discovery")
	}
	bad := f.call(t, "tools/call", "studio.invoke_tool", string(in), "actual-member-token")
	if bad.Code != 403 || count.Load() != 0 {
		t.Fatal("non-site", bad.Code)
	}
	res := f.call(t, "tools/call", "studio.invoke_tool", string(in), token)
	if res.Code != 200 || !strings.Contains(res.Body.String(), "check_binding") || !strings.Contains(res.Body.String(), "pending_playback") || strings.Contains(res.Body.String(), "DO_NOT_ECHO") || count.Load() != 1 {
		t.Fatalf("status=%d acl=%d reads=%d", res.Code, checks.Load(), count.Load())
	}
	readError.Store(true)
	refused := f.call(t, "tools/call", "studio.invoke_tool", string(in), token)
	if !strings.Contains(refused.Body.String(), "isError") || strings.Contains(refused.Body.String(), "DO_NOT_ECHO") || strings.Contains(refused.Body.String(), "director_handoff") || count.Load() != 2 {
		t.Fatal("failed reads cannot return a document or handoff")
	}
	readError.Store(false)
	deny.Store(true)
	denied := f.call(t, "tools/call", "studio.invoke_tool", string(in), token)
	if denied.Code != 403 || count.Load() != 2 || checks.Load() != 3 || strings.Contains(denied.Body.String(), "director_handoff") {
		t.Fatalf("ACL denied %d calls=%d reads=%d", denied.Code, checks.Load(), count.Load())
	}
}
