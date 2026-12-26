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
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"isError": false}})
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
