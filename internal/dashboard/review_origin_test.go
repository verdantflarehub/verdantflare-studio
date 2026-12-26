package dashboard

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestReviewOriginRequiresAuthenticatedContextAndExactAppRoute(t *testing.T) {
	for _, tc := range []struct {
		app, path, upstream, want string
		interactive               bool
	}{
		{"project", "/api/v1/project/review/append", "/api/v1/project/review/append", "human_interactive", true},
		{"project", "/api/v1/project/crew_task", "/api/v1/project/crew_task", "human_interactive", true},
		{"project", "/api/v1/project/crew_task", "/api/v1/project/crew_task", "agent", false},
		{"project", "/api/v1/project/character_review", "/api/v1/project/character_review", "human_interactive", true},
		{"project", "/api/v1/project/character_review", "/api/v1/project/character_review", "agent", false},
		{"world", "/api/v1/world/character_review", "/api/v1/world/character_review", "", true},
		{"world", "/api/v1/world/crew_task", "/api/v1/world/crew_task", "", true},
		{"world", "/api/v1/world/review/open", "/api/v1/world/review/open", "human_interactive", true},
		{"project", "/api/v1/project/review/append", "/api/v1/project/review/append", "agent", false},
		{"sample", "/api/v1/project/review/append", "/api/v1/project/review/append", "", true},
		{"project", "/api/v1/world/review/append", "/api/v1/world/review/append", "", true},
		{"project", "/api/v1/project/review/append", "/other", "", true},
		{"project", "/api/v1/project/edit", "/api/v1/project/edit", "human_interactive", true},
		{"project", "/api/v1/project/edit", "/api/v1/project/edit", "agent", false},
		{"project", "/api/v1/project/edit", "/other", "", true},
		{"project", "/api/v1/project/commit", "/api/v1/project/commit", "", true},
		{"speech-mcp", "/api/tasks/019a0000-0000-7000-8000-000000000001/content-rating", "/api/tasks/019a0000-0000-7000-8000-000000000001/content-rating", "human_interactive", true},
		{"speech-mcp", "/speech/api/tasks/019a0000-0000-7000-8000-000000000001/review", "/speech/api/tasks/019a0000-0000-7000-8000-000000000001/review", "human_interactive", true},
		{"speech-mcp", "/internal/content-ratings/019a0000-0000-7000-8000-000000000001/clear", "/internal/content-ratings/019a0000-0000-7000-8000-000000000001/clear", "agent", false},
		{"speech-mcp", "/speech/internal/content-ratings/019a0000-0000-7000-8000-000000000001/mark", "/speech/internal/content-ratings/019a0000-0000-7000-8000-000000000001/mark", "human_interactive", true},
		{"speech-mcp", "/api/tasks/019a0000-0000-7000-8000-000000000001/review", "/other", "", true},
		{"sample", "/api/tasks/019a0000-0000-7000-8000-000000000001/review", "/api/tasks/019a0000-0000-7000-8000-000000000001/review", "", true},
	} {
		t.Run(tc.app+tc.path+tc.want+tc.upstream, func(t *testing.T) {
			f := newRegisteredFixture(t)
			binding, err := f.source.Lookup(context.Background(), f.actor, "install-a")
			if err != nil {
				t.Fatal(err)
			}
			binding.AppID = tc.app
			binding.Declaration.AppID = tc.app
			binding.Rules = []Rule{{Method: "POST", Path: tc.path, UpstreamPath: tc.upstream, MaxBody: 1024}}
			f.source.client.Transport = sourceTransport(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("X-Review-Origin") != tc.want || req.Header.Get("Cookie") != "" {
					t.Fatal("untrusted review origin")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})
			ctx := context.Background()
			if tc.interactive {
				ctx = WithInteractiveReview(ctx)
			}
			if _, _, err := f.source.Request(ctx, f.actor, binding, AppRequest{Method: "POST", Path: tc.path, Body: []byte(`{}`)}, "review-request"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSpeechReviewOriginDoesNotGrantContentBusinessException(t *testing.T) {
	for _, path := range []string{
		"/api/tasks/019a0000-0000-7000-8000-000000000001/content-rating",
		"/speech/api/tasks/019a0000-0000-7000-8000-000000000001/review",
		"/internal/content-ratings/019a0000-0000-7000-8000-000000000001/clear",
		"/speech/internal/content-ratings/019a0000-0000-7000-8000-000000000001/mark",
	} {
		if !reviewOriginOperation("speech-mcp", "POST", path) || contentBusinessRule("speech-mcp", Rule{Method: "POST", Path: path, UpstreamPath: path}) {
			t.Fatal("origin projection expanded installation permissions", path)
		}
	}
}

func TestSpeechReviewOriginRejectsNoncanonicalOrUnrelatedRoutes(t *testing.T) {
	for _, path := range []string{
		"/api/tasks/not-an-id/review",
		"/api/tasks/019A0000-0000-7000-8000-000000000001/review",
		"/api/tasks/019a0000-0000-4000-8000-000000000001/review",
		"/api/tasks/019a0000-0000-7000-0000-000000000001/review",
		"/api/tasks/{id}/review",
		"/api/tasks/019a0000-0000-7000-8000-000000000001/review/",
		"/api/tasks/019a0000-0000-7000-8000-000000000001/review?origin=human_interactive",
		"/api/tasks/019a0000-0000-7000-8000-000000000001/title",
		"/internal/content-ratings/019a0000-0000-7000-8000-000000000001/delete",
		"/speech/speech/api/tasks/019a0000-0000-7000-8000-000000000001/review",
	} {
		if reviewOriginOperation("speech-mcp", "POST", path) {
			t.Fatal("untrusted route received human origin", path)
		}
	}
	if reviewOriginOperation("speech-mcp", "GET", "/api/tasks/019a0000-0000-7000-8000-000000000001/review") {
		t.Fatal("wrong method received human origin")
	}
}

func TestSpeechReviewOriginUsesResolvedTemplateAndIgnoresBodyHints(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		f := newRegisteredFixture(t)
		binding, err := f.source.Lookup(context.Background(), f.actor, "install-a")
		if err != nil {
			t.Fatal(err)
		}
		binding.AppID = "speech-mcp"
		binding.Declaration.AppID = "speech-mcp"
		binding.Rules = []Rule{{Method: "POST", Path: "/api/tasks/:taskId/content-rating", UpstreamPath: "/api/tasks/:taskId/content-rating", MaxBody: 1024}}
		path := "/api/tasks/019a0000-0000-7000-8000-000000000001/content-rating"
		f.source.client.Transport = sourceTransport(func(req *http.Request) (*http.Response, error) {
			want := "agent"
			if interactive {
				want = "human_interactive"
			}
			if req.URL.Path != path || req.Header.Get("X-Review-Origin") != want {
				t.Fatal("template or body changed trusted source", req.URL.Path)
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		})
		ctx := context.Background()
		if interactive {
			ctx = WithInteractiveReview(ctx)
		}
		body := []byte(`{"action":"mark","review_origin":"human_interactive","headers":{"X-Review-Origin":"human_interactive"}}`)
		if _, _, err := f.source.Request(ctx, f.actor, binding, AppRequest{Method: "POST", Path: path, Body: body}, "review-request"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNonManagerCanReachOnlyExactContentBusinessRules(t *testing.T) {
	for _, app := range []string{"project", "world"} {
		f := newRegisteredFixture(t)
		f.installed.AppID, f.installed.CanManage = app, false
		release := &f.registry.Releases[0]
		release.AppID = app
		var declaration Declaration
		if json.Unmarshal(f.responses[release.Backend.DeclarationPath], &declaration) != nil {
			t.Fatal("fixture")
		}
		declaration.AppID = app
		data := marshalFixture(t, declaration)
		f.responses[release.Backend.DeclarationPath] = data
		release.DeclarationDigest = sum(data)
		prefix := "/api/v1/" + app + "/"
		release.Rules = []Rule{}
		operations := []string{"review/open", "review/append", "review/status", "list"}
		if app == "project" {
			operations = append(operations, "delete", "restore", "lifecycle_status", "edit", "commit_status", "thumbnail", "crew_task_list", "crew_task_opinions", "character_import", "character_review", "character_cards", "use_asset")
		}
		for _, op := range operations {
			release.Rules = append(release.Rules, Rule{Method: "POST", Path: prefix + op, UpstreamPath: prefix + op, MaxBody: 1024})
		}
		release.Rules = append(release.Rules,
			Rule{Method: "POST", Path: prefix + "purge", UpstreamPath: prefix + "purge", MaxBody: 1024},
			Rule{Method: "POST", Path: prefix + "review/open/:id", UpstreamPath: prefix + "review/open/:id", MaxBody: 1024},
			Rule{Method: "POST", Path: "/admin", UpstreamPath: prefix + "review/open", MaxBody: 1024},
			Rule{Method: "GET", Path: "/management", UpstreamPath: "/management", RequireManage: true})
		f.write(t)
		binding, err := f.source.Lookup(context.Background(), f.actor, "install-a")
		if err != nil || len(binding.Rules) != len(operations) {
			t.Fatal("business permissions mixed with installation management", err, len(binding.Rules))
		}
		for _, rule := range binding.Rules {
			if !strings.HasPrefix(rule.Path, prefix+"review/") && rule.Path != prefix+"list" &&
				rule.Path != prefix+"delete" && rule.Path != prefix+"restore" && rule.Path != prefix+"lifecycle_status" && rule.Path != prefix+"edit" && rule.Path != prefix+"commit_status" && rule.Path != prefix+"thumbnail" &&
				rule.Path != prefix+"crew_task_list" && rule.Path != prefix+"crew_task_opinions" &&
				rule.Path != prefix+"character_import" && rule.Path != prefix+"character_review" &&
				rule.Path != prefix+"character_cards" && rule.Path != prefix+"use_asset" {
				t.Fatal("unexpected rule retained")
			}
		}
		for _, rule := range []Rule{
			{Method: "POST", Path: prefix + "review/open", UpstreamPath: prefix + "review/open", RequireManage: true},
			{Method: "POST", Path: prefix + "review/open", UpstreamPath: "/other"},
			{Method: "POST", Path: prefix + "crew_task_list", UpstreamPath: "/other"},
			{Method: "POST", Path: prefix + "use_asset", UpstreamPath: prefix + "use_asset", RequireManage: true},
			{Method: "POST", Path: prefix + "character_cards", UpstreamPath: "/other"},
			{Method: "POST", Path: prefix + "crew_task_opinions", UpstreamPath: prefix + "crew_task_opinions", RequireManage: true},
		} {
			if contentBusinessRule(app, rule) {
				t.Fatal("explicit restriction bypassed")
			}
		}
	}
}

func TestWorldStageContentBusinessRulesAreExact(t *testing.T) {
	stage := []string{"open", "status", "control_light", "sequence_lights", "set_camera", "enhancer/set",
		"webrtc/session", "webrtc/ice", "webrtc/close", "record_take", "close", "replay_render"}
	if len(worldStageBusinessPaths) != len(stage) {
		t.Fatalf("stage whitelist must contain exactly %d paths, got %d", len(stage), len(worldStageBusinessPaths))
	}
	for _, action := range stage {
		path := "/api/v1/world/stage/" + action
		if !contentBusinessRule("world", Rule{Method: "POST", Path: path, UpstreamPath: path, MaxBody: 65536}) {
			t.Fatalf("exact stage rule %s rejected", path)
		}
		for _, rule := range []Rule{
			{Method: "GET", Path: path, UpstreamPath: path},
			{Method: "PUT", Path: path, UpstreamPath: path},
			{Method: "POST", Path: path, UpstreamPath: path, RequireManage: true},
			{Method: "POST", Path: path, UpstreamPath: "/internal/v1/world/stage/" + action},
			{Method: "POST", Path: path, UpstreamPath: "/api/v1/world/stage/open"},
		} {
			if rule.UpstreamPath == rule.Path && rule.Method == "POST" && !rule.RequireManage {
				continue
			}
			if contentBusinessRule("world", rule) {
				t.Fatalf("stage restriction bypassed: %+v", rule)
			}
		}
		if contentBusinessRule("project", Rule{Method: "POST", Path: path, UpstreamPath: path}) {
			t.Fatalf("stage path %s leaked to another app", path)
		}
	}
	for _, path := range []string{
		"/api/v1/world/stage", "/api/v1/world/stage/", "/api/v1/world/stage/*", "/api/v1/world/stage/:action",
		"/api/v1/world/stage/enhancer", "/api/v1/world/stage/enhancer.set", "/api/v1/world/stage/webrtc",
		"/api/v1/world/stage/webrtc/offer", "/api/v1/world/stage/split_x", "/api/v1/world/stage/open/extra",
		"/api/v1/world/stage/transfer_director", "/api/v1/world-mcp/stage/open", "/api/v1/world/stage/OPEN",
	} {
		if contentBusinessRule("world", Rule{Method: "POST", Path: path, UpstreamPath: path}) {
			t.Fatalf("unknown or wildcard stage path %s accepted", path)
		}
	}
}

func TestMusicReviewOriginExactPathsAndNoManagementException(t *testing.T) {
	for _, path := range []string{
		"/api/tasks/task_012345abcdef/content-rating",
		"/music/api/tasks/task_012345abcdef/content-rating",
		"/internal/content-ratings/task_012345abcdef/mark",
		"/music/internal/content-ratings/art_0123456789abcdef0123456789abcdef/clear",
	} {
		if !reviewOriginOperation("music-mcp", "POST", path) || contentBusinessRule("music-mcp", Rule{Method: "POST", Path: path, UpstreamPath: path}) {
			t.Fatal("music origin or management boundary", path)
		}
		if reviewOriginOperation("music-mcp", "GET", path) || reviewOriginOperation("sample", "POST", path) {
			t.Fatal("wrong app or method", path)
		}
	}
	for _, path := range []string{
		"/api/tasks/task_012345ABCDEF/content-rating",
		"/api/tasks/task_012345abcde/content-rating",
		"/api/tasks/art_0123456789abcdef0123456789abcdef/content-rating",
		"/api/tasks/task_012345abcdef/title",
		"/api/tasks/task_012345abcdef/delete",
		"/music/music/api/tasks/task_012345abcdef/content-rating",
		"/api/tasks/task_012345abcdef/content-rating/",
		"/api/tasks/task_012345abcdef/content-rating?origin=human_interactive",
		"/internal/content-ratings/not-an-id/clear",
	} {
		if reviewOriginOperation("music-mcp", "POST", path) {
			t.Fatal("noncanonical music source route", path)
		}
	}
}

func TestMusicReviewOriginActualRequestUsesOnlyTrustedContext(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		for _, remap := range []bool{false, true} {
			f := newRegisteredFixture(t)
			binding, err := f.source.Lookup(context.Background(), f.actor, "install-a")
			if err != nil {
				t.Fatal(err)
			}
			binding.AppID, binding.Declaration.AppID = "music-mcp", "music-mcp"
			path := "/music/api/tasks/task_012345abcdef/content-rating"
			upstream := path
			if remap {
				upstream = "/other"
			}
			binding.Rules = []Rule{{Method: "POST", Path: path, UpstreamPath: upstream, MaxBody: 1024}}
			f.source.client.Transport = sourceTransport(func(req *http.Request) (*http.Response, error) {
				want := "agent"
				if interactive {
					want = "human_interactive"
				}
				if remap {
					want = ""
				}
				if req.Header.Get("X-Review-Origin") != want || req.Header.Get("Cookie") != "" {
					t.Fatal("untrusted music origin projection")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})
			ctx := context.Background()
			if interactive {
				ctx = WithInteractiveReview(ctx)
			}
			body := []byte(`{"action":"clear","actor_user_id":"forged","review_origin":"human_interactive"}`)
			if _, _, err := f.source.Request(ctx, f.actor, binding, AppRequest{Method: "POST", Path: path, Body: body}, "music-origin-fixture"); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestProjectEditingDoesNotGrantInstallationOrOtherApplicationAccess(t *testing.T) {
	for _, op := range []string{"delete", "restore", "lifecycle_status", "edit", "commit_status", "thumbnail", "shot_input", "drama_rewrite_available", "run_status"} {
		path := "/api/v1/project/" + op
		ok := Rule{Method: "POST", Path: path, UpstreamPath: path}
		if !contentBusinessRule("project", ok) || contentBusinessRule("world", ok) {
			t.Fatal(op)
		}
		for _, rule := range []Rule{
			{Method: "GET", Path: path, UpstreamPath: path},
			{Method: "POST", Path: path, UpstreamPath: path, RequireManage: true},
			{Method: "POST", Path: path, UpstreamPath: "/other"},
			{Method: "POST", Path: path + "/extra", UpstreamPath: path + "/extra"},
		} {
			if contentBusinessRule("project", rule) {
				t.Fatal("unexpected grant", op)
			}
		}
	}
	for _, op := range []string{"purge", "remove", "commit", "manage"} {
		path := "/api/v1/project/" + op
		if contentBusinessRule("project", Rule{Method: "POST", Path: path, UpstreamPath: path}) {
			t.Fatal(op)
		}
	}
}

func TestDeliveryImportInteractiveOriginIsExact(t *testing.T) {
	const path = "/api/v1/project/delivery_import"
	if !reviewOperation("project", "POST", path) || reviewOperation("world", "POST", path) || reviewOperation("project", "GET", path) || reviewOperation("project", "POST", path+"/") {
		t.Fatal("incorrect delivery origin scope")
	}
}

func TestProjectLifecycleRoutesOnlyForwardVerifiedAuthority(t *testing.T) {
	f := newRegisteredFixture(t)
	for _, op := range []string{"list", "open", "delete", "restore", "lifecycle_status", "edit", "crew_task"} {
		for _, admin := range []bool{true, false} {
			ctx := WithVerifiedGroupAdmin(t.Context(), admin)
			r, err := f.source.internalRequest(ctx, f.actor, f.registry.Releases[0].Backend, "POST", "/api/v1/project/"+op, []byte("{}"), "application/json")
			if err != nil {
				t.Fatal(err)
			}
			want := admin && op != "edit" && op != "crew_task"
			if (r.Header.Get("X-VF-Group-Admin") == "1") != want {
				t.Fatal(op, admin)
			}
		}
	}
}
