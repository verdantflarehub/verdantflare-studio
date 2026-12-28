package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type runTestGateway struct {
	DashboardContentGateway
	calls atomic.Int32
	call  func(string, map[string]any, project.Principal, string) any
}

func (g *runTestGateway) CallVerified(_ context.Context, name string, args map[string]any, p project.Principal, scope string) (any, int, error) {
	g.calls.Add(1)
	return map[string]any{"structuredContent": g.call(name, args, p, scope)}, 200, nil
}

func TestDashboardRunStatus(t *testing.T) {
	const pid = "01900000-0000-7000-8000-000000000001"
	const rev = "01900000-0000-7000-8000-000000000002"
	p := project.Principal{SubjectID: pid, OrganizationID: rev, RequestID: rev}
	request := []byte(`{"project_id":"` + pid + `","revision_id":"` + rev + `","offset":0}`)
	page := []byte(`{"project_id":"` + pid + `","revision_id":"` + rev + `","total":6,"items":[
 {"service_id":"video","run_id":"v","origin":"sensitive"},
 {"service_id":"speech","run_id":"s"},
 {"service_id":"music","run_id":"m"},
 {"service_id":"image","run_id":"i"},
 {"service_id":"third","run_id":"t","state":"completed"},
 {"service_id":"speech","run_id":"bad"}]}`)
	g := &runTestGateway{call: func(name string, args map[string]any, principal project.Principal, scope string) any {
		if p != principal {
			t.Error("wrong caller")
		}
		data := map[string]any{"task_id": args["task_id"], "status": "succeeded", "output": "sensitive"}
		if name == "speech.status" {
			if scope != pid || args["project_id"] != pid || len(args) != 2 {
				t.Error("missing project scope")
			}
			if args["task_id"] == "s" {
				data["project_id"] = pid
				data["status"] = "processing"
			}
		} else {
			if scope != "" || len(args) != 1 {
				t.Error("unexpected arguments")
			}
			switch name {
			case "music.status":
				data["task_id"] = "another"
			case "image.status":
				data["project_id"] = rev
			case "video.status":
			case "video.result":
				data["artifact_id"] = "fixed"
				data["project_id"] = pid
			default:
				t.Error("unapproved tool")
			}
		}
		return data
	}}
	for _, bad := range []string{strings.Replace(string(request), pid, rev, 1), strings.Replace(string(request), rev, pid, 1), strings.Replace(string(request), "0}", "1}", 1)} {
		if _, err := readRunStatus(context.Background(), g, p, []byte(bad), page); err == nil {
			t.Fatal("accepted stale page")
		}
	}
	if g.calls.Load() != 0 {
		t.Fatal("forwarded stale page")
	}
	for _, gateway := range []DashboardContentGateway{nil, g} {
		raw, err := readRunStatus(context.Background(), gateway, p, request, page)
		var got runPage
		if err != nil || json.Unmarshal(raw, &got) != nil || len(got.Items) != 6 || strings.Contains(string(raw), "sensitive") {
			t.Fatal("unsafe run status")
		}
		for i, item := range got.Items {
			want := "unknown"
			if gateway != nil && i < 2 {
				want = []string{"completed", "running"}[i]
			}
			if item.State != want {
				t.Errorf("item %d got %q, want %q", i, item.State, want)
			}
		}
	}
	if g.calls.Load() != 6 {
		t.Fatal("unexpected tool count")
	}
}

func TestCompletedVideoRequiresVerifiedProject(t *testing.T) {
	const pid = "01900000-0000-7000-8000-000000000001"
	const rev = "01900000-0000-7000-8000-000000000002"
	p := project.Principal{SubjectID: pid, OrganizationID: rev, RequestID: rev}
	request := []byte(`{"project_id":"` + pid + `","revision_id":"` + rev + `","offset":0}`)
	page := []byte(`{"project_id":"` + pid + `","revision_id":"` + rev + `","total":1,"items":[{"service_id":"video","run_id":"original"}]}`)
	for _, tc := range []struct {
		name, state, scope, receiptProject, receiptTask, receiptStatus, want string
		calls                                                                int32
	}{
		{"confirmed", "succeeded", "", pid, "original", "succeeded", "completed", 2},
		{"already scoped", "succeeded", pid, "", "", "", "completed", 1},
		{"different status project", "succeeded", rev, "", "", "", "unknown", 1},
		{"ongoing", "running", "", "", "", "", "running", 1},
		{"different receipt", "succeeded", "", pid, "other", "succeeded", "unknown", 2},
		{"wrong project", "succeeded", "", rev, "original", "succeeded", "unknown", 2},
		{"missing project", "succeeded", "", "", "original", "succeeded", "unknown", 2},
		{"missing result", "succeeded", "", pid, "original", "pending", "unknown", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &runTestGateway{call: func(name string, args map[string]any, actor project.Principal, scope string) any {
				if actor != p || scope != "" || args["task_id"] != "original" || len(args) != 1 {
					t.Error("unexpected context")
				}
				switch name {
				case "video.status":
					return map[string]any{"task_id": "original", "status": tc.state, "project_id": tc.scope}
				case "video.result":
					return map[string]any{"task_id": tc.receiptTask, "status": tc.receiptStatus, "project_id": tc.receiptProject, "artifact_id": "fixed", "download_path": "private"}
				default:
					t.Error("unexpected tool")
					return nil
				}
			}}
			data, err := readRunStatus(t.Context(), g, p, request, page)
			var out runPage
			if err != nil || json.Unmarshal(data, &out) != nil || len(out.Items) != 1 || out.Items[0].State != tc.want || g.calls.Load() != tc.calls || strings.Contains(string(data), "private") {
				t.Fatal("invalid scope or result", err)
			}
		})
	}
}

const runTestProject = "01900000-0000-7000-8000-000000000001"
const runTestRevision = "01900000-0000-7000-8000-000000000002"

func checkRunPage(t *testing.T, g *runTestGateway, service string, ids, states []string) {
	t.Helper()
	principal := project.Principal{SubjectID: runTestProject, OrganizationID: runTestRevision, RequestID: runTestRevision}
	page := map[string]any{"project_id": runTestProject, "revision_id": runTestRevision, "offset": 0}
	request, _ := json.Marshal(page)
	items := make([]map[string]string, len(ids))
	for i, id := range ids {
		items[i] = map[string]string{"service_id": service, "run_id": id}
	}
	page["items"], page["total"] = items, len(ids)
	source, _ := json.Marshal(page)
	out, err := readRunStatus(t.Context(), g, principal, request, source)
	var got runPage
	if err != nil || json.Unmarshal(out, &got) != nil || len(got.Items) != len(ids) ||
		strings.Contains(string(out), "private") || strings.Contains(string(out), "artifact_id") {
		t.Fatal("missing page or leaked receipt")
	}
	for i, item := range got.Items {
		if item.State != states[i] || item.Run != ids[i] || item.Service != service {
			t.Fatalf("unexpected item %d: %s", i, item.State)
		}
	}
}

func TestImageResultVerifiesOriginalProjectAndArtifact(t *testing.T) {
	for _, tc := range []struct {
		name, state, project, artifact, task, receiptProject, receiptArtifact, receiptStatus, want string
		calls                                                                                      int32
	}{
		{"legacy", "completed", "", "image1", "task", runTestProject, "image1", "", "completed", 2},
		{"scoped", "completed", runTestProject, "image1", "", "", "", "", "completed", 1},
		{"mismatch status", "completed", runTestRevision, "image1", "", "", "", "", "unknown", 1},
		{"unavailable", "completed", "", "image1", "", "", "", "", "unknown", 2},
		{"missing artifact", "completed", "", "", "", "", "", "", "unknown", 1},
		{"different artifact", "completed", "", "image1", "task", runTestProject, "image2", "", "unknown", 2},
		{"different project", "completed", "", "image1", "task", runTestRevision, "image1", "", "unknown", 2},
		{"different task", "completed", "", "image1", "task2", runTestProject, "image1", "", "unknown", 2},
		{"not ready", "completed", "", "image1", "task", runTestProject, "image1", "processing", "unknown", 2},
		{"queued", "queued", "", "", "", "", "", "", "queued", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &runTestGateway{call: func(name string, args map[string]any, p project.Principal, scope string) any {
				if scope != "" || p.SubjectID != runTestProject || len(args) != 1 || args["task_id"] != "task" {
					t.Error("unexpected scope")
				}
				switch name {
				case "image.status":
					return map[string]string{"project_id": tc.project, "task_id": "task", "artifact_id": tc.artifact, "status": tc.state}
				case "image.result":
					return map[string]string{"project_id": tc.receiptProject, "task_id": tc.task, "artifact_id": tc.receiptArtifact, "status": tc.receiptStatus, "download_path": "private"}
				}
				t.Error("unexpected call")
				return nil
			}}
			checkRunPage(t, g, "image", []string{"task"}, []string{tc.want})
			if g.calls.Load() != tc.calls {
				t.Error("unexpected result query")
			}
		})
	}
}

func TestLegacyMusicRunUsesOneScopedListAndVerifiesStatus(t *testing.T) {
	a, b := "art_"+strings.Repeat("a", 32), "art_"+strings.Repeat("b", 32)
	for _, tc := range []struct {
		name, first, second string
		calls               int32
	}{
		{"ok", "completed", "completed", 5},
		{"ambiguous", "unknown", "completed", 4},
		{"other project", "unknown", "unknown", 3},
		{"missing page", "unknown", "unknown", 3},
		{"changed total", "unknown", "unknown", 3},
		{"duplicate task", "unknown", "unknown", 3},
		{"changed artifact", "completed", "unknown", 5},
		{"no project", "completed", "unknown", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &runTestGateway{call: func(name string, args map[string]any, p project.Principal, scope string) any {
				if p.SubjectID != runTestProject || p.OrganizationID != runTestRevision {
					t.Error("wrong identity")
				}
				if name == "music.list" {
					if scope != runTestProject || args["project_id"] != runTestProject || args["limit"] != 50 || len(args) != 3 {
						t.Error("wrong project scope")
					}
					offset := args["offset"].(int)
					total := 51
					var tasks []map[string]any
					if offset == 0 {
						for i := 0; i < 50; i++ {
							tasks = append(tasks, map[string]any{"task_id": "task" + string(rune(65+i)), "project_id": runTestProject})
						}
						tasks[0]["artifact_id"] = a
						tasks[0]["artifacts"] = []map[string]string{{"artifact_id": a}}
					} else {
						last := map[string]any{"task_id": "last", "project_id": runTestProject, "artifacts": []map[string]string{{"artifact_id": b}}, "lyrics_lrc": "private"}
						tasks = append(tasks, last)
						switch tc.name {
						case "ambiguous":
							last["artifact_id"] = a
						case "other project":
							last["project_id"] = runTestRevision
						case "missing page":
							tasks = nil
						case "changed total":
							total++
						case "duplicate task":
							last["task_id"] = "taskA"
						}
					}
					return map[string]any{"offset": offset, "limit": 50, "total": total, "tasks": tasks}
				}
				if name != "music.status" || scope != "" || len(args) != 1 {
					t.Error("unexpected tool")
				}
				id := args["task_id"].(string)
				res := map[string]any{"project_id": runTestProject, "task_id": id, "status": "completed", "artifact_id": a}
				switch id {
				case "taskA":
				case "last":
					if tc.name != "changed artifact" {
						res["artifacts"] = []map[string]string{{"artifact_id": b}}
					}
					if tc.name == "no project" {
						delete(res, "project_id")
					}
				case "ordinary":
					delete(res, "project_id")
				default:
					t.Error("unrecognized task ID")
				}
				return res
			}}
			checkRunPage(t, g, "music", []string{a, b, "ordinary"}, []string{tc.first, tc.second, "unknown"})
			if g.calls.Load() != tc.calls {
				t.Errorf("got %d calls, expected %d", g.calls.Load(), tc.calls)
			}
		})
	}
}

type interruptedRunGateway struct {
	DashboardContentGateway
	cancel context.CancelFunc
	deny   bool
	calls  atomic.Int32
}

func (g *interruptedRunGateway) CallVerified(_ context.Context, name string, args map[string]any, _ project.Principal, _ string) (any, int, error) {
	g.calls.Add(1)
	if name == "image.status" {
		return map[string]any{"structuredContent": map[string]string{"task_id": "image-task", "status": "completed", "artifact_id": "fixed"}}, 200, nil
	}
	if g.deny {
		return map[string]any{"isError": true, "structuredContent": map[string]string{"code": "PERMISSION_DENIED"}}, 200, nil
	}
	g.cancel()
	if name == "music.list" {
		return map[string]any{"structuredContent": map[string]any{"total": 1, "limit": 50, "offset": 0, "tasks": []map[string]string{{"task_id": "resolved", "project_id": runTestProject, "artifact_id": "art_" + strings.Repeat("a", 32)}}}}, 200, nil
	}
	return map[string]any{"structuredContent": map[string]string{"task_id": "image-task", "project_id": runTestProject, "artifact_id": "fixed"}}, 200, nil
}

func TestInterruptedRunLookupNeverAcceptsLateResults(t *testing.T) {
	for _, tc := range []struct {
		service, id string
		calls       int32
	}{{"image", "image-task", 2}, {"music", "art_" + strings.Repeat("a", 32), 1}} {
		for _, denied := range []bool{true, false} {
			ctx, cancel := context.WithCancel(t.Context())
			g := &interruptedRunGateway{cancel: cancel, deny: denied}
			req := map[string]any{"project_id": runTestProject, "revision_id": runTestRevision, "offset": 0}
			request, _ := json.Marshal(req)
			req["total"] = 1
			req["items"] = []map[string]string{{"service_id": tc.service, "run_id": tc.id}}
			page, _ := json.Marshal(req)
			out, err := readRunStatus(ctx, g, project.Principal{OrganizationID: runTestProject, SubjectID: runTestRevision, RequestID: runTestRevision}, request, page)
			cancel()
			var result runPage
			if err != nil || json.Unmarshal(out, &result) != nil || len(result.Items) != 1 || result.Items[0].State != "unknown" || g.calls.Load() != tc.calls {
				t.Errorf("accepted or retried interrupted %s lookup (denied %t)", tc.service, denied)
			}
		}
	}
}

func TestVideoCompletionChecksPrimaryOutput(t *testing.T) {
	for _, tc := range []struct{ name, statusID, statusOutput, id, output, want string }{
		{"missing", "", "", "", "", "unknown"},
		{"empty", "", "", " ", "", "unknown"},
		{"missing despite status", "a", "", "", "", "unknown"},
		{"conflicting result", "", "", "a", "b", "unknown"},
		{"conflicting status", "a", "b", "a", "a", "unknown"},
		{"changed", "b", "", "a", "", "unknown"},
		{"changed alias", "", "b", "a", "a", "unknown"},
		{"primary only", "", "", "a", "", "completed"},
		{"alias only", "", "a", "", "a", "completed"},
		{"consistent", "a", "a", "a", "a", "completed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &runTestGateway{call: func(name string, args map[string]any, p project.Principal, scope string) any {
				switch name {
				case "video.status":
					return map[string]string{"task_id": "task", "status": "succeeded", "artifact_id": tc.statusID, "output_artifact_id": tc.statusOutput}
				case "video.result":
					return map[string]string{"task_id": "task", "project_id": runTestProject, "status": "succeeded", "artifact_id": tc.id, "output_artifact_id": tc.output}
				}
				t.Error("unexpected tool")
				return nil
			}}
			checkRunPage(t, g, "video", []string{"task"}, []string{tc.want})
			if g.calls.Load() != 2 {
				t.Error("expected only original status and result")
			}
		})
	}
}

func TestVideoOrderRunStatus(t *testing.T) {
	const pid = "01900000-0000-7000-8000-000000000001"
	const rev = "01900000-0000-7000-8000-000000000002"
	p := project.Principal{SubjectID: pid, OrganizationID: rev, RequestID: rev}
	request := []byte(`{"project_id":"` + pid + `","revision_id":"` + rev + `","offset":0}`)
	order := "video_order_" + strings.Repeat("a", 32)
	task := "video_task_" + strings.Repeat("b", 32)
	page := []byte(`{"project_id":"` + pid + `","revision_id":"` + rev + `","offset":0,"total":2,"items":[{"service_id":"video","run_id":"` + order + `","task_id":"untrusted"},{"service_id":"video","run_id":"video_order_cccccccccccccccccccccccccccccccc","task_id":"untrusted"}]}`)
	for _, mode := range []string{"ok", "proofV1", "missing", "duplicate", "multiple", "offset", "moved", "project", "task", "order", "output", "incomplete", "wrongProof", "missingDigest", "otherProject", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var lists atomic.Int32
			output := func() map[string]any {
				return map[string]any{"order_id": order, "output_id": "0", "task_id": task, "generation": "completed", "collection": "stored", "delivery": "validated", "integrity": "passed"}
			}
			g := &runTestGateway{call: func(name string, args map[string]any, actor project.Principal, scope string) any {
				if p != actor {
					t.Error("wrong actor")
				}
				if name == "video.list" {
					lists.Add(1)
					if scope != pid || args["project_id"] != pid || args["view"] != "orders" || args["limit"] != 50 {
						t.Error("wrong project or view")
					}
					offset := args["offset"].(int)
					rows := []any{}
					total := 51
					if offset == 0 {
						for i := 0; i < 50; i++ {
							rows = append(rows, map[string]any{"order_id": fmt.Sprintf("video_order_%032x", i), "output_count": 2, "outputs": []any{}})
						}
					} else {
						id := order
						if mode == "duplicate" {
							id = "video_order_" + strings.Repeat("0", 32)
						}
						if mode == "missing" {
							id = "other"
						}
						outputs := []any{output()}
						if mode == "multiple" {
							outputs = append(outputs, output())
						}
						rows = append(rows, map[string]any{"order_id": id, "output_count": len(outputs), "outputs": outputs})
						if mode == "offset" {
							offset = 0
						}
						if mode == "moved" {
							total++
						}
					}
					return map[string]any{"orders": rows, "total": total, "limit": 50, "offset": offset}
				}
				if args["task_id"] != task {
					t.Errorf("%s received an order instead of a task", name)
					return nil
				}
				if name == "video.status" {
					slot := output()
					data := map[string]any{"task_id": task, "order_id": order, "order": slot, "status": "succeeded"}
					switch mode {
					case "project":
						data["project_id"] = rev
					case "task":
						data["task_id"] = "other"
					case "order":
						data["order_id"] = "other"
					case "output":
						slot["output_id"] = "1"
					case "incomplete":
						slot["integrity"] = "unverified"
					}
					return data
				}
				if name != "video.result" || args["execution_proof_only"] != true {
					t.Error("not proof only")
					return nil
				}
				proof := map[string]any{"order_id": order, "task_id": task, "status": "succeeded", "sha256": strings.Repeat("d", 64)}
				switch mode {
				case "wrongProof":
					proof["order_id"] = "different"
				case "missingDigest":
					delete(proof, "sha256")
				case "interrupted":
					cancel()
				case "proofV1", "otherProject":
					proof = map[string]any{"schema_version": 1, "run_id": task, "project_id": pid, "service_id": "video", "state": "succeeded", "outputs": []any{map[string]any{"sha256": strings.Repeat("d", 64), "size": 42, "mime": "video/mp4"}}}
					if mode == "otherProject" {
						proof["project_id"] = rev
					}
				}
				return map[string]any{"execution_proof": proof}
			}}
			raw, err := readRunStatus(ctx, g, p, request, page)
			var got struct {
				Items []map[string]string `json:"items"`
			}
			if err != nil || json.Unmarshal(raw, &got) != nil || len(got.Items) != 2 || lists.Load() != 2 || strings.Contains(string(raw), "untrusted") || strings.Contains(string(raw), "sha256") {
				t.Fatalf("unexpected response %s, lists %d", raw, lists.Load())
			}
			for i, item := range got.Items {
				if i == 0 && (mode == "ok" || mode == "proofV1") {
					if item["state"] != "completed" || item["task_id"] != task || item["run_id"] != order {
						t.Error("lost verified order")
					}
				} else if item["state"] != "unknown" || item["task_id"] != "" {
					t.Error("unverified order")
				}
			}
		})
	}
}
