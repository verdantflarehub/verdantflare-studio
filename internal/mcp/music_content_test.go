package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestMusicOperatorMediaDirectory(t *testing.T) {
	type obj = map[string]any
	fixed := fixedMusicBindingFixture().InputSchema["properties"].(obj)["artifact_id"]
	for name, key := range map[string]string{
		"acestep.generate": "audio_asset_id", "uvr5.separate": "audio_asset_id",
		"rvc.convert": "audio_asset_ids", "yue2.generate": "voice_prefix_asset_id",
	} {
		domain, _, _ := strings.Cut(name, ".")
		budget := domain + ".budget"
		field := func(spec any) obj {
			if key == "audio_asset_ids" {
				spec = obj{"type": "array", "items": spec}
			}
			return obj{"properties": obj{key: spec, "score_asset_id": obj{"type": "string"}}}
		}
		legacy := field(obj{"type": "string"})
		for _, tc := range []struct {
			schema  obj
			visible bool
		}{
			{legacy, false}, {obj{"oneOf": []any{field(fixed), legacy}}, false}, {field(fixed), true},
		} {
			tool := ToolDefinition{Name: name, InputSchema: tc.schema}
			g := NewGatewayWithClient(nil)
			g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: "https://operator.invalid/mcp", Tools: []ToolDefinition{tool, {Name: budget}}}
			tools := g.ListTools()
			args := obj{"tool": name, "arguments": obj{}}
			if BudgetTargetVisible(tools, budget, args) != tc.visible || (len(SiteTools([]ToolDefinition{tool})) == 1) != tc.visible {
				t.Fatal(name, "directory mismatch")
			}
		}
	}
}

func fixedMusicBindingFixture() ToolDefinition {
	return ToolDefinition{Name: "music.audio.bind", Description: "Bind verified WAV", InputSchema: map[string]any{
		"type": "object", "properties": map[string]any{
			"artifact_id":     map[string]any{"type": "string", "pattern": `^vfa1_[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`},
			"filename":        map[string]any{"type": "string"},
			"project_id":      map[string]any{"type": "string"},
			"expected_sha256": map[string]any{"type": "string"},
			"source":          map[string]any{"type": "object", "additionalProperties": true},
		},
		"required": []any{"project_id", "filename", "expected_sha256", "source", "artifact_id"},
	}}
}

func musicBindArgs() map[string]any {
	return map[string]any{"project_id": desktopArtifactID(), "artifact_id": "vfa1_" + desktopArtifactID(),
		"filename": "take.wav", "expected_sha256": strings.Repeat("A", 64),
		"source": map[string]any{"kind": "project_file", "revision_id": desktopArtifactID()}}
}

func TestMusicBindingRequiresFixedCatalog(t *testing.T) {
	bind := fixedMusicBindingFixture()
	args := musicBindArgs()
	for _, fixed := range []bool{true, false} {
		if !fixed {
			bind.InputSchema["properties"].(map[string]any)["artifact_id"] = map[string]any{"type": "string"}
		}
		tools := []ToolDefinition{bind, budgetFixture("music")}
		for _, name := range []string{bind.Name, "music.budget"} {
			values := args
			if name == "music.budget" {
				values = map[string]any{"tool": bind.Name, "arguments": args}
			}
			_, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": values})
			if (err == nil) != fixed {
				t.Fatal(name, fixed, err)
			}
		}
		if (len(SiteTools(tools)) == 2) != fixed {
			t.Fatal("binding discovery", fixed)
		}
	}
}

func TestMusicBindingSourceBoundary(t *testing.T) {
	bind := fixedMusicBindingFixture()
	tools := []ToolDefinition{bind, budgetFixture("music")}
	g := NewGatewayWithClient(nil)
	g.services["music"] = ServiceRegistration{Domain: "music", Endpoint: "https://peer.invalid/mcp", Tools: tools}
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	for _, patch := range []map[string]any{
		{"expected_sha256": "bad"}, {"project_id": "bad"}, {"extra": "unknown"},
		{"source": nil}, {"source": map[string]any{"kind": "project_file", "file_id": "file"}},
		{"source": map[string]any{"kind": "project_file", "revision_id": "r", "task_id": "task"}},
		{"source": map[string]any{"kind": "speech_output", "task_id": "../task", "output_name": "take.wav"}},
		{"source": map[string]any{"kind": "speech_output", "task_id": "task", "output_name": "take.wav", "file_id": "file"}},
		{"source": map[string]any{"kind": "external", "revision_id": "r"}},
	} {
		args := musicBindArgs()
		for key, value := range patch {
			args[key] = value
		}
		for _, tool := range tools {
			values := args
			if tool.Name == "music.budget" {
				values = map[string]any{"tool": bind.Name, "arguments": args}
			}
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": tool.Name, "arguments": values}); err == nil {
				t.Fatal("dynamic", tool.Name, patch)
			}
			if _, status, _ := g.CallVerified(t.Context(), tool.Name, values, p, ""); status != 400 {
				t.Fatal("verified", tool.Name, patch, status)
			}
			if _, status, _ := g.call(t.Context(), tool.Name, values, nil); status != 400 {
				t.Fatal("proxy", tool.Name, patch, status)
			}
		}
	}
	for _, bad := range []string{"required", "source", "extra"} {
		tool := fixedMusicBindingFixture()
		fields := tool.InputSchema["properties"].(map[string]any)
		switch bad {
		case "required":
			delete(tool.InputSchema, "required")
		case "source":
			fields["source"].(map[string]any)["properties"] = map[string]any{"audio_url": map[string]any{"type": "string"}}
		case "extra":
			fields["upload_id"] = map[string]any{"type": "string"}
		}
		if fixedMusicDefinition(tool) {
			t.Fatal(bad)
		}
	}
}

func TestMusicBindingFilename(t *testing.T) {
	args := musicBindArgs()
	delete(args, "filename")
	quote := map[string]any{"tool": "music.audio.bind", "arguments": args}
	check := func(want bool) {
		t.Helper()
		if validMusicArguments("music.audio.bind", args) != want || validMusicArguments("music.budget", quote) != want {
			t.Fatal("binding and quote must apply the same filename policy")
		}
	}
	check(false)
	for _, bad := range []any{nil, 1, ".wav", "track.mp3", "../a.wav", `..\a.wav`, "c:a.wav", "https://example.invalid/a.wav", "data:audio/wav;base64,AA.wav", "a\x00.wav", strings.Repeat("音", 125) + ".wav"} {
		args["filename"] = bad
		check(false)
	}
	filename := strings.Repeat("音", 124) + ".WAV"
	args["filename"] = filename
	check(true)
	if args["filename"] != filename || validMusicArguments("music.generate", args) {
		t.Fatal("filename modified or accepted by unrelated tool")
	}
	args["source"] = map[string]any{"filename": filename}
	check(false)
	args["source"] = map[string]any{"kind": "speech_output", "task_id": "speech_1", "output_name": "voice.wav"}
	check(true)
	args["source"] = map[string]any{"kind": "speech_output", "task_id": "speech_1", "output_name": "../voice.wav"}
	check(false)
	args["source"] = map[string]any{"kind": "project_file", "revision_id": "rev_1", "file_id": "file_1"}
	check(true)
	quote["filename"] = filename
	if validMusicArguments("music.budget", quote) {
		t.Fatal("unexpected outer filename")
	}
}

func TestMusicGenerateKeepsLongCallAndCancellation(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(80 * time.Millisecond):
		}
		io.WriteString(w, `{"jsonrpc":"2.0","id":"test","result":{"content":[]}}`)
	}))
	defer upstream.Close()
	g := NewGatewayWithClient(nil)
	g.httpClient.Timeout = 20 * time.Millisecond
	g.services["music"] = ServiceRegistration{Endpoint: upstream.URL, Tools: []ToolDefinition{{Name: "music.generate"}, {Name: "music.redraw"}}}
	if _, status, err := g.call(t.Context(), "music.generate", nil, nil); err != nil || status != 200 {
		t.Fatalf("long generation: %d %v", status, err)
	}
	if _, status, err := g.call(t.Context(), "music.redraw", nil, nil); err == nil || status != 502 {
		t.Fatal("unrelated timeout was relaxed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := g.call(ctx, "music.generate", nil, nil); err == nil {
		t.Fatal("cancellation ignored")
	}
	if g.httpClient.Timeout != 20*time.Millisecond {
		t.Fatal("shared client modified")
	}
}

func TestMusicResultLinks(t *testing.T) {
	path := "/artifacts/art_" + strings.Repeat("a", 32) + "/content"
	text := `{"download_path":"` + path + `","size":9007199254740993}`
	raw, _ := json.Marshal(map[string]any{"structuredContent": json.RawMessage(text), "content": []any{map[string]any{"type": "text", "text": text}, map[string]any{"type": "resource_link", "uri": "https://studio.example" + path}}})
	out := musicResult(raw)
	if strings.Contains(string(out), path) || strings.Contains(string(out), "resource_link") || !strings.Contains(string(out), "9007199254740993") {
		t.Fatalf("links/integrity metadata: %s", out)
	}
	if string(musicResult(out)) != string(out) {
		t.Fatal("projection is not idempotent")
	}
}

func TestMusicContentTransfer(t *testing.T) {
	t.Setenv("STUDIO_MUSIC_TOKEN", "internal-music")
	t.Setenv("MUSIC_MCP_BEARER_TOKEN", "")
	t.Setenv("INTERNAL_SERVICE_TOKEN", "unrelated")
	path := "/artifacts/art_" + strings.Repeat("b", 32) + "/content"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.Header.Get("Authorization") != "Bearer internal-music" || r.Header.Get("Cookie") != "" {
			t.Error("incorrect route/credential")
		}
		if r.Header.Get("Range") == "bytes=1-4" {
			w.Header().Set("Content-Type", "audio/wav")
		} else {
			w.Header().Set("Content-Type", "text/plain")
		}
		http.ServeContent(w, r, "lyrics.lrc", time.Time{}, strings.NewReader("music-bytes"))
	}))
	defer upstream.Close()
	g := NewGatewayWithClient(nil)
	g.services["music"] = ServiceRegistration{Endpoint: upstream.URL + "/mcp", Tools: []ToolDefinition{{Name: "music.generate"}}}
	g.services["video"] = ServiceRegistration{Endpoint: "http://127.0.0.1:1/mcp", Tools: []ToolDefinition{{Name: "video.result"}}}
	for _, tc := range []struct {
		rangeHeader, want string
		status            int
	}{{"", "music-bytes", 200}, {"bytes=0-4", "music", 206}, {"bytes=999-", "", 416}} {
		r, status, err := g.MusicContent(t.Context(), musicContentPrefix+path, tc.rangeHeader, map[string]string{"Cookie": "private", "Authorization": "Bearer external"})
		if err != nil || status != tc.status {
			t.Fatalf("download: %d %v", status, err)
		}
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if status != 416 && string(body) != tc.want {
			t.Fatal("incorrect bytes")
		}
	}
	if r, status, err := g.MusicContent(t.Context(), musicContentPrefix+path, "bytes=1-4", nil); status != 404 || err == nil || r != nil {
		t.Fatal("legacy audio returned")
	}
	for _, bad := range []string{path, musicContentPrefix + path + "?url=http://other", musicContentPrefix + "/../" + path} {
		if _, status, _ := g.MusicContent(t.Context(), bad, "", nil); status != 400 {
			t.Fatal("invalid path accepted")
		}
	}
	t.Setenv("STUDIO_MUSIC_TOKEN", "")
	if _, status, _ := g.MusicContent(t.Context(), musicContentPrefix+path, "", nil); status != 503 {
		t.Fatal("credential fallback")
	}
	t.Setenv("STUDIO_MUSIC_TOKEN", "internal-music")
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, upstream.URL+path, 307) }))
	defer redirect.Close()
	svc := g.services["music"]
	svc.Endpoint = redirect.URL + "/mcp"
	g.services["music"] = svc
	if _, status, _ := g.MusicContent(t.Context(), musicContentPrefix+path, "", nil); status != 502 {
		t.Fatal("redirect accepted")
	}
}

func TestMusicMediaBoundaries(t *testing.T) {
	fixed := "vfa1_019b1234-4321-7123-8123-123456789abc"
	hits := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		io.WriteString(w, `{"jsonrpc":"2.0","id":"test","result":{"structuredContent":{"tasks":[{"artifact_id":"vfa1_019b1234-4321-7123-8123-123456789abc","items":[{"audio_wav_base64":"private","media_type":"text/plain"}]}]}}}`)
	}))
	defer upstream.Close()
	g := NewGatewayWithClient(nil)
	for _, name := range []string{"asset.import", "music.asset.import", "music.list", "music3.generate", "music.mix.master", "music.voice.prepare", "music.audio.bind"} {
		domain, _, _ := strings.Cut(name, ".")
		reg := g.services[domain]
		reg.Domain, reg.Endpoint = domain, upstream.URL
		reg.Tools = append(reg.Tools, ToolDefinition{Name: name})
		g.services[domain] = reg
	}
	tools := g.ListTools()
	for _, tool := range tools {
		if legacyMusicImport(tool.Name) {
			t.Fatal("retired import visible")
		}
	}
	for name, args := range map[string]map[string]any{
		"asset.import": {}, "music.asset.import": {},
		"music3.generate":     {"return_wav_base64": true},
		"music.mix.master":    {"instrumental_asset_id": "art_old"},
		"music.voice.prepare": {"audio_asset_ids": []any{fixed, "art_old"}},
		"music.audio.bind":    {"artifact_id": "art_old"},
		"music.list":          {"params": []any{map[string]any{"source_url": "private"}}},
	} {
		if _, _, err := g.call(t.Context(), name, args, nil); err == nil {
			t.Fatal(name)
		}
		if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args}); err == nil {
			t.Fatal("dynamic", name)
		}
	}
	if hits != 0 {
		t.Fatal("rejected calls reached upstream")
	}
	if !validMusicArguments("music.mix.master", map[string]any{"instrumental_asset_id": fixed}) {
		t.Fatal("fixed ID rejected")
	}
	result, status, err := g.call(t.Context(), "music.list", nil, nil)
	raw, _ := json.Marshal(result)
	if err != nil || status != 200 || hits != 1 || strings.Contains(string(raw), "private") || !strings.Contains(string(raw), fixed) {
		t.Fatalf("list projection %d %v %s", status, err, raw)
	}
}
