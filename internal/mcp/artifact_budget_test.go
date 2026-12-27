package mcp

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestArtifactBudgetDispatch(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{OrganizationID: id(), SubjectID: id(), RequestID: id()}
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var rpc struct {
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if json.NewDecoder(r.Body).Decode(&rpc) != nil || rpc.Params.Name != "artifact.budget" || rpc.Params.Arguments["tool"] != "artifact.write" || r.Header.Get("X-Project-Id") != "" || r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Studio-Client") != "1" {
			t.Error("incorrect quote dispatch")
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": budgetTestResult("artifact.write")})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL, Tools: []ToolDefinition{{Name: "artifact.budget"}, {Name: "artifact.write"}, {Name: "artifact.read"}}}
	for _, tc := range []struct {
		target string
		args   map[string]any
		header string
		status int
	}{
		{"artifact.write", map[string]any{"mode": "status", "upload_id": id()}, "", 200},
		{"artifact.write", map[string]any{"mode": "status", "upload_id": id()}, id(), 400},
		{"artifact.write", map[string]any{"mode": "prepare_media", "world_draft_id": id(), "project_id": id()}, "", 400},
		{"artifact.read", map[string]any{}, "", 403},
		{"artifact.delete", map[string]any{}, "", 404},
		{"artifact.budget", map[string]any{}, "", 404},
	} {
		_, status, err := g.CallVerified(t.Context(), "artifact.budget", map[string]any{"tool": tc.target, "arguments": tc.args}, p, tc.header)
		if status != tc.status {
			t.Errorf("%s got %d %v want %d", tc.target, status, err, tc.status)
		}
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

func TestArtifactBudgetProjectPreflight(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{OrganizationID: id(), SubjectID: id(), RequestID: id()}
	pid := id()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "legacy")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
	var calls, probes atomic.Int32
	var reply atomic.Value
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Project-Id") != pid {
			t.Error("project header")
		}
		if r.URL.Path == projectBudgetAccessPath {
			probes.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Request-Id", p.RequestID)
			w.Write([]byte(reply.Load().(string)))
			return
		}
		var rpc struct {
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if r.URL.Path != "/mcp" || json.NewDecoder(r.Body).Decode(&rpc) != nil || rpc.Params.Name != "artifact.budget" {
			t.Error("unexpected request")
			w.WriteHeader(400)
			return
		}
		calls.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": budgetTestResult(rpc.Params.Arguments["tool"])})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: peer.URL + "/mcp"}
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.budget"}, {Name: "artifact.write"}, {Name: "artifact.import"}, {Name: "artifact.lookup"}}}
	for _, tc := range []struct {
		target string
		args   map[string]any
	}{
		{"artifact.write", map[string]any{"mode": "text", "source": map[string]any{"project_id": pid}}},
		{"artifact.write", map[string]any{"mode": "prepare_media", "project_id": pid}},
		{"artifact.lookup", map[string]any{"project_id": pid, "artifact_id": "vfa1_" + id()}},
		{"artifact.import", map[string]any{"project_id": pid, "source_url": "https://example.invalid/image"}},
	} {
		before := calls.Load()
		checks := probes.Load()
		for _, body := range []string{"{}", strings.Replace(projectWriteReceipt, "true", "false", 1), strings.Replace(projectWriteReceipt, `"points":null`, `"points":"0"`, 1), projectWriteReceipt} {
			reply.Store(body)
			want := 503
			if body == projectWriteReceipt {
				want = 200
			}
			_, status, err := g.CallVerified(t.Context(), "artifact.budget", map[string]any{"tool": tc.target, "arguments": tc.args}, p, pid)
			if status != want {
				t.Fatalf("%s got %d %v want %d", tc.target, status, err, want)
			}
		}
		wantChecks := int32(4)
		if isMediaArtifactCall(tc.target, tc.args) {
			wantChecks++ // recheck the successful quote without quoting again
		}
		if probes.Load()-checks != wantChecks || calls.Load()-before != 1 {
			t.Fatal(tc.target, probes.Load(), calls.Load())
		}
	}
}

func TestMediaBudgetRevision(t *testing.T) {
	for _, scope := range []string{"project", "world_draft"} {
		scenarios := []string{"ok", "wrong-version", "denied", "old", "wrong-request", "revoked-during-quote"}
		for _, scenario := range scenarios {
			t.Run(scope+"/"+scenario, func(t *testing.T) {
				worldMediaTestEnv(t)
				t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
				id := desktopArtifactID
				p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
				ref := project.ContentRef{ArtifactID: id(), VersionID: id(), StoreID: id()}
				media := "vfa1_" + ref.VersionID
				sid, rev := id(), id()
				header, revision, authPath := "X-Project-Id", "revision_id", "/internal/v1/project/authorize_content"
				if scope == "world_draft" {
					header, revision, authPath = "X-World-Draft-Id", "world_draft_revision_id", "/internal/v1/world/authorize_draft_media"
				}
				var probes, auths, quotes atomic.Int32
				peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-Request-Id", p.RequestID)
					var body map[string]any
					if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil {
						t.Error("invalid request")
						return
					}
					switch r.URL.Path {
					case mediaBudgetRefPath:
						probes.Add(1)
						if len(body) != 2 || body["artifact_id"] != media || body[scope+"_id"] != sid || r.Header.Get(header) != sid {
							t.Error("scope")
						}
						out := ref
						if scenario == "wrong-version" {
							out.VersionID = id()
						}
						if scenario == "wrong-request" {
							w.Header().Set("X-Request-Id", id())
						}
						if scenario == "old" {
							http.NotFound(w, r)
							return
						}
						json.NewEncoder(w).Encode(map[string]any{"content_ref": out})
					case authPath:
						auths.Add(1)
						b, _ := json.Marshal(body)
						for _, want := range []string{rev, sid, ref.StoreID, ref.VersionID, ref.ArtifactID} {
							if !strings.Contains(string(b), want) {
								t.Error("missing revision binding")
							}
						}
						if scenario == "denied" || scenario == "revoked-during-quote" && quotes.Load() > 0 {
							w.WriteHeader(403)
							json.NewEncoder(w).Encode(map[string]any{"code": "PERMISSION_DENIED", "message": "denied", "request_id": p.RequestID})
							return
						}
						answer := map[string]any{"allowed": true}
						if scope == "world_draft" {
							answer["world_draft_id"] = sid
							answer["action"] = "read"
						}
						json.NewEncoder(w).Encode(answer)
					case "/mcp":
						quotes.Add(1)
						params, _ := body["params"].(map[string]any)
						if params["name"] != "artifact.budget" || r.Header.Get(header) != sid {
							t.Error("wrong dispatch")
						}
						json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": budgetTestResult("artifact.read")})
					default:
						t.Error("unexpected path", r.URL.Path)
						w.WriteHeader(400)
					}
				}))
				defer peer.Close()
				for _, key := range []string{"STUDIO_PROJECT_SERVICE_URL", "STUDIO_WORLD_SERVICE_URL", "STUDIO_ARTIFACT_URL"} {
					t.Setenv(key, peer.URL)
				}
				g := NewGatewayWithClient(nil)
				for _, domain := range []string{"project", "world", "artifact"} {
					g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.budget"}, {Name: "artifact.read"}}}
				}
				args := map[string]any{scope + "_id": sid, revision: rev, "artifact_id": media, "mode": "metadata"}
				result, status, err := g.CallVerified(t.Context(), "artifact.budget", map[string]any{"tool": "artifact.read", "arguments": args}, p, "")
				want, wantAuth, wantQuote := 503, int32(0), int32(0)
				if scenario == "old" || scenario == "wrong-request" {
					want = 502
				}
				if scenario == "ok" {
					want, wantAuth, wantQuote = 200, 2, 1
				}
				if scenario == "revoked-during-quote" {
					want, wantAuth, wantQuote = 403, 2, 1
					if result != nil || err != project.ErrForbidden {
						t.Fatal("revoked quote was not withheld")
					}
				}
				if scenario == "denied" {
					want, wantAuth = 403, 1
				}
				if status != want || probes.Load() != 1 || auths.Load() != wantAuth || quotes.Load() != wantQuote {
					t.Fatalf("got %d %v requests %d/%d/%d", status, err, probes.Load(), auths.Load(), quotes.Load())
				}
			})
		}
	}
}
