package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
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

func TestArtifactWebDownload(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	draft, version := id(), id()
	path := "/v2/artifacts/" + version + "/content"
	query := "?store_id=" + id() + "&artifact_id=" + id() + "&world_draft_id=" + draft + "&world_draft_revision_id=" + id()
	for _, tc := range []struct {
		name         string
		size, status int
	}{
		{"matchingDraft", 4, 200}, {"emptyProject", 4, 400}, {"duplicateProject", 4, 400},
		{"valid", 40000, 200}, {"empty", 0, 200}, {"revoke", 4, 403}, {"revokeBeforeFirst", 40000, 403},
		{"revokePartial", 40000, 200}, {"corrupt", 4, 502}, {"wrongVersion", 4, 502}, {"wrongScope", 4, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := strings.Repeat("x", tc.size)
			var reads, checks atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rid := r.Header.Get("X-Request-Id")
				w.Header().Set("X-Request-Id", rid)
				switch r.URL.Path {
				case "/internal/v1/world/authorize_draft_media":
					check := checks.Add(1)
					w.Header().Set("Content-Type", "application/json")
					if reads.Load() > 0 && (tc.name == "revoke" || tc.name == "revokeBeforeFirst" || tc.name == "revokePartial" && check == 3) {
						w.WriteHeader(403)
						json.NewEncoder(w).Encode(map[string]string{"request_id": rid, "code": "PERMISSION_DENIED", "message": "internal"})
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"allowed": true, "world_draft_id": draft, "action": "read"})
				case path:
					reads.Add(1)
					filename, original := version, data
					if tc.name == "wrongVersion" {
						filename = id()
					}
					if tc.name == "corrupt" {
						original += "!"
					}
					w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
					w.Header().Set("Content-Length", fmt.Sprint(tc.size))
					w.Header().Set("Content-Type", "image/png")
					w.Header().Set("ETag", fmt.Sprintf("\"sha256-%x\"", sha256.Sum256([]byte(original))))
					io.WriteString(w, data)
				default:
					t.Error("unexpected request", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer backend.Close()
			server := newArtifactWebServer(t, backend)
			req, _ := http.NewRequest("GET", server.URL+path+query, nil)
			req.Header.Set("Authorization", "Bearer fixture")
			switch tc.name {
			case "matchingDraft":
				req.Header.Set("X-World-Draft-Id", draft)
			case "emptyProject", "duplicateProject":
				req.Header.Set("X-Project-Id", "")
				if tc.name == "duplicateProject" {
					req.Header.Add("X-Project-Id", id())
				}
			case "wrongScope":
				req.Header.Set("X-World-Draft-Id", id())
			}
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			wantReads := int32(1)
			if tc.status == 400 {
				wantReads = 0
				if checks.Load() != 0 {
					t.Errorf("unexpected draft authorizations: %d", checks.Load())
				}
			}
			if resp.StatusCode != tc.status || reads.Load() != wantReads {
				t.Fatalf("status %d reads %d checks %d bytes %d", resp.StatusCode, reads.Load(), checks.Load(), len(body))
			}
			wantChecks := int32(2)
			if tc.size > 32<<10 && tc.name != "revokeBeforeFirst" {
				wantChecks++
			}
			if (tc.status == 200 || tc.status == 403) && checks.Load() != wantChecks {
				t.Fatalf("authorization checks %d, want %d", checks.Load(), wantChecks)
			}
			if tc.name == "revokePartial" {
				if !errors.Is(err, io.ErrUnexpectedEOF) || string(body) != data[:32<<10] {
					t.Fatal("partial download", len(body), err)
				}
			} else if err != nil || tc.status == 200 && string(body) != data || tc.status != 200 && (!json.Valid(body) || resp.Header.Get("ETag") != "") {
				t.Fatal("invalid delivery", len(body), err, checks.Load())
			}
		})
	}
}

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
	server := newArtifactWebServer(t, backend)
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

func newArtifactWebServer(t *testing.T, backend *httptest.Server) *httptest.Server {
	t.Helper()
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", backend.URL)
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_ARTIFACT_URL", backend.URL)
	t.Setenv("STUDIO_WORLD_SERVICE_URL", backend.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
	reg, _ := json.Marshal(mcp.ServiceRegistration{Domain: "artifact", Endpoint: backend.URL + "/mcp", HealthEndpoint: backend.URL + "/health", Version: "0.3.5", UpdatedAt: time.Now().UTC().Format(time.RFC3339), Tools: []mcp.ToolDefinition{{Name: "artifact.write", Description: "fixture", InputSchema: map[string]any{"type": "object"}}, {Name: "artifact.read", Description: "fixture", InputSchema: map[string]any{"type": "object"}}}})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	registry := grpc.NewServer()
	data := &domainRegistry{videoRegistry: videoRegistry{registration: reg}, domain: "artifact"}
	pb.RegisterKVServer(registry, data)
	pb.RegisterWatchServer(registry, data)
	go registry.Serve(listener)
	t.Cleanup(registry.Stop)
	cli, err := clientv3.New(clientv3.Config{Endpoints: []string{listener.Addr().String()}, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	g := mcp.NewGatewayWithClient(cli)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	if err = g.StartDiscovery(ctx); err != nil {
		t.Fatal(err)
	}
	engine, s := NewServer(bearerStation(t, "fixture"), "https://studio.example", fstest.MapFS{})
	s.SetMCPGateway(g)
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	return server
}
