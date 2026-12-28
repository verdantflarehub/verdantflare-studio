package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func desktopCompleteProject(t *testing.T, r ServiceRegistration) (ServiceRegistration, DesktopDomainPolicy) {
	t.Helper()
	raw, err := os.ReadFile("testdata/desktop-project-complete-tools.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &r.Tools); err != nil {
		t.Fatal(err)
	}
	_, digest, err := desktopNamedDefinitions(r, "project", desktopProjectNames)
	if err != nil {
		t.Fatal(err)
	}
	return r, DesktopDomainPolicy{r.Version, digest}
}

func TestDesktopCompleteProjectBoundaryAndOriginalSchema(t *testing.T) {
	desktopSplitCredentials(t)
	g := &Gateway{httpClient: &http.Client{}, services: desktopRegistrations(t)}
	base := desktopBuild(t, g, &desktopconnection.CredentialConsumer{}, &desktopconnection.UploadRegistry{})
	r, pin := desktopCompleteProject(t, g.services["project"])
	g.services["project"] = r
	p := base.policy
	p.Project = pin
	d, err := NewDesktop(g, base.consumer, base.artifact, base.image, p)
	if err != nil || len(d.definitions) != 19 || !sort.StringsAreSorted(desktopProjectNames) {
		t.Fatal("complete original schema did not compile", err)
	}
	raw := []byte(`{"commit_id":"` + desktopArtifactID() + `","name":"Desktop project","category":"test","entry_path":"entry.md","entry_text":"# Draft"}`)
	if _, err = d.arguments("project.create", raw); err == nil {
		t.Fatal("original profile gained project creation")
	}
	d.audio = &DesktopAudio{} // Only checks the profile admission and schemas.
	if _, err = d.arguments("project.create", raw); err != nil {
		t.Fatal("original create schema rejected", err)
	}
	for _, bad := range []string{
		`{"commit_id":"` + desktopArtifactID() + `","name":"x","category":"test","entry_path":"../entry.md","entry_text":""}`,
		`{"commit_id":"` + desktopArtifactID() + `","name":"x","category":"test","entry_path":"entry.md","entry_text":"","X-User-Id":"spoof"}`,
	} {
		if _, err = d.arguments("project.create", []byte(bad)); err == nil {
			t.Fatal("unsafe create arguments admitted")
		}
	}
	if _, err = d.arguments("project.hidden", []byte(`{}`)); err == nil {
		t.Fatal("unknown project operation admitted")
	}
	r.Tools[0].Description += " changed"
	g.services["project"] = r
	if d.current() == nil {
		t.Fatal("complete directory drift accepted")
	}
}

func legacyDesktopPublicNames() []string {
	// These snapshots predate fixed-only imports. Their full definitions
	// still pin the service, but retired routes must never reach discovery.
	return []string{
		"artifact.read", "artifact.write", "world.commit_status", "world.get", "world.list", "world.register",
		"project.commit", "project.commit_status", "project.list", "project.open", "project.use_asset",
		"image.cancel", "image.capabilities", "image.create", "image.edit", "image.faceswap", "image.import_delete",
		"image.inpaint", "image.list", "image.rate_content", "image.result", "image.status",
	}
}

func exactLegacyDesktopDirectory(tools []ToolDefinition) bool {
	want := legacyDesktopPublicNames()
	sort.Strings(want)
	if len(tools) != len(want) {
		return false
	}
	for i, tool := range tools {
		if tool.Name != want[i] {
			return false
		}
	}
	return true
}

// Real CredentialConsumer and disposable PostgreSQL; the Project and media TLS
// peers are protocol fixtures, not the independent Project service or WorkBuddy.
func TestDesktopCompleteProjectTLSProfileIsolationAndDispatch(t *testing.T) {
	for _, scope := range []string{desktopconnection.WorkBuddyImageScope, desktopconnection.WorkBuddyVideoScope, desktopconnection.WorkBuddyMediaScope} {
		t.Run(scope, func(t *testing.T) {
			f := newDesktopImageFixtureScope(t, scope)
			var calls atomic.Int32
			var revoke atomic.Bool
			base, g := desktopPeer(t, f, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var rpc struct {
					ID     string `json:"id"`
					Params struct {
						Name      string         `json:"name"`
						Arguments map[string]any `json:"arguments"`
					} `json:"params"`
				}
				if json.NewDecoder(r.Body).Decode(&rpc) != nil || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("s", 32) || r.Header.Get("X-User-Id") != f.identity.SubjectID || r.Header.Get("X-Organization-Id") != f.identity.OrganizationID || r.Header.Get("X-Request-Id") != f.requestID || r.Header.Get("Cookie") != "" || r.Header.Get("X-Project-Id") != "" {
					t.Error("project request identity changed")
				}
				if rpc.Params.Name == "project.create" && rpc.Params.Arguments["commit_id"] != "01900000-0000-7000-8000-000000000001" {
					t.Error("create idempotency key changed")
				}
				if revoke.Load() {
					f.core.mu.Lock()
					f.core.denied = true
					f.core.mu.Unlock()
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": map[string]any{"content": []map[string]string{{"type": "text", "text": "project-result"}}, "structuredContent": map[string]string{"project_id": "01900000-0000-7000-8000-000000000002"}, "isError": false}})
			})
			projectRegistration, pin := desktopCompleteProject(t, g.services["project"])
			g.services["project"] = projectRegistration
			p := base.policy
			p.Project = pin
			video := desktopVideoRegistration(t)
			video.Endpoint = projectRegistration.Endpoint
			g.services["video"] = video
			_, digest, _ := videoDefinitions(video)
			for domain, registration := range desktopAudioRegistrations(t, projectRegistration.Endpoint) {
				g.services[domain] = registration
			}
			d, err := NewDiscoveringDesktopWithAudio(g, f.consumer, base.artifact, p, base.image.policy, DesktopVideoPolicy{video.Version, digest}, desktopAudioFixturePolicy(t, g.audioSnapshot()))
			if err != nil {
				t.Fatal(err)
			}
			tools, err := d.Tools(t.Context(), f.resolve)
			if err != nil {
				t.Fatal(err)
			}
			checkLegacyProfile(t, tools, scope, extraProjectNames()...)
			id := "01900000-0000-7000-8000-000000000001"
			raw := []byte(`{"commit_id":"` + id + `","name":"Desktop project","category":"test","entry_path":"entry.md","entry_text":"# Draft"}`)
			if scope != desktopconnection.WorkBuddyMediaScope {
				for _, name := range desktopProjectNames {
					i := sort.SearchStrings(desktopDomainNames["project"], name)
					if i < len(desktopDomainNames["project"]) && desktopDomainNames["project"][i] == name {
						continue
					}
					if _, _, err = d.Call(t.Context(), f.resolve, name, raw); !errors.Is(err, project.ErrForbidden) || calls.Load() != 0 {
						t.Fatal("old profile gained operation", name, err)
					}
					for _, tool := range tools {
						if tool.Name == name {
							t.Fatal("hidden operation discovered", name)
						}
					}
				}
				return
			}
			if _, status, err := d.Call(t.Context(), f.resolve, "project.create", raw); err != nil || status != 200 || calls.Load() != 1 {
				t.Fatal("create dispatch failed", status, err)
			}
			for name, args := range map[string]string{
				"project.commit":           `{"project_id":"` + id + `","expected_revision_id":"` + id + `","commit_id":"` + id + `","changes":{"set_metadata":{"name":"Saved project"}}}`,
				"project.open":             `{"project_id":"` + id + `"}`,
				"project.delete":           `{"project_id":"` + id + `","expected_revision_id":"` + id + `","change_id":"` + id + `","expected_lifecycle_version":0}`,
				"project.restore":          `{"project_id":"` + id + `","expected_revision_id":"` + id + `","change_id":"` + id + `","expected_lifecycle_version":1}`,
				"project.lifecycle_status": `{"project_id":"` + id + `","change_id":"` + id + `"}`,
			} {
				if _, status, err := d.Call(t.Context(), f.resolve, name, []byte(args)); err != nil || status != 200 {
					t.Fatal(name, status, err)
				}
			}
			before := calls.Load()
			if _, _, err = d.Call(t.Context(), f.resolve, "project.create", []byte(`{}`)); err == nil || calls.Load() != before {
				t.Fatal("invalid create dispatched")
			}
			revoke.Store(true)
			if value, status, err := d.Call(t.Context(), f.resolve, "project.create", raw); err == nil || value != nil || status != 403 || calls.Load() != before+1 {
				t.Fatal("revoked create reply released or redispatched", status, err)
			}
		})
	}
}

func TestProductionDirectoryRequiresSeparatePin(t *testing.T) {
	r, old := desktopCompleteProject(t, desktopRegistrations(t)["project"])
	for _, name := range desktopProductionNames {
		if i := sort.SearchStrings(desktopProjectNames, name); i < len(desktopProjectNames) && desktopProjectNames[i] == name {
			continue
		}
		r.Tools = append(r.Tools, ToolDefinition{Name: name, Description: "test only", InputSchema: map[string]any{"type": "object"}})
	}
	tools, _, err := desktopPinnedDefinitions(r, "project", old)
	if err != nil || len(tools) != len(desktopProjectNames) {
		t.Fatal("old profile drift")
	}
	_, hash, err := desktopNamedDefinitions(r, "project", desktopProductionNames)
	if err != nil || hash == old.ToolsSHA256 {
		t.Fatal("new profile has no independent pin")
	}
	current := DesktopDomainPolicy{Version: r.Version, ToolsSHA256: hash}
	tools, _, err = desktopPinnedDefinitions(r, "project", current)
	if err != nil || len(tools) != len(desktopProjectNames)+4 {
		t.Fatal("production directory missing")
	}
	r.Tools[len(r.Tools)-1].Description = "changed"
	if _, _, err = desktopPinnedDefinitions(r, "project", current); err == nil {
		t.Fatal("accepted changed tool")
	}
}

func TestProductionProjectSourceSchemas(t *testing.T) {
	path := os.Getenv("VF_PROJECT_SCHEMA_TEST_FILE")
	if path == "" {
		t.Skip("cross-repository Project schema not supplied")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	desktopSplitCredentials(t)
	g := &Gateway{httpClient: &http.Client{}, services: desktopRegistrations(t)}
	base := desktopBuild(t, g, &desktopconnection.CredentialConsumer{}, &desktopconnection.UploadRegistry{})
	r := g.services["project"]
	if err = json.Unmarshal(raw, &r.Tools); err != nil {
		t.Fatal(err)
	}
	// Exercise both an installed legacy catalog and a preview-free source tree.
	profileNames := func(names []string) []string {
		if slices.ContainsFunc(r.Tools, func(tool ToolDefinition) bool { return tool.Name == "project.thumbnail" }) {
			return names
		}
		return slices.DeleteFunc(slices.Clone(names), projectPreviewTool)
	}
	production, characterNames, full := profileNames(desktopProductionNames), profileNames(desktopCharacterNames), profileNames(desktopFullProductionNames)
	_, hash, err := desktopNamedDefinitions(r, "project", production)
	if err != nil {
		t.Fatal(err)
	}
	g.services["project"] = r
	p := base.policy
	p.Project = DesktopDomainPolicy{Version: r.Version, ToolsSHA256: hash}
	d, err := NewDesktop(g, base.consumer, base.artifact, base.image, p)
	if err != nil {
		t.Fatal(err)
	}
	req := []byte(`{"project_id":"` + desktopArtifactID() + `","expected_revision_id":"` + desktopArtifactID() + `","operation_id":"` + desktopArtifactID() + `","target":{"kind":"shot","episode":"one","scene":"dock","key":"arrival"},"instruction":"简化对白"}`)
	if _, err = d.arguments("project.drama_rewrite", req); err == nil {
		t.Fatal("unapproved profile")
	}
	d.audio = &DesktopAudio{}
	if _, err = d.arguments("project.drama_rewrite", req); err != nil {
		t.Fatal("rewrite contract", err)
	}
	if _, err = d.arguments("project.crew_task_list", []byte(`{"project_id":"`+desktopArtifactID()+`","include_production":true}`)); err != nil {
		t.Fatal("list contract", err)
	}
	if _, err = d.arguments("project.drama_rewrite", []byte(strings.Replace(string(req), `"target":`, `"token":"not-accepted","target":`, 1))); err == nil {
		t.Fatal("custom credential")
	}
	if _, err = d.arguments("project.list", []byte(`{"include_creation_groups":true,"limit":1}`)); err != nil {
		t.Fatal("creation group discovery", err)
	}
	create := `{"name":"Example","category":"ai_short_drama","entry_path":"review.md","entry_text":"sample","commit_id":"` + desktopArtifactID() + `","group_id":"`
	if _, err = d.arguments("project.create", []byte(create+desktopArtifactID()+`"}`)); err != nil {
		t.Fatal("scoped project creation", err)
	}
	if _, err = d.arguments("project.create", []byte(create+`bad"}`)); err == nil {
		t.Fatal("invalid group")
	}
	// Exercise the real Project declarations without sending requests or
	// touching a user's project. Every pinned name needs an accepted payload.
	projectID, revision, commit, task := desktopArtifactID(), desktopArtifactID(), desktopArtifactID(), desktopArtifactID()
	t.Run("workbench", func(t *testing.T) {
		check := func(t *testing.T, tool string, args map[string]any, allowed bool) {
			t.Helper()
			raw, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = d.arguments(tool, raw); (err == nil) != allowed {
				t.Fatalf("%s expected valid=%t, got %v", tool, allowed, err)
			}
		}
		forms := map[string][]string{
			"ai_short_drama": {"film", "short_drama", "series", "short_film"},
			"script":         {"original", "adapt", "batch", "polish"},
			"creative_video": {"mv", "dance", "ad", "talk"},
			"music":          {"song", "album", "score"},
			"image":          {"poster", "art", "photo"},
		}
		for category, formats := range forms {
			for _, format := range formats {
				t.Run(format, func(t *testing.T) {
					args := map[string]any{"commit_id": commit, "name": "Sample", "category": category, "production_format": format, "entry_path": "brief.md", "entry_text": "Brief"}
					check(t, "project.create", args, true)
					if format == "mv" || format == "film" {
						source := map[string]any{"project_id": projectID, "revision_id": revision, "object": "draft/2"}
						args["source_work"] = source
						check(t, "project.create", args, true)
						delete(source, "revision_id")
						check(t, "project.create", args, false)
					}
				})
			}
		}
		op := map[string]any{"object": "shot/E01/S01/SH003", "field": "lighting", "action": "draft", "value": "风灯保持亮着"}
		save := map[string]any{"project_id": projectID, "expected_revision_id": revision, "commit_id": commit, "changes": map[string]any{"workbench": []any{op}}}
		check(t, "project.commit", save, true)
		op["action"], op["base"], op["reason"], op["impact"] = "suggest", revision, "提前灭灯", "核对下一镜光线"
		check(t, "project.commit", save, true)
		for _, action := range []string{"edit", "adopt", "keep", "attach"} {
			op["action"] = action
			check(t, "project.commit", save, false)
		}
		check(t, "project.drama_rewrite", map[string]any{
			"project_id": projectID, "expected_revision_id": revision, "operation_id": commit,
			"instruction": "只改选中对白", "target": map[string]any{"kind": "script_polish", "key": "draft/2", "excerpt": "等一等。"},
		}, true)
	})
	locator := map[string]any{"kind": "project", "project_id": projectID, "content_revision_id": revision, "material_key": "hall", "state_key": "day", "version_key": "first"}
	lifecycle := map[string]any{"project_id": projectID, "change_id": commit, "expected_revision_id": revision, "expected_lifecycle_version": 1}
	status := map[string]any{"project_id": projectID, "commit_id": commit}
	cases := map[string]any{
		"project.create":        json.RawMessage(create + desktopArtifactID() + `"}`),
		"project.list":          map[string]any{"require_write": true},
		"project.open":          map[string]any{"project_id": projectID, "revision_id": revision},
		"project.commit":        map[string]any{"project_id": projectID, "expected_revision_id": revision, "commit_id": commit, "changes": map[string]any{"set_metadata": map[string]any{"name": "Sample"}}},
		"project.commit_status": status,
		"project.use_asset":     map[string]any{"project_id": projectID, "expected_revision_id": revision, "commit_id": commit, "asset_id": desktopArtifactID(), "asset_version_id": desktopArtifactID(), "purpose": "character"},
		"project.delete":        lifecycle, "project.restore": lifecycle,
		"project.lifecycle_status": map[string]any{"project_id": projectID, "change_id": commit},
		"project.thumbnail":        map[string]any{"project_id": projectID, "revision_id": revision, "file_id": desktopArtifactID(), "edge": 320},
		"project.review_open":      map[string]any{"target_locator": locator},
		"project.review_append": map[string]any{"target_locator": locator, "expected_target_hash": strings.Repeat("a", 64), "commit_id": commit, "expected_record_id": nil, "action": "comment", "body": "Check", "expected_revision_id": revision,
			"scope": map[string]any{"kind": "full_target", "camera_ids": []string{}, "region_ids": []string{}, "evidence_ids": []string{}, "claims": []string{"full_set"}}},
		"project.review_status": status,
		"project.crew_task": map[string]any{"project_id": projectID, "task_id": task, "event_id": commit, "action": "dispatch",
			"assignment": map[string]any{"worker_id": desktopArtifactID(), "collector_id": desktopArtifactID(), "input_revision_id": revision, "kind": "crew", "brief": "Sample", "target_kind": "shot", "target_key": "shot1", "episode_key": "e1", "scene_key": "hall", "stage": "shooting", "specialists": []string{"camera", "lighting"}, "human_required": true, "inputs": []string{}, "execution_seconds": 60, "lease_sha256": strings.Repeat("a", 64)}},
		"project.crew_task_list":     map[string]any{"project_id": projectID, "include_production": true},
		"project.crew_task_opinions": map[string]any{"project_id": projectID, "task_id": task},
		"project.drama_rewrite":      json.RawMessage(req),
		"project.character_import": map[string]any{"project_id": projectID, "expected_revision_id": revision, "commit_id": commit,
			"source_project_id": desktopArtifactID(), "source_revision_id": desktopArtifactID(), "source_character_key": "lead", "source_file_ids": []string{desktopArtifactID()}},
	}
	// A source catalog can also contain the web and film operations. Check
	// every extra name and ensure none expands this desktop profile.
	for _, tool := range r.Tools {
		if _, pinned := cases[tool.Name]; pinned {
			continue
		}
		switch tool.Name {
		case "project.creation_space", "project.director_trace_list", "project.budget",
			"project.skill_guide", "project.production_read", "project.production_apply":
		default:
			t.Fatal("unreviewed project tool", tool.Name)
		}
		if _, ok := d.definitions[tool.Name]; ok {
			t.Fatal("unapproved desktop operation", tool.Name)
		}
	}
	character, _ := json.Marshal(cases["project.character_import"])
	if _, e := d.arguments("project.character_import", character); e == nil {
		t.Fatal("previous profile gained character import")
	}
	for _, names := range [][]string{characterNames, full} {
		_, digest, e := desktopNamedDefinitions(r, "project", names)
		if e != nil || hash == digest {
			t.Fatal("production directory not independently pinned", e)
		}
		p.Project.ToolsSHA256 = digest
		// Without a rewriter, Project registers exactly the character profile.
		// Verify every operation against that registration, including group
		// creation and external wait reporting, not just the larger catalog.
		profile := r
		profile.Tools, _, err = desktopNamedDefinitions(r, "project", names)
		if err != nil {
			t.Fatal(err)
		}
		g.services["project"] = profile
		d, err = NewDesktop(g, base.consumer, base.artifact, base.image, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, e = d.arguments("project.character_import", character); e == nil {
			t.Fatal("legacy profile acquired an import tool")
		}
		d.audio = &DesktopAudio{}
		if _, e = d.arguments("project.character_import", character); e != nil {
			t.Fatal("missing character import", e)
		}
		if _, e = d.arguments("project.drama_rewrite", req); (e == nil) != slices.Contains(names, "project.drama_rewrite") {
			t.Fatal("incorrect rewrite access")
		}
		if !slices.Contains(names, "project.drama_rewrite") {
			t.Run("offline", func(t *testing.T) {
				for _, name := range names {
					t.Run(name, func(t *testing.T) {
						payload, err := json.Marshal(cases[name])
						if err != nil {
							t.Fatal(err)
						}
						if _, err = d.arguments(name, payload); (err != nil) != (name == "project.thumbnail") {
							t.Fatal("disabled rewrite broke tool", err)
						}
					})
				}
				if _, err := d.arguments("project.list", []byte(`{"include_creation_groups":true}`)); err != nil {
					t.Fatal(err)
				}
				for _, kind := range []string{"run", "wait_external"} {
					sub := map[string]any{"kind": kind, "service_id": "video", "run_id": "task_sample"}
					if kind == "run" {
						sub["timeout_seconds"] = 600
					}
					payload, err := json.Marshal(map[string]any{"project_id": projectID, "task_id": task, "event_id": commit, "generation": desktopArtifactID(), "action": "submit", "lease_token": strings.Repeat("a", 64), "submission": sub})
					if err != nil {
						t.Fatal(err)
					}
					if _, err = d.arguments("project.crew_task", payload); err != nil {
						t.Fatal(kind, err)
					}
				}
				if _, _, err := desktopPinnedDefinitions(profile, "project", DesktopDomainPolicy{Version: r.Version, ToolsSHA256: hash}); err == nil {
					t.Fatal("accepted incompatible rewrite profile")
				}
			})
		}
		t.Logf("character project directory: %d tools, sha256 %s", len(names), digest)
	}
	for _, name := range full {
		t.Run(name, func(t *testing.T) {
			payload, e := json.Marshal(cases[name])
			if e != nil {
				t.Fatal(e)
			}
			args, e := d.arguments(name, payload)
			if name == "project.thumbnail" {
				if e == nil {
					t.Fatal("desktop exposed a web preview")
				}
				return
			}
			if e != nil {
				t.Fatal("production contract rejected sample", e)
			}
			args["subject_id"] = desktopArtifactID()
			forged, _ := json.Marshal(args)
			if _, e = d.arguments(name, forged); e == nil {
				t.Fatal("caller supplied identity")
			}
		})
	}
	if _, e := d.arguments("project.crew_task", []byte(`{"project_id":"`+projectID+`","task_id":"`+task+`","action":"revise"}`)); e == nil {
		t.Fatal("interactive action exposed to desktop")
	}
	t.Logf("production project directory: %d tools, sha256 %s", len(production), hash)
}

func extraProjectNames() []string {
	return []string{"project.create", "project.delete", "project.restore", "project.lifecycle_status", "project.review_open", "project.review_append", "project.review_status"}
}

func legacyProfileNames(scope string) []string {
	want := legacyDesktopPublicNames()
	if scope != desktopconnection.WorkBuddyImageScope {
		for _, name := range desktopVideoNames {
			if !strings.HasPrefix(name, "video.import") {
				want = append(want, name)
			}
		}
	}
	if scope == desktopconnection.WorkBuddyMediaScope {
		want = append(want,
			"speech.capabilities", "speech.list", "speech.result", "speech.status", "speech.voices")
		for _, name := range desktopMusicNames {
			if name != "asset.import" {
				want = append(want, name)
			}
		}
	}
	return want
}

func checkLegacyProfile(t *testing.T, tools []ToolDefinition, scope string, extras ...string) {
	t.Helper()
	want := legacyProfileNames(scope)
	if scope == desktopconnection.WorkBuddyMediaScope {
		want = append(want, extras...)
	}
	sort.Strings(want)
	got := make([]string, len(tools))
	for i, tool := range tools {
		got[i] = tool.Name
	}
	if !slices.Equal(got, want) {
		t.Fatalf("scope directory: got %v, want %v", got, want)
	}
}
