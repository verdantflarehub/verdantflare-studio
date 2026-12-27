package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestWorldBudgetDispatch(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{OrganizationID: id(), SubjectID: id(), RequestID: id()}
	pid := id()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	g := NewGatewayWithClient(nil)
	g.services["world"] = ServiceRegistration{Domain: "world", Endpoint: "https://world.example/mcp", Tools: []ToolDefinition{{Name: "world.budget"}, {Name: "world.register"}, {Name: "world.draft"}, {Name: "world.analyze"}, {Name: "world.grant"}}}
	calls := 0
	var wantProject, wantTarget string
	g.httpClient = &http.Client{Transport: contentTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var rpc struct {
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if json.NewDecoder(r.Body).Decode(&rpc) != nil || rpc.Params.Name != "world.budget" || rpc.Params.Arguments["tool"] != wantTarget || len(rpc.Params.Arguments) != 2 || r.Header.Get("X-Project-Id") != wantProject || r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID {
			t.Fatal("changed budget dispatch")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"` + p.RequestID + `","result":{"structuredContent":{"tool":"` + wantTarget + `","estimated_at":"2026-12-27T00:00:00Z","basis":{"count":1},"status":"free","items":[],"points":null,"reason":null},"content":[]}}`))}, nil
	})}
	for _, tc := range []struct {
		target       string
		args         map[string]any
		header, want string
		status       int
	}{
		{"world.register", map[string]any{"source_project_id": pid}, "", pid, 200},
		{"asset.library.register", map[string]any{"source_project_id": pid}, "", pid, 200},
		{"world.register", map[string]any{"source_draft_id": id()}, "", "", 200},
		{"world.register", map[string]any{"source_project_id": pid}, id(), "", 400},
		{"world.register", map[string]any{"source_project_id": pid, "source_draft_id": id()}, "", "", 400},
		{"world.draft", map[string]any{"mode": "resolve_reference", "reference": map[string]any{"kind": "project", "project_id": pid}}, pid, pid, 200},
		{"world.analyze", map[string]any{"mode": "submit"}, "", "", 200},
		{"world.analyze", map[string]any{"mode": "submit"}, pid, "", 400},
		{"world.analyze", map[string]any{"user_id": id()}, "", "", 400},
		{"world.grant", map[string]any{"subject_id": id()}, "", "", 200},
		{"world.budget", map[string]any{}, "", "", 404},
		{"image.create", map[string]any{}, "", "", 404},
		{"world.stage.open", map[string]any{"project_id": pid}, "", "", 404},
	} {
		wantProject, wantTarget = tc.want, tc.target
		if tc.target == "asset.library.register" {
			wantTarget = "world.register"
		}
		before := calls
		_, status, err := g.CallVerified(t.Context(), "world.budget", map[string]any{"tool": tc.target, "arguments": tc.args}, p, tc.header)
		if status != tc.status || status == 200 && calls != before+1 || status != 200 && calls != before {
			t.Fatal(tc.target, status, err, calls)
		}
	}
}

func TestWorldBudgetSplitOwner(t *testing.T) {
	pid := uuid.Must(uuid.NewV7()).String()
	q := resolvedToolRoute{ownerKey: "world"}
	args := map[string]any{"tool": "world.stage.open", "arguments": map[string]any{"project_id": pid}}
	for _, tc := range []struct {
		owner   string
		release bool
		status  int
	}{
		{"world-mcp", true, 200}, {"world-mcp", false, 404}, {"world", true, 404}, {"other", true, 404},
	} {
		routes := map[string]resolvedToolRoute{"world.stage.open": {ownerKey: tc.owner, hasRelease: tc.release}}
		projectID, status, err := worldBudgetProject(routes, q, args, pid)
		if status != tc.status || status == 200 && projectID != pid {
			t.Fatal(tc, status, err)
		}
	}
}
