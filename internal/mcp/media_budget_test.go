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
	for _, domain := range []string{"image", "video", "music", "tryon", "photocraft", "project"} {
		t.Run(domain, func(t *testing.T) {
			name := domain + ".budget"
			target := domain + ".create"
			if domain == "photocraft" {
				target = "photocraft.color_grade"
			}
			alias := target
			if domain == "project" {
				target = "project.open"
				alias = "project.workspace.open"
			}
			if domain == "music" {
				target = "music.voice.train"
				alias = "voice.train"
			}
			t.Setenv("STUDIO_"+strings.ToUpper(domain)+"_TOKEN", "internal")
			token := "internal"
			if domain == "project" {
				token = strings.Repeat("p", 32)
				t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", token)
			}
			var private, mismatch, contradictory atomic.Bool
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
				if locator, found := inner["target_locator"].(map[string]any); found {
					expected, _ = locator["project_id"].(string)
				}
				if !ok || rpc.Params.Name != name || len(rpc.Params.Arguments) != 2 || r.Header.Get("X-Project-Id") != expected || r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("incorrect budget dispatch")
				}
				if domain == "music" && rpc.Params.Arguments["tool"] == "voice.train" {
					t.Error("legacy name reached Music")
				}
				result := budgetTestResult(rpc.Params.Arguments["tool"])
				if domain == "photocraft" || domain == "tryon" {
					quoted := rpc.Params.Arguments["tool"].(string)
					basis := map[string]any{"operation": strings.TrimPrefix(quoted, "photocraft."), "count": 1}
					if quoted == "tryon.create" {
						basis = map[string]any{"count": 1, "engine": "google", "face_lock": false, "facefusion_count": 0}
					}
					result["structuredContent"] = map[string]any{
						"tool": quoted, "status": "free", "estimated_at": "2026-12-27T01:00:00Z",
						"basis": basis,
						"items": []any{}, "points": nil, "reason": nil,
					}
				}
				if contradictory.Load() {
					result["isError"] = true
				}
				if mismatch.Load() {
					result["structuredContent"].(map[string]any)["tool"] = domain + ".capabilities"
				}
				if private.Load() {
					result["content"] = []any{map[string]any{"type": "text", "text": `{"basis":{"steps":[{"api_key":"private_marker"}]}}`}}
				}
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": result})
			}))
			defer provider.Close()
			g := NewGatewayWithClient(nil)
			targetDef := ToolDefinition{Name: target, InputSchema: map[string]any{"properties": map[string]any{"project_id": map[string]any{"type": "string"}}, "required": []string{"project_id"}}}
			if domain == "tryon" || domain == "photocraft" {
				targetDef = photoToolFixture(target)
			}
			withPhoto := func(tool string, values map[string]any) map[string]any {
				if tool == target {
					switch domain {
					case "tryon":
						values["person"] = map[string]any{"artifact_id": "vfa1_" + pid, "consent": true}
					case "photocraft":
						values["source_artifact_id"] = "vfa1_" + pid
					}
				}
				return values
			}
			g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: provider.URL, Tools: []ToolDefinition{
				{Name: name},
				targetDef,
				{Name: domain + ".capabilities", InputSchema: map[string]any{"properties": map[string]any{}}},
			}}
			if _, status, _ := g.CallTool(t.Context(), name, nil, nil); status != 403 {
				t.Fatal(status)
			}
			if _, status, _ := g.call(t.Context(), name, map[string]any{"tool": target, "arguments": withPhoto(target, map[string]any{"project_id": pid})}, nil); status != 403 {
				t.Fatal("missing dispatch headers", status)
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
				args := map[string]any{"tool": tc.tool, "arguments": withPhoto(tc.tool, tc.values)}
				if _, status, err := g.CallVerified(t.Context(), name, args, p, tc.header); status != tc.want {
					t.Errorf("%s: got %d %v, want %d", tc.tool, status, err, tc.want)
				}
			}
			private.Store(true)
			args := map[string]any{"tool": target, "arguments": withPhoto(target, map[string]any{"project_id": pid})}
			if out, status, err := g.CallVerified(t.Context(), name, args, p, pid); status != 502 || out != nil || err == nil || strings.Contains(err.Error(), "private_marker") {
				t.Errorf("unsafe budget reply: status %d", status)
			}
			private.Store(false)
			mismatch.Store(true)
			if out, status, err := g.CallVerified(t.Context(), name, args, p, pid); status != 502 || out != nil || err == nil {
				t.Errorf("wrong quote target accepted: %d", status)
			}
			mismatch.Store(false)
			wantCalls := int32(5)
			if PublicTool(name) {
				contradictory.Store(true)
				if out, status, err := g.CallVerified(t.Context(), name, args, p, pid); status != 502 || out != nil || err == nil {
					t.Errorf("quote marked as error accepted: %d", status)
				}
				contradictory.Store(false)
				wantCalls++
			}
			if domain == "project" {
				svc := g.services[domain]
				svc.Tools = append(svc.Tools, ToolDefinition{Name: "project.review_append"}, ToolDefinition{Name: "project.review_open"})
				g.services[domain] = svc
				a := map[string]any{"tool": "project.review.append", "arguments": map[string]any{"scope": "shot", "target_locator": map[string]any{"kind": "project", "project_id": pid}}}
				for header, want := range map[string]int{pid: 200, id(): 400} {
					if _, status, err := g.CallVerified(t.Context(), name, a, p, header); status != want {
						t.Errorf("review scope: %d %v", status, err)
					}
				}
				wantCalls++
				for _, target := range []string{"project.review.open", "project.review.append"} {
					for _, field := range []string{"projectId", "owner_id", "organizationId", "subject_id", "userId"} {
						values := map[string]any{"target_locator": map[string]any{"kind": "project", "project_id": pid}, field: nil}
						quote := map[string]any{"tool": target, "arguments": values}
						if _, status, _ := g.CallVerified(t.Context(), name, quote, p, pid); status != 400 {
							t.Errorf("%s accepted %s: %d", target, field, status)
						}
					}
				}
			}
			if count.Load() != wantCalls {
				t.Errorf("unexpected request count %d", count.Load())
			}
		})
	}
}

func TestGatewayRejectsBudgetControlsBeforeLookup(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{OrganizationID: id(), SubjectID: id(), RequestID: id()}
	g := NewGatewayWithClient(nil)
	for _, field := range []string{"budget_limit", "budget_unit", "price_ceiling", "budget_per_call", "total_budget", "points",
		"platform_points", "budget", "quote_id", "approval", "approved", "approval_id", "budget_approved"} {
		for _, tc := range []struct {
			name string
			args map[string]any
			path string
		}{
			{"image.create", map[string]any{field: nil}, field},
			{"image.edit", map[string]any{"workflow_params": map[string]any{field: nil}}, "workflow_params." + field},
			{"video.preflight", map[string]any{"workflow_params": map[string]any{field: "private_marker"}}, "workflow_params." + field},
			{"image.budget", map[string]any{"tool": "image.inpaint", "arguments": map[string]any{"workflow_params": map[string]any{field: nil}}}, "arguments.workflow_params." + field},
			{"video.budget", map[string]any{"tool": "video.create", "arguments": map[string]any{"workflow_params": map[string]any{field: "private_marker"}}}, "arguments.workflow_params." + field},
			{"project.budget", map[string]any{"tool": "project.list", "arguments": map[string]any{}, field: nil}, field},
			{"artifact.budget", map[string]any{"tool": "artifact.read", "arguments": map[string]any{field: "private_marker"}}, "arguments." + field},
		} {
			_, code, err := g.CallVerified(t.Context(), tc.name, tc.args, p, "")
			if code != 400 || err != UnsupportedControl(tc.path) {
				t.Fatalf("verified %s: %d %v", tc.path, code, err)
			}
			_, code, err = g.callPinned(t.Context(), tc.name, tc.args, nil, "1.0.0", "pinned")
			if code != 400 || err != UnsupportedControl(tc.path) {
				t.Fatalf("pinned %s: %d %v", tc.path, code, err)
			}
		}
	}
}

const projectWriteReceipt = `{"tool":"project.open","estimated_at":"2026-12-26T10:00:00Z","status":"free","basis":{"operation":"open","count":1,"require_write":true},"items":[],"points":null,"reason":null}`

func TestWorkflowControlScope(t *testing.T) {
	options := map[string]any{"curve": map[string]any{"points": []any{1, 2}}}
	args := map[string]any{"workflow_params": options}
	for _, name := range strings.Fields("image.create image.generate image.edit image.inpaint video.create video.generate video.preflight") {
		domain, _, _ := strings.Cut(name, ".")
		quote := map[string]any{"tool": name, "arguments": args}
		if BudgetControlField(name, args) != "" || BudgetControlField(domain+".budget", quote) != "" {
			t.Fatal("nested curve rejected", name)
		}
		options["approval"] = nil
		if BudgetControlField(name, args) != "workflow_params.approval" || BudgetControlField(domain+".budget", quote) != "arguments.workflow_params.approval" {
			t.Fatal("workflow control accepted", name)
		}
		if BudgetControlField("project.production_apply", args) != "" || BudgetControlField("world.budget", quote) != "" {
			t.Fatal("unrelated workflow rejected", name)
		}
		if name == "image.create" || name == "video.create" {
			tools := []ToolDefinition{{Name: name}, {Name: domain + ".budget"}}
			for _, input := range []struct {
				tool string
				args map[string]any
				path string
			}{
				{name, args, "workflow_params.approval"},
				{domain + ".budget", quote, "arguments.workflow_params.approval"},
			} {
				env := map[string]any{"name": input.tool, "arguments": input.args}
				if _, _, _, err := UnwrapInvocation(tools, env); err != UnsupportedControl(input.path) {
					t.Fatal(input.tool, err)
				}
			}
		}
		delete(options, "approval")
	}
}

func TestOperatorBudgetNestedScope(t *testing.T) {
	for _, target := range strings.Fields("imagesr.upscale imagemoss.generate facefusion.swap videoh3.generate videolipsync.sync h3charswap.swap h3motion.transfer tela.render music3.generate acestep.generate yue2.generate uvr5.separate rvc.convert indextts2.synthesize cosyvoice3.synthesize world3dgs.reconstruct worldcapture.reconstruct worldmirror.reconstruct worlddlss5.enhance") {
		prefix, _, _ := strings.Cut(target, ".")
		name := prefix + ".budget"
		if !Managed(name) || privateTelaTool(name) {
			t.Fatal(name)
		}
		pid := uuid.Must(uuid.NewV7()).String()
		route := resolvedToolRoute{ownerKey: prefix, tool: ToolDefinition{Name: target, InputSchema: map[string]any{"properties": map[string]any{"project_id": map[string]any{"type": "string"}}, "required": []string{"project_id"}}}}
		routes := map[string]resolvedToolRoute{target: route}
		args := map[string]any{"tool": target, "arguments": map[string]any{"project_id": pid}}
		if got, status, err := mediaBudgetProject(routes, route, name, args, ""); status != 200 || got != pid || err != nil {
			t.Fatal(name, status, err)
		}
		if _, status, _ := mediaBudgetProject(routes, route, name, args, "other"); status == 200 {
			t.Fatal("scope mismatch", name)
		}
		other := route
		other.ownerKey = "other"
		if _, status, _ := mediaBudgetProject(routes, other, name, args, ""); status == 200 {
			t.Fatal("cross-owner", name)
		}
	}
}

func TestOperatorBudgetChecksGrantBeforeDispatch(t *testing.T) {
	for _, target := range []string{"music3.generate", "acestep.generate", "yue2.generate", "uvr5.separate", "rvc.convert", "indextts2.synthesize", "cosyvoice3.synthesize", "videoh3.generate", "world3dgs.reconstruct", "worldcapture.reconstruct", "worldmirror.reconstruct", "worlddlss5.enhance"} {
		t.Run(target, func(t *testing.T) {
			checkOperatorBudgetDispatch(t, target)
		})
	}
}

func checkOperatorBudgetDispatch(t *testing.T, target string) {
	t.Helper()

	domain, _, _ := strings.Cut(target, ".")
	quote := domain + ".budget"

	snapshot := desktopSnapshotFixture()
	p := project.Principal{SubjectID: uuid.Must(uuid.NewV7()).String(), OrganizationID: uuid.Must(uuid.NewV7()).String(), RequestID: uuid.Must(uuid.NewV7()).String()}
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "legacy")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_"+strings.ToUpper(domain)+"_TOKEN", "internal")
	var sent, opens atomic.Int32
	var allow atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/project/budget_access" {
			var input map[string]any
			if r.Method != "POST" || r.Header.Get("X-Project-Id") != snapshot.ProjectID || json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 2 || input["require_write"] != true || input["project_id"] != snapshot.ProjectID {
				t.Error("wrong preflight request")
			}
			opens.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Request-Id", p.RequestID)
			if !allow.Load() {
				w.WriteHeader(403)
				json.NewEncoder(w).Encode(map[string]string{"code": "PERMISSION_DENIED", "message": "denied", "request_id": p.RequestID})
				return
			}
			w.Write([]byte(projectWriteReceipt))
			return
		}
		sent.Add(1)
		var rpc struct {
			Params struct {
				Name      string
				Arguments struct{ Tool string }
			}
		}
		if json.NewDecoder(r.Body).Decode(&rpc) != nil || rpc.Params.Name != quote || rpc.Params.Arguments.Tool != target || r.Header.Get("X-Project-Id") != snapshot.ProjectID {
			t.Error("unexpected operator dispatch")
		}
		data := budgetTestResult(target)["structuredContent"].(map[string]any)
		data["status"] = "unknown"
		data["items"] = []any{map[string]any{"source": domain, "unit": nil, "amount": nil}}
		data["reason"] = "metering_unavailable"
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": data})
	}))
	defer srv.Close()
	g := NewGatewayWithClient(nil)
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: srv.URL + "/mcp"}
	g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: srv.URL + "/mcp", Tools: []ToolDefinition{
		{Name: quote}, {Name: target, InputSchema: map[string]any{"properties": map[string]any{"project_id": map[string]any{"type": "string"}}, "required": []string{"project_id"}}}}}
	args := map[string]any{"tool": target, "arguments": map[string]any{"project_id": snapshot.ProjectID}}
	site := SiteTools(g.ListTools())
	envelope := map[string]any{"name": quote, "arguments": args}
	resolved, inner, _, err := UnwrapInvocation(site, envelope)
	if domain == "worldcapture" {
		if err == nil {
			t.Fatal("unexpected site grant")
		}
	} else {
		if err != nil || resolved != quote || inner["tool"] != target {
			t.Fatal("missing site quote", err)
		}
		args = inner
	}
	if _, status, _ := g.CallVerified(t.Context(), quote, args, p, uuid.Must(uuid.NewV7()).String()); status != 400 {
		t.Fatal("conflicting project header", status)
	}
	wantInvalid := http.StatusNotFound
	if domain == "indextts2" || domain == "cosyvoice3" {
		// Speech validates the fixed synthesize target before route resolution.
		wantInvalid = http.StatusBadRequest
	}
	for _, bad := range []string{quote, "image.create", "studio.invoke_tool"} {
		if _, status, _ := g.CallVerified(t.Context(), quote, map[string]any{"tool": bad, "arguments": args["arguments"]}, p, ""); status != wantInvalid {
			t.Fatal("invalid target", bad, status)
		}
	}
	if sent.Load() != 0 || opens.Load() != 0 {
		t.Fatal("invalid request reached upstream")
	}
	for _, want := range []int{403, 200} {
		allow.Store(want == 200)
		out, status, err := g.CallVerified(t.Context(), quote, args, p, "")
		if status != want {
			t.Fatalf("want %d got %d: %v", want, status, err)
		}
		if want == 200 {
			raw, _ := json.Marshal(out)
			var reply struct {
				StructuredContent map[string]any
				Content           []struct{ Text string }
			}
			if json.Unmarshal(raw, &reply) != nil || len(reply.Content) != 1 || reply.StructuredContent["tool"] != target || reply.StructuredContent["status"] != "unknown" {
				t.Fatal("missing operator quote")
			}
			points, present := reply.StructuredContent["points"]
			envelope, _ := json.Marshal(map[string]any{"result": out})
			if !present || points != nil || !BudgetReplyFor(envelope, target) {
				t.Fatal("inconsistent operator quote")
			}
		}
	}
	if sent.Load() != 1 || opens.Load() != 2 {
		t.Fatal(sent.Load(), opens.Load())
	}
}

func TestBudgetControlsBeforeMediaValidation(t *testing.T) {
	bridge := map[string]any{"tool_name": "scene.get", "instance_alias": "blenderA",
		"arguments": map[string]any{"budget_limit": nil}}
	_, _, _, err := UnwrapInvocation(BlenderBridgeTools(), map[string]any{"name": "blender.call", "arguments": bridge})
	if err != UnsupportedControl("arguments.budget_limit") {
		t.Fatal("lite Blender call did not reject execution control", err)
	}
	bridge["arguments"] = map[string]any{"data": map[string]any{"points": 1}, "text": "budget_limit"}
	if BudgetControlField("blender.call", bridge) != "" {
		t.Fatal("business input interpreted as execution control")
	}
	tools := []ToolDefinition{{Name: "world.budget"}, {Name: "world.reconstruct"}}
	for _, tc := range []struct {
		name  string
		args  map[string]any
		field string
	}{
		{"world.reconstruct", map[string]any{"budget_limit": nil}, "budget_limit"},
		{"world.budget", map[string]any{"tool": "world.reconstruct", "arguments": map[string]any{"quote_id": "secret"}}, "arguments.quote_id"},
		{"world.budget", map[string]any{"tool": "world.reconstruct", "arguments": map[string]any{}, "points": 0}, "points"},
	} {
		env := map[string]any{"name": tc.name, "arguments": tc.args}
		if _, _, _, err := UnwrapInvocation(tools, env); err != UnsupportedControl(tc.field) {
			t.Fatal(tc.name, err)
		}
		if tc.name == "world.budget" {
			if _, _, _, err := UnwrapInvocation(tools[:1], env); err != ErrBudgetTargetNotFound {
				t.Fatal("hidden target", err)
			}
		}
	}
	record := map[string]any{"production": map[string]any{"approval": "approved"}}
	if BudgetControlField("project.production_apply", record) != "" || BudgetControlField("project.budget", map[string]any{"arguments": record}) != "" {
		t.Fatal("business approval rejected")
	}
}

func TestBudgetTargetVisibleInCallerDirectory(t *testing.T) {
	for _, tc := range []struct{ quote, target, registered string }{
		{"image.budget", "image.create", "image.create"},
		{"project.budget", "project.workspace.list", "project.list"},
		{"world.budget", "asset.library.list", "world.list"},
		{"music.budget", "voice.train", "music.voice.train"},
		{"resources.budget", "resources.repair_app_database", "resources.repair_app_database"},
	} {
		args := map[string]any{"tool": tc.target, "arguments": map[string]any{}}
		outer := map[string]any{"name": tc.quote, "arguments": args}
		tools := []ToolDefinition{{Name: tc.quote}}
		if _, _, _, err := UnwrapInvocation(tools, outer); err == nil {
			t.Fatal("unlisted target", tc.target)
		}
		tools = append(tools, ToolDefinition{Name: tc.registered})
		name, inner, _, err := UnwrapInvocation(tools, outer)
		if err != nil || name != tc.quote || inner["tool"] != tc.registered || args["tool"] != tc.target {
			t.Fatal(tc.target, err)
		}
		for _, other := range []string{tc.quote, "video.create", "image.import_prepare"} {
			if BudgetTargetVisible(append(tools, ToolDefinition{Name: other}), tc.quote, map[string]any{"tool": other}) {
				t.Fatal(tc.quote, other)
			}
		}
	}
}
