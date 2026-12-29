package mcp

import (
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTryonImageSteps(t *testing.T) {
	id := desktopArtifactID
	p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	pid := id()
	steps := tryonSteps{Project: pid, Engine: "gemini", Model: "gemini-nano-banana-3", References: 1, Edits: 3}
	var fault string
	var calls int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID {
			t.Error("actor")
		}
		if r.URL.Path == "/internal/tryon/image-steps" {
			if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("t", 32) {
				t.Error("tryon auth")
			}
			if fault != "" {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]string{"code": fault})
				return
			}
			json.NewEncoder(w).Encode(steps)
			return
		}
		calls++
		var rpc struct {
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if json.NewDecoder(r.Body).Decode(&rpc) != nil || rpc.Params.Name != "image.budget" || rpc.Params.Arguments["tool"] != "image.edit" || r.Header.Get("X-Project-Id") != pid {
			t.Error("unexpected dispatch")
		}
		spec, _ := rpc.Params.Arguments["arguments"].(map[string]any)
		if len(spec) != 4 || spec["project_id"] != pid || spec["reference_count"] != float64(steps.References) || spec["engine"] != steps.Engine || spec["model"] != steps.Model {
			t.Error("unexpected image fields")
		}
		quote := map[string]any{"tool": "image.edit", "status": "partial", "estimated_at": "2026-12-28T00:00:00Z", "basis": map[string]any{"engine": steps.Engine, "model": steps.Model, "action": "edit", "channel_operation": "image.edit", "reference_count": steps.References, "count": 1}, "items": []map[string]any{{"source": "google", "unit": "USD", "amount": "0.0504"}, {"source": "google", "unit": "USD", "amount": nil}}, "points": nil, "reason": "input_and_text_usage_unknown"}
		b, _ := json.Marshal(quote)
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": operatorBudgetResult(b)})
	}))
	defer srv.Close()
	t.Setenv("STUDIO_TRYON_PHOTO_URL", srv.URL)
	t.Setenv("STUDIO_TRYON_TOKEN", strings.Repeat("t", 32))
	t.Setenv("STUDIO_IMAGE_TOKEN", strings.Repeat("i", 32))
	g := NewGatewayWithClient(nil)
	g.httpClient = srv.Client()
	g.services["image"] = ServiceRegistration{Domain: "image", Endpoint: srv.URL + "/mcp", Tools: []ToolDefinition{{Name: "image.budget"}, {Name: "image.edit", InputSchema: map[string]any{"properties": map[string]any{"project_id": map[string]any{"type": "string"}}}}}}
	tool := photoToolFixture("tryon.create")
	g.services["tryon"] = ServiceRegistration{Domain: "tryon", Endpoint: srv.URL + "/tryon", Tools: []ToolDefinition{tool}}
	ref := func() map[string]any { return map[string]any{"asset_id": id(), "asset_version_id": id()} }
	inner := map[string]any{"count": 3, "project_id": pid, "person": map[string]any{"artifact_id": "vfa1_" + id(), "consent": true},
		"costume": map[string]any{"outfit": ref()}, "pose": nil}
	args := map[string]any{"tool": "tryon.create", "arguments": inner}
	if BudgetTargetVisible(nil, "image.budget", args) || !BudgetTargetVisible([]ToolDefinition{tool}, "image.budget", args) {
		t.Fatal("target visibility")
	}
	result, status, err := g.CallVerified(t.Context(), "image.budget", args, p, "")
	if err != nil || status != 200 {
		t.Fatal(status, err)
	}
	b, _ := json.Marshal(result)
	if !budgetResultFor(budgetObject(b), "tryon.create") || !strings.Contains(string(b), "0.1512") || strings.Contains(string(b), "vfa1_") {
		t.Fatal("invalid total")
	}
	inner["costume"] = map[string]any{"items": []any{ref(), ref()}}
	pose := ref()
	pose["view"] = "front"
	for index, value := range []any{nil, pose} {
		inner["pose"] = value
		if _, status, _ = g.CallVerified(t.Context(), "image.budget", args, p, ""); status != 503 {
			t.Fatalf("accepted mismatched reference count: %d", status)
		}
		steps.References = 2 + index
		if _, status, err = g.CallVerified(t.Context(), "image.budget", args, p, ""); err != nil || status != 200 {
			t.Fatalf("rejected valid reference count: %d %v", status, err)
		}
	}
	if _, status, _ = g.CallVerified(t.Context(), "image.budget", args, p, id()); status != 400 {
		t.Fatal(status)
	}
	before := calls
	for code, want := range map[string]int{"STUDIO_UNAVAILABLE": 503, "INVALID_MCP_RESPONSE": 503, "MCP_TOOL_FAILED": 503, "FORBIDDEN": 403, "COSTUME_SCOPE_MISMATCH": 400, "POSE_VIEW_NOT_FOUND": 400, "UNRECOGNIZED": 400} {
		fault = code
		if _, status, err := g.CallVerified(t.Context(), "image.budget", args, p, ""); status != want || err == nil || calls != before {
			t.Fatalf("%s: got %d %v, extra image calls %d", code, status, err, calls-before)
		}
	}
}

func TestTryonRetryExemption(t *testing.T) {
	s := tryonSteps{Engine: "codex", Model: "gpt-image-2.6-sunburst", References: 2, Edits: 1}
	q := json.RawMessage(`{"tool":"image.edit","status":"unknown","estimated_at":"2026-12-28T00:00:00Z","basis":{"engine":"codex","model":"gpt-image-2.6-sunburst","action":"edit","channel_operation":"image.edit","reference_count":2,"count":1},"items":[{"source":"chatgpt","unit":null,"amount":null}],"points":null,"reason":"chatgpt_budget_exempt"}`)
	out := s.total("tryon.retry", q)
	if !budgetResultFor(budgetObject(out), "tryon.retry") || !strings.Contains(string(out), "chatgpt_budget_exempt") {
		t.Fatal("exemption lost")
	}
	s.References = 1
	if s.total("tryon.retry", q) != nil {
		t.Fatal("wrong input count")
	}
}

func TestTryonFaceRoute(t *testing.T) {
	steps := tryonSteps{Engine: "gemini", Model: "gemini-nano-banana-3", Edits: 3, References: 1, Faces: 3}
	for _, test := range []struct {
		proof   string
		unknown bool
	}{
		{"", true}, {`,"face_lock_internal":false`, true}, {`,"face_lock_internal":"true"`, true}, {`,"face_lock_internal":true`, false},
	} {
		q := json.RawMessage(`{"tool":"image.edit","status":"estimated","estimated_at":"2026-12-28T00:00:00Z","basis":{"engine":"gemini","model":"gemini-nano-banana-3","action":"edit","channel_operation":"image.edit","reference_count":1,"count":1` + test.proof + `},"items":[{"source":"google","unit":"USD","amount":"0.0504"}],"points":null,"reason":null}`)
		out := steps.total("tryon.create", q)
		if !budgetResultFor(budgetObject(out), "tryon.create") || !strings.Contains(string(out), "0.1512") || strings.Contains(string(out), "facefusion") != test.unknown || strings.Contains(string(out), "partial") != test.unknown || strings.Contains(string(out), "face_lock_internal") {
			t.Fatalf("unexpected face estimate for %q: %s", test.proof, out)
		}
		retry := steps
		retry.Edits, retry.Faces = 1, 0
		if out := retry.total("tryon.retry", q); !budgetResultFor(budgetObject(out), "tryon.retry") || strings.Contains(string(out), "facefusion") || !strings.Contains(string(out), "0.0504") {
			t.Fatal("existing face operation counted again")
		}
	}
}

func TestTryonEditChargesMatchEngine(t *testing.T) {
	for _, tc := range []struct {
		engine, status, reason, items string
		valid                         bool
	}{
		{"gemini", "unknown", "estimate_unavailable", `[{"source":"google","unit":"USD","amount":null}]`, true},
		{"gemini", "estimated", "", `[{"source":"google","unit":"USD","amount":"0"}]`, true},
		{"gemini", "free", "", "[]", false},
		{"gemini", "unknown", "chatgpt_budget_exempt", `[{"source":"google","unit":"USD","amount":null}]`, false},
		{"gemini", "estimated", "", `[{"source":"apimart","unit":"USD","amount":"1"}]`, false},
		{"gemini", "estimated", "", `[{"source":"google","unit":"credits","amount":"1"}]`, false},
		{"gemini", "partial", "rate_unknown", `[{"source":"google","unit":"USD","amount":"1"},{"source":"facefusion","unit":null,"amount":null}]`, false},
		{"codex", "free", "", "[]", false},
		{"codex", "estimated", "", `[{"source":"chatgpt","unit":"USD","amount":"1"}]`, false},
		{"codex", "unknown", "rate_unknown", `[{"source":"chatgpt","unit":null,"amount":null}]`, false},
		{"codex", "unknown", "chatgpt_budget_exempt", `[{"source":"chatgpt","unit":"credits","amount":null}]`, false},
		{"codex", "unknown", "chatgpt_budget_exempt", `[{"source":"chatgpt","unit":null,"amount":null},{"source":"chatgpt","unit":null,"amount":null}]`, false},
	} {
		steps := tryonSteps{Engine: tc.engine, Model: "fixture", References: 1, Edits: 1}
		var reason any
		if tc.reason != "" {
			reason = tc.reason
		}
		q, err := json.Marshal(map[string]any{
			"tool": "image.edit", "estimated_at": "2026-12-29T00:00:00Z", "points": nil,
			"basis":  map[string]any{"engine": tc.engine, "model": steps.Model, "reference_count": 1, "count": 1, "action": "edit", "channel_operation": "image.edit"},
			"status": tc.status, "items": json.RawMessage(tc.items), "reason": reason,
		})
		if err != nil || !budgetResultFor(budgetObject(q), "image.edit") {
			t.Fatalf("invalid fixture: %s", q)
		}
		for _, target := range []string{"tryon.create", "tryon.retry"} {
			if got := steps.total(target, q); (got != nil) != tc.valid {
				t.Errorf("%s engine=%s status=%s items=%s valid=%v", target, tc.engine, tc.status, tc.items, tc.valid)
			}
		}
	}
}
