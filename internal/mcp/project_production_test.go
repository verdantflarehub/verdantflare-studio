package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestProductionGateway(t *testing.T) {
	const read, apply = "project.production_read", "project.production_apply"
	const fixed = "vfa1_" + shotAttempt
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	g := NewGatewayWithClient(nil)
	tools := []ToolDefinition{}
	for _, name := range []string{read, apply, "project.budget"} {
		tools = append(tools, ToolDefinition{Name: name, InputSchema: map[string]any{"type": "object"}})
	}
	var calls atomic.Int32
	var response atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": response.Load()})
	}))
	defer server.Close()
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: server.URL, Tools: tools}
	args := map[string]any{"project_id": shotProject}
	headers := map[string]string{"X-Project-Id": shotProject, "X-Request-Id": p.RequestID}
	ref := map[string]any{"store_id": shotProject, "artifact_id": shotProject, "version_id": shotAttempt}
	cut := map[string]any{"edit_id": shotAttempt, "file_id": shotProject, "timeline_file_id": shotProject, "content_ref": ref}
	prod := map[string]any{"phase": "cut", "cut": cut, "takes": []any{map[string]any{"content_ref": ref, "take_key": "S01"}}}
	data := map[string]any{"project_id": shotProject, "revision": shotAttempt, "production": prod}
	cut["internal_note"] = "PRIVATE"
	prod["opaque"] = map[string]any{"media": "PRIVATE"}
	set := func(data map[string]any) {
		b, err := json.Marshal(map[string]any{"structuredContent": data, "content": []any{map[string]any{"type": "text", "text": "PRIVATE"}}, "isError": false})
		if err != nil {
			t.Fatal(err)
		}
		response.Store(json.RawMessage(b))
	}
	for _, legacy := range []bool{true, false} {
		if !legacy {
			delete(cut, "content_ref")
			cut["artifact_id"] = fixed
		}
		set(data)
		out, status, err := g.CallVerified(t.Context(), read, args, p, shotProject)
		if err != nil || status != 200 {
			t.Fatal(status, err)
		}
		linked := AddShotLink("https://studio.example.org/mcp", read, args, out)
		raw, _ := json.Marshal(linked)
		s := string(raw)
		if strings.Contains(s, "PRIVATE") || strings.Contains(s, "content_ref") || strings.Count(s, fixed) != 4 || strings.Count(s, "tab=delivery") != 2 {
			t.Fatal("incorrect delivery reply", s)
		}
	}
	cut["content_ref"] = ref
	for _, bad := range []string{"conflict", "partial", "scope"} {
		switch bad {
		case "conflict":
			cut["artifact_id"] = "vfa1_" + shotProject
		case "partial":
			delete(cut, "artifact_id")
			delete(ref, "store_id")
		case "scope":
			ref["store_id"] = shotProject
			data["project_id"] = shotAttempt
		}
		set(data)
		if _, status, _ := g.CallVerified(t.Context(), read, args, p, shotProject); status != 502 {
			t.Fatal(bad, status)
		}
	}
	frame := map[string]any{"artifact_id": fixed, "image_task_id": "imgtask-1", "sha256": strings.Repeat("a", 64)}
	draft := map[string]any{"project_id": shotProject, "action": "draft", "shot": map[string]any{"frame": frame}}
	set(map[string]any{"project_id": shotProject, "revision": shotAttempt, "production": map[string]any{"shot": draft["shot"]}})
	out, status, err := g.CallVerified(t.Context(), apply, draft, p, shotProject)
	raw, _ := json.Marshal(out)
	if status != 200 || err != nil || strings.Count(string(raw), fixed) != 2 {
		t.Fatal("single frame", status, err)
	}
	before := calls.Load()
	for _, key := range []string{"content_ref", "import_id", "image_base64", "chunk_index", "url"} {
		frame[key] = "PRIVATE"
		for name, a := range map[string]map[string]any{apply: draft, "project.budget": {"tool": apply, "arguments": draft}} {
			if _, status, _ := g.CallVerified(t.Context(), name, a, p, shotProject); status != 400 {
				t.Fatal(name, key, status)
			}
			if _, status, _ := g.call(t.Context(), name, a, headers); status != 400 {
				t.Fatal(name, key, status)
			}
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": a}); err != ErrInvalidMediaArguments {
				t.Fatal(name, key, err)
			}
		}
		delete(frame, key)
	}
	for _, item := range []any{nil, map[string]any{}, map[string]any{"artifact_id": nil}, map[string]any{"artifact_id": "art_old"}} {
		for _, args := range []map[string]any{
			{"action": "draft", "project_id": shotProject, "shot": map[string]any{"frame": item}},
			{"action": "cut", "project_id": shotProject, "drama_clips": []any{frame, item}},
		} {
			if _, status, _ := g.CallVerified(t.Context(), apply, args, p, shotProject); status != 400 {
				t.Fatal("verified", status)
			}
			if _, status, _ := g.call(t.Context(), apply, args, headers); status != 400 {
				t.Fatal("proxy", status)
			}
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": apply, "arguments": args}); err != ErrInvalidMediaArguments {
				t.Fatal("dynamic", err)
			}
		}
	}
	if !validProductionArguments(apply, map[string]any{"action": "cut", "clips": []any{}}) {
		t.Fatal("take-based edit should not require media IDs")
	}
	if calls.Load() != before {
		t.Fatal("invalid requests reached Project")
	}
}

func TestProductionRehearsalAndErrors(t *testing.T) {
	args := map[string]any{"action": "rehearse", "project_id": shotProject}
	for _, pair := range [][2]string{
		{`{"structuredContent":{"phase":"rehearsal","rehearsal_receipt":"receipt","shot":{"beats":[{"action":"move"}]},"used":[{"role":"editor","source":"guide"}],"prompt_preview":"demo-value","private":"PRIVATE"}}`, "demo-value"},
		{`{"isError":true,"structuredContent":{"code":"REVISION_CONFLICT","message":"PRIVATE","details":{"current_revision_id":"` + shotAttempt + `","debug":"PRIVATE"}}}`, shotAttempt},
	} {
		result, ok := businessMediaReply(json.RawMessage(pair[0]), "project.production_apply", args)
		b, _ := json.Marshal(result)
		if !ok || strings.Contains(string(b), "PRIVATE") || strings.Count(string(b), pair[1]) != 2 {
			t.Fatal("invalid rehearsal or error projection", string(b))
		}
	}
}

// Production replies go through the gateway projection before Studio adds a
// delivery link. Testing the link against the unfiltered Project reply misses
// a dropped discriminator. Short drama returns both lists in the saved cut.
func TestCutReceiptThroughGateway(t *testing.T) {
	const read, apply = "project.production_read", "project.production_apply"
	const base = "https://studio.example.org"
	var drama, clips []any
	for i, frames := range []int{192, 144, 216, 168, 96, 192} {
		drama = append(drama, map[string]any{
			"episode_key": "E01", "scene_key": "E01-S01", "shot_key": fmt.Sprintf("E01-%02d", i+1),
			"artifact_id": "vfa1_" + desktopArtifactID(), "source_in_frame": 12, "source_out_frame": 12 + frames,
		})
		clips = append(clips, map[string]any{"take_key": desktopArtifactID(), "source_in_frame": 12, "source_out_frame": 12 + frames})
	}
	review := map[string]any{"method_id": "m", "role": "director-drama", "source": "guide", "title": "揭示", "sha256": strings.Repeat("a", 64), "field": "clips", "reason": "收势后再切"}
	cut := map[string]any{
		"edit_id": shotAttempt, "timeline_file_id": desktopArtifactID(), "file_id": desktopArtifactID(), "artifact_id": "vfa1_" + desktopArtifactID(),
		"clips": clips, "target_frames": 1008, "director_review": review, "decision": map[string]any{"role": "crew-editing", "field": "clips", "reason": "保留落点"},
	}
	args := map[string]any{"project_id": shotProject}
	reply := func(t *testing.T, name string) (map[string]any, bool) {
		t.Helper()
		data := map[string]any{"project_id": shotProject, "revision": shotAttempt, "production": map[string]any{"phase": "cut", "cut": cut}}
		raw, err := json.Marshal(map[string]any{"structuredContent": data, "content": []any{map[string]any{"type": "text", "text": "PRIVATE"}}})
		if err != nil {
			t.Fatal(err)
		}
		if name == apply {
			return businessMediaReply(raw, name, map[string]any{"project_id": shotProject, "action": "cut"})
		}
		return businessMediaReply(raw, name, args)
	}
	for _, kind := range []string{"drama", "creative"} {
		if kind == "drama" {
			cut["drama_clips"] = drama
		} else {
			delete(cut, "drama_clips")
			review["role"] = "director-film"
		}
		expected, err := json.Marshal(cut)
		if err != nil {
			t.Fatal(err)
		}
		review["ref"] = "PRIVATE"
		drama[0].(map[string]any)["content_ref"] = map[string]any{"store_id": "PRIVATE"}
		for _, name := range []string{read, apply} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				out, ok := reply(t, name)
				if !ok {
					t.Fatal("gateway rejected cut")
				}
				linked := AddShotLink(base+"/mcp", name, args, out)
				b, err := json.Marshal(linked)
				var envelope struct {
					Structured json.RawMessage `json:"structuredContent"`
					Content    []struct{ Text string }
				}
				if err != nil || strings.Contains(string(b), "PRIVATE") || json.Unmarshal(b, &envelope) != nil || len(envelope.Content) != 1 {
					t.Fatal("invalid or private receipt")
				}
				want := ""
				if name == read {
					want = base + "/#/apps/project/projects?project=" + shotProject + "&tab=delivery&category=creative_video&variant=" + shotAttempt + "&package=" + shotAttempt
					if kind == "drama" {
						want = base + "/#/apps/project/ai_short_drama/" + shotProject + "/delivery/" + shotAttempt
					}
				}
				for _, body := range []json.RawMessage{envelope.Structured, json.RawMessage(envelope.Content[0].Text)} {
					var got struct {
						Production struct{ Cut json.RawMessage }
						Link       string `json:"playback_url"`
					}
					if json.Unmarshal(body, &got) != nil || got.Link != want || string(got.Production.Cut) != string(expected) {
						t.Fatalf("link=%q want=%q cut preserved=%t", got.Link, want, string(got.Production.Cut) == string(expected))
					}
				}
			})
		}
		delete(review, "ref")
		delete(drama[0].(map[string]any), "content_ref")
	}
	for label, bad := range map[string]any{
		"null": nil, "not list": "clips", "one clip": drama[:1],
		"too many":        append(append(drama, drama...), drama[0]),
		"empty item":      []any{drama[0], nil},
		"bare version":    []any{drama[0], map[string]any{"artifact_id": shotProject}},
		"missing version": []any{drama[0], map[string]any{}},
	} {
		cut["drama_clips"] = bad
		if _, ok := reply(t, read); ok {
			t.Error("invalid drama clips accepted", label)
		}
	}
	cut["drama_clips"] = drama
	review["reason"] = map[string]any{"private": "PRIVATE"}
	if _, ok := reply(t, read); ok {
		t.Fatal("untyped nested review accepted")
	}
	review["reason"] = "收势后再切"
	delete(cut, "artifact_id")
	out, ok := reply(t, read)
	if !ok {
		t.Fatal("incomplete cut should remain readable")
	}
	linked := AddShotLink(base+"/mcp", read, args, out)
	if data := linked.(map[string]any)["structuredContent"].(map[string]any); data["playback_url"] != nil {
		t.Fatal("linked unfinished cut using a source version")
	}
}
