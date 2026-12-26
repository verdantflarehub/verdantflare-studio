package web

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
)

type videoRegistry struct {
	pb.UnimplementedKVServer
	pb.UnimplementedWatchServer
	registration []byte
	domain       string
}

func (v *videoRegistry) Watch(stream pb.Watch_WatchServer) error {
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (v *videoRegistry) Range(context.Context, *pb.RangeRequest) (*pb.RangeResponse, error) {
	domain := v.domain
	if domain == "" {
		domain = "video"
	}
	return &pb.RangeResponse{Header: &pb.ResponseHeader{Revision: 1}, Kvs: []*mvccpb.KeyValue{{Key: []byte(mcp.ServicesPrefix + domain), Value: v.registration}}}, nil
}

func TestVideoResultRejectsLegacyDownloadThroughStudio(t *testing.T) {
	testLegacyResultDownloadThroughStudio(t, "video", "video.result", "")
}
func TestMusicReportDownloadThroughStudio(t *testing.T) {
	testLegacyResultDownloadThroughStudio(t, "music", "music.generate", "/mcp-content/music")
}
func testLegacyResultDownloadThroughStudio(t *testing.T, domain, tool, prefix string) {
	t.Setenv("STUDIO_BEARER_TOKEN", "studio-secret")
	t.Setenv("STUDIO_"+strings.ToUpper(domain)+"_TOKEN", "video-secret")
	internalPath := "/artifacts/art_" + strings.Repeat("a", 32) + "/content"
	path := prefix + internalPath
	upstreamCalls := 0
	mediaType := "video/mp4"
	if domain == "music" {
		mediaType = "text/plain"
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		if r.Header.Get("Authorization") != "Bearer video-secret" || r.Header.Get("Cookie") != "" {
			t.Error("external credentials forwarded")
		}
		if r.URL.Path == "/mcp" {
			if domain == "music" {
				// Exceed the host's ordinary write deadline without slow tests.
				time.Sleep(200 * time.Millisecond)
			}
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{"structuredContent": map[string]string{"download_path": internalPath, "media_type": mediaType}}})
			return
		}
		if r.URL.Path != internalPath {
			t.Error("unexpected downstream path", r.URL.Path)
		}
		w.Header().Set("Content-Type", mediaType)
		http.ServeContent(w, r, "clip.mp4", time.Time{}, strings.NewReader("video-bytes"))
	}))
	defer upstream.Close()
	registration, _ := json.Marshal(mcp.ServiceRegistration{Domain: domain, Endpoint: upstream.URL + "/mcp", HealthEndpoint: upstream.URL + "/health", Version: "1.0.0", UpdatedAt: time.Now().UTC().Format(time.RFC3339), Tools: []mcp.ToolDefinition{{Name: tool, Description: "Result", InputSchema: map[string]any{"type": "object"}}}})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	registry := grpc.NewServer()
	registryData := &videoRegistry{registration: registration, domain: domain}
	pb.RegisterKVServer(registry, registryData)
	pb.RegisterWatchServer(registry, registryData)
	go registry.Serve(listener)
	defer registry.Stop()
	cli, err := clientv3.New(clientv3.Config{Endpoints: []string{listener.Addr().String()}, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	gateway := mcp.NewGatewayWithClient(cli)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := gateway.StartDiscovery(ctx); err != nil {
		t.Fatal(err)
	}
	station := bearerStation(t, "studio-secret")
	router, server := NewServer(station, "https://studio.example", fstest.MapFS{})
	server.SetMCPGateway(gateway)
	host := httptest.NewUnstartedServer(router)
	if domain == "music" {
		host.Config.WriteTimeout = 100 * time.Millisecond
	}
	host.Start()
	defer host.Close()
	call := func(method, target, auth, body, origin, site, byteRange string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, host.URL+target, strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := host.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return resp, b
	}
	for _, tc := range []struct {
		name, auth   string
		status, code int
	}{
		{tool, "Bearer studio-secret", 400, -32602},
		{domain + ".unregistered", "Bearer studio-secret", 403, -32602},
		{"video.import_status", "Bearer studio-secret", 403, -32602},
		{tool, "", 403, -32000},
		{tool, "Bearer wrong", 401, -32000},
	} {
		request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"studio.invoke_tool","arguments":{"name":"` + tc.name + `","arguments":{"options":[{"content_base64":"private-marker"}]}}}}`
		resp, body := call("POST", "/mcp", tc.auth, request, "", "", "")
		var reply struct {
			Error struct {
				Code    int
				Message string
			}
			Result json.RawMessage
		}
		if resp.StatusCode != tc.status || upstreamCalls != 0 || strings.Contains(string(body), "private-marker") {
			t.Fatal("dynamic media rejection", tc.name, resp.StatusCode, tc.status, upstreamCalls)
		}
		if json.Unmarshal(body, &reply) != nil || reply.Result != nil || reply.Error.Code != tc.code ||
			(reply.Error.Message == mcp.ErrInvalidMediaArguments.Error()) != (tc.status == 400) {
			t.Fatal("unexpected invocation error", tc.name, tc.status, reply.Error.Code)
		}
	}
	resp, body := call("POST", "/mcp", "Bearer studio-secret", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":{"task_id":"existing-task"}}}`, "", "", "")
	var result struct {
		Result struct {
			StructuredContent struct {
				DownloadPath string `json:"download_path"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if domain == "video" {
		var failure struct {
			Error struct {
				Code int `json:"code"`
			} `json:"error"`
			Result json.RawMessage `json:"result"`
		}
		if resp.StatusCode != http.StatusBadGateway || json.Unmarshal(body, &failure) != nil ||
			failure.Error.Code != -32603 || failure.Result != nil || strings.Contains(string(body), internalPath) {
			t.Fatal("legacy result not rejected safely", resp.StatusCode, string(body))
		}
		before := upstreamCalls
		for _, header := range []string{"", "bytes=0-4", "bytes=500-"} {
			resp, body = call("GET", path, "Bearer studio-secret", "", "", "", header)
			if resp.StatusCode != 410 || len(body) != 0 || upstreamCalls != before {
				t.Fatal("legacy download", resp.StatusCode)
			}
		}
	} else {
		if resp.StatusCode != 200 || json.Unmarshal(body, &result) != nil || result.Result.StructuredContent.DownloadPath != path {
			t.Fatal("result lookup failed", string(body))
		}
		for _, tc := range []struct {
			rangeHeader, want string
			code              int
		}{{"", "video-bytes", 200}, {"bytes=0-4", "video", 206}, {"bytes=500-", "", 416}} {
			resp, body = call("GET", result.Result.StructuredContent.DownloadPath, "Bearer studio-secret", "", "", "", tc.rangeHeader)
			if resp.StatusCode != tc.code || string(body) != tc.want {
				t.Fatalf("download: %d %q", resp.StatusCode, body)
			}
			if tc.code != 416 && (resp.Header.Get("Content-Type") != mediaType || resp.Header.Get("Content-Disposition") != "attachment" || resp.Header.Get("Cache-Control") != "no-store") {
				t.Fatal("download headers lost")
			}
		}
	}
	before := upstreamCalls
	for _, tc := range []struct {
		path, auth, body, origin, site string
		code                           int
	}{
		{path, "", "", "https://studio.example", "", 401},
		{path, "Bearer wrong", "", "", "", 401},
		{path, "Bearer studio-secret", "", "https://other.example", "", 403},
		{path, "Bearer studio-secret", "", "", "cross-site", 403},
		{path, "Bearer studio-secret", "", "", "same-site", 403},
		{path + "?url=http://other.example", "Bearer studio-secret", "", "", "", 400},
		{strings.Replace(path, "art_", "art_%61", 1), "Bearer studio-secret", "", "", "", 400},
		{path, "Bearer studio-secret", "{}", "", "", 400},
		{"/artifacts/0199c0a0-0000-7000-8000-000000000021/content", "Bearer studio-secret", "", "", "", 400},
		{"/v2/artifacts/0199c0a0-0000-7000-8000-000000000021/content", "Bearer studio-secret", "", "", "", 400},
		{"/runtime-artifacts/art_" + strings.Repeat("a", 32) + "/content", "Bearer studio-secret", "", "", "", 404},
	} {
		resp, _ = call("GET", tc.path, tc.auth, tc.body, tc.origin, tc.site, "")
		if resp.StatusCode != tc.code {
			t.Errorf("%s: got %d want %d", tc.path, resp.StatusCode, tc.code)
		}
	}
	if upstreamCalls != before {
		t.Fatal("denied request reached Video")
	}
}
