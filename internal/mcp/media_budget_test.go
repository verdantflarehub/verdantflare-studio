package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestMediaBudgetUsesOnlyRegisteredNestedScope(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{OrganizationID: id(), SubjectID: id(), RequestID: id()}
	pid := id()
	for _, domain := range []string{"image", "video", "music", "tryon", "photocraft"} {
		t.Run(domain, func(t *testing.T) {
			name := domain + ".budget"
			target := domain + ".create"
			if domain == "photocraft" {
				target = "photocraft.color_grade"
			}
			alias := target
			if domain == "music" {
				target = "music.voice.train"
				alias = "voice.train"
			}
			t.Setenv("STUDIO_"+strings.ToUpper(domain)+"_TOKEN", "internal")
			var count atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				var rpc struct {
					Params struct {
						Name      string
						Arguments map[string]any
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
					t.Error(err)
					return
				}
				inner, ok := rpc.Params.Arguments["arguments"].(map[string]any)
				expected, _ := inner["project_id"].(string)
				if !ok || rpc.Params.Name != name || len(rpc.Params.Arguments) != 2 || r.Header.Get("X-Project-Id") != expected || r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("Authorization") != "Bearer internal" {
					t.Error("incorrect budget dispatch")
				}
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"isError": false}})
			}))
			defer provider.Close()
			g := NewGatewayWithClient(nil)
			g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: provider.URL, Tools: []ToolDefinition{
				{Name: name},
				{Name: target, InputSchema: map[string]any{"properties": map[string]any{"project_id": map[string]any{"type": "string"}}, "required": []string{"project_id"}}},
				{Name: domain + ".capabilities", InputSchema: map[string]any{"properties": map[string]any{}}},
			}}
			if _, status, _ := g.CallTool(t.Context(), name, nil, nil); status != 403 {
				t.Fatal(status)
			}
			for _, tc := range []struct {
				tool   string
				values map[string]any
				header string
				want   int
			}{
				{target, map[string]any{"project_id": pid}, "", 200},
				{alias, map[string]any{"project_id": pid}, pid, 200},
				{target, map[string]any{"project_id": pid}, id(), 400},
				{target, map[string]any{"project_id": pid, "user_id": id()}, "", 400},
				{target, map[string]any{}, "", 400},
				{target, map[string]any{}, pid, 400},
				{domain + ".capabilities", map[string]any{}, "", 200},
				{domain + ".capabilities", map[string]any{"project_id": pid}, "", 400},
				{name, map[string]any{}, "", 404},
				{"speech.create", map[string]any{"project_id": pid}, "", 404},
				{domain + ".unknown", map[string]any{}, "", 404},
			} {
				args := map[string]any{"tool": tc.tool, "arguments": tc.values}
				if _, status, err := g.CallVerified(t.Context(), name, args, p, tc.header); status != tc.want {
					t.Errorf("%s: got %d %v, want %d", tc.tool, status, err, tc.want)
				}
			}
			if count.Load() != 3 {
				t.Errorf("unexpected request count %d", count.Load())
			}
		})
	}
}
