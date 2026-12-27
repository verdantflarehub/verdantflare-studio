package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

var worldMediaCases = []string{"world.reconstruct", "worldmirror.reconstruct", "world3dgs.reconstruct", "worldcapture.reconstruct", "worlddlss5.enhance"}

func worldMediaTestEnv(t *testing.T) {
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
}

func TestMusic3LegacyRegistration(t *testing.T) {
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	args := map[string]any{"project_id": desktopArtifactID(), "instructions": "test", "lyrics": "test"}
	const name = "music3.generate"
	const quote = "music3.budget"
	old := map[string]any{"properties": map[string]any{"return_wav_base64": map[string]any{"type": "boolean"}}}
	for _, tc := range []struct {
		schema map[string]any
		safe   bool
	}{
		{old, false},
		{map[string]any{"oneOf": []any{old}}, false},
		{map[string]any{"properties": map[string]any{"lyrics": map[string]any{"type": "string"}}}, true},
	} {
		tools := []ToolDefinition{{Name: name, InputSchema: tc.schema}, budgetFixture("music3")}
		g.services["music3"] = ServiceRegistration{Domain: "music3", Endpoint: peer.URL, Tools: tools}
		if (len(g.ListTools()) == 2) != tc.safe || (len(SiteTools(g.ListTools())) == 2) != tc.safe {
			t.Fatal("route discovery", tc.safe)
		}
		found, err := Discover(tools, map[string]any{"name": name})
		if err != nil || (found.(map[string]any)["structuredContent"].(map[string]any)["total"] == 1) != tc.safe {
			t.Fatal("dynamic discovery", tc.safe, err)
		}
		for _, op := range []string{name, quote} {
			values := args
			if op == quote {
				values = map[string]any{"tool": name, "arguments": args}
			}
			_, _, _, err := UnwrapInvocation(tools, map[string]any{"name": op, "arguments": values})
			if (err == nil) != tc.safe {
				t.Fatal("dynamic invocation", op, tc.safe, err)
			}
			if !tc.safe {
				if _, status, _ := g.CallVerified(t.Context(), op, values, p, ""); status != 404 {
					t.Fatal("old definition", op, status)
				}
			}
		}
	}
	if hits.Load() != 0 {
		t.Fatal("legacy operator contacted")
	}
}

func TestResultReadFields(t *testing.T) {
	for _, name := range strings.Fields("image.result music.result h3motion.result world.job_result") {
		key := "task_id"
		if name == "world.job_result" {
			key = "job_id"
		}
		for _, field := range []string{"return_file", "includeFile", "return-media", "include_media"} {
			props := map[string]any{field: map[string]any{"type": "boolean"}}
			if fixedBusinessDefinition(ToolDefinition{Name: name, InputSchema: map[string]any{"properties": props}}) {
				t.Error("advertised file selector", name, field)
			}
		}
		tools := []ToolDefinition{{Name: name}}
		for _, args := range []map[string]any{
			{key: "one", "options": map[string]any{"extra": true}},
			{key: map[string]any{"value": "one"}}, {key: "one", "extra": true},
		} {
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args}); err != ErrInvalidMediaArguments {
				t.Error("invalid result arguments", name, err)
			}
		}
	}
	args := map[string]any{"task_id": "one", "output_index": 0, "turn": json.Number("1"), "original": true}
	if !validImageArguments("image.result", args) {
		t.Fatal("lost original version selection")
	}
	args["scope"] = "personal"
	if !validImageArguments("image.result", args) {
		t.Fatal("lost personal scope")
	}
	args["project_id"] = desktopArtifactID()
	if validImageArguments("image.result", args) {
		t.Fatal("mixed scope")
	}
	delete(args, "scope")
	if !validImageArguments("image.result", args) {
		t.Fatal("lost project scope")
	}
	for k, v := range map[string]any{"turn": 0, "output_index": -1, "execution_proof_only": "false"} {
		if validImageArguments("image.result", map[string]any{"task_id": "one", k: v}) {
			t.Error("invalid selector", k)
		}
	}
}

func TestBusinessMediaRequiredOnly(t *testing.T) {
	for _, name := range strings.Fields("image.create video.generate videoh3.generate music.generate") {
		for _, required := range []any{[]any{"prompt", "inputStream"}, []string{"chunk_data"}} {
			schema := map[string]any{"allOf": []any{map[string]any{"required": required}}}
			if fixedBusinessDefinition(ToolDefinition{Name: name, InputSchema: schema}) {
				t.Errorf("%s advertised %v", name, required)
			}
		}
	}
	for _, name := range strings.Fields("video.preflight h3motion.transfer") {
		if fixedVisualDefinition(ToolDefinition{Name: name, InputSchema: map[string]any{"required": []any{"fixedInputs"}}}) {
			t.Errorf("%s advertised private binding", name)
		}
	}
	if !fixedVisualDefinition(ToolDefinition{Name: "image.result", InputSchema: map[string]any{"required": []string{"original"}}}) {
		t.Error("lost root version selector")
	}
	choice := map[string]any{"oneOf": []any{map[string]any{"required": []any{"import_id"}}}}
	revoke := ToolDefinition{Name: "image.import_delete", InputSchema: choice}
	if !fixedVisualDefinition(revoke) {
		t.Error("lost legacy revocation")
	}
	revoke.InputSchema = map[string]any{"properties": map[string]any{"options": choice}}
	if fixedVisualDefinition(revoke) {
		t.Error("nested revocation identifier")
	}
}

func TestBusinessMediaEncodedInputs(t *testing.T) {
	for _, name := range strings.Fields("speech.status indextts2.synthesize cosyvoice3.budget tryon.list photocraft.operation.get worldmirror.reconstruct image.create video.generate music.generate") {
		for _, spec := range []map[string]any{
			{"contentEncoding": "base64"},
			{"format": "binary"},
			{"format": "byte"},
			{"required": []any{"inputStream"}},
		} {
			schema := map[string]any{"allOf": []any{map[string]any{"properties": map[string]any{
				"options": map[string]any{"type": "array", "items": spec},
			}}}}
			if fixedBusinessDefinition(ToolDefinition{Name: name, InputSchema: schema}) {
				t.Errorf("%s admitted %v", name, spec)
			}
		}
	}
}

func TestSpeechSharedSchemaReferences(t *testing.T) {
	defs := map[string]any{
		"legacy": map[string]any{"properties": map[string]any{"audio_bytes": map[string]any{}}},
		"id":     map[string]any{"type": "string"},
	}
	ref := map[string]any{"$ref": "#/$defs/id"}
	tool := ToolDefinition{Name: "speech.status", InputSchema: map[string]any{
		"$defs": defs, "properties": map[string]any{"task_id": ref},
	}}
	if !fixedSpeechDefinition(tool) {
		t.Fatal("unused legacy definition disabled status")
	}
	for _, target := range []string{"#/$defs/legacy", "#/$defs/missing", "https://example.invalid/schema"} {
		defs["id"] = map[string]any{"oneOf": []any{map[string]any{"$ref": target}}}
		if fixedSpeechDefinition(tool) {
			t.Errorf("accepted indirect reference %q", target)
		}
	}
}

func TestBusinessMediaTransportSchema(t *testing.T) {
	for _, name := range []string{"image.create", "video.generate", "videoh3.generate", "music.generate"} {
		for _, key := range []string{"audioBytes", "output_stream", "inputStream", "chunkData", "content_base64", "url", "blob"} {
			props := map[string]any{key: map[string]any{"type": "string"}}
			schema := map[string]any{"oneOf": []any{map[string]any{"properties": props}}}
			tool := ToolDefinition{Name: name, InputSchema: schema}
			tools := []ToolDefinition{tool}
			if fixedBusinessDefinition(tool) || len(SiteTools(tools)) != 0 {
				t.Fatal("unsafe tool advertised", name, key)
			}
			if _, _, _, err := UnwrapInvocation([]ToolDefinition{tool}, map[string]any{"name": name, "arguments": map[string]any{}}); err == nil {
				t.Fatal("unsafe tool callable", name, key)
			}
		}
	}
}

func TestBusinessInlineMedia(t *testing.T) {
	for _, uri := range []string{"data:audio/wav,%41", "DATA:Image/png; charset=utf-8,%41", "data:video/mp4,%41", "data:application/octet-stream,%41", "data:;base64,QQ=="} {
		for domain, field := range map[string]string{"music": "lyrics", "video": "prompt", "image": "title"} {
			if validBusinessValue("example "+uri, domain, field) || !imageTransport.MatchString(uri) {
				t.Fatal(domain, field, uri)
			}
		}
	}
	if !validBusinessValue("visit https://example.invalid", "video", "prompt") {
		t.Fatal("ordinary prompt")
	}
}

func TestBusinessMediaAdmission(t *testing.T) {
	worldMediaTestEnv(t)
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": r.Header.Get("X-Request-Id"), "result": map[string]any{"structuredContent": map[string]string{"status": "running"}}})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid := desktopArtifactID()
	register := func(tool ToolDefinition) {
		domain, _, _ := strings.Cut(tool.Name, ".")
		reg := g.services[domain]
		reg.Domain, reg.Endpoint = domain, peer.URL
		for _, old := range reg.Tools {
			if old.Name == tool.Name {
				return
			}
		}
		reg.Tools = append(reg.Tools, tool)
		g.services[domain] = reg
	}
	for _, tool := range fixedImageRegistration(t).Tools {
		register(tool)
	}
	for _, name := range append(append([]string{}, desktopVideoNames...), desktopMusicNames...) {
		if public, ok := musicRenames[name]; ok {
			name = public
		}
		if !legacyMusicImport(name) && !legacyVideoImport(name) {
			register(ToolDefinition{Name: name})
		}
	}
	register(fixedMusicBindingFixture())
	for _, name := range strings.Fields("image.budget image.generate imagemoss.generate imagesr.upscale facefusion.swap video.budget video.motion_transfer video.lipsync videoh3.generate videoh3.depth videoh3.interpolate videoh3.regenerate2k h3motion.transfer h3charswap.swap videolipsync.sync music.budget music3.generate acestep.generate yue2.generate uvr5.separate rvc.convert") {
		register(ToolDefinition{Name: name})
	}
	for _, name := range strings.Fields("indextts2.synthesize cosyvoice3.synthesize indextts2.budget cosyvoice3.budget") {
		register(ToolDefinition{Name: name})
	}
	for _, target := range worldMediaCases {
		domain, _, _ := strings.Cut(target, ".")
		register(ToolDefinition{Name: target})
		register(ToolDefinition{Name: domain + ".budget"})
	}
	tools := g.ListTools()
	if len(tools) < 90 {
		t.Fatal("incomplete directory", len(tools))
	}
	fields := []string{"content_base64", "source_url", "data_b64", "audio_wav_base64", "chunk_index", "bytes", "file_path", "content_ref", "return_wav_base64", "original", "upload_id", "dataUrl", "artifact_ids"}
	fields = append(fields, "input_stream", "outputStream", "audioBytes", "video-bytes", "imageB64", "raw_b64", "chunkData", "chunk-data", "uploadChunk", "fileStream", "blob")
	var verified, proxy, dynamic int
	for _, tool := range tools {
		name := tool.Name
		for _, field := range fields {
			var bad any = "private"
			if field == "artifact_ids" {
				bad = []any{"vfa1_" + desktopArtifactID(), "art_old"}
			}
			args := map[string]any{"project_id": pid, "params": []any{map[string]any{field: bad}}}
			if strings.HasSuffix(name, ".budget") {
				target := strings.TrimSuffix(name, ".budget") + ".generate"
				if strings.HasPrefix(name, "world") {
					target = strings.TrimSuffix(name, ".budget") + ".reconstruct"
					if name == "worlddlss5.budget" {
						target = "worlddlss5.enhance"
					}
				}
				if name == "indextts2.budget" || name == "cosyvoice3.budget" {
					target = strings.TrimSuffix(name, ".budget") + ".synthesize"
				}
				args = map[string]any{"tool": target, "arguments": args}
			}
			if _, status, _ := g.CallVerified(t.Context(), name, args, p, pid); status != 400 {
				verified++
			}
			if _, status, _ := g.call(t.Context(), name, args, nil); status != 400 {
				proxy++
			}
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args}); err == nil {
				dynamic++
			}
		}
	}
	t.Logf("tools=%d cases per path=%d verified not 400=%d proxy not 400=%d dynamic accepted=%d upstream=%d", len(tools), len(fields)*len(tools), verified, proxy, dynamic, hits.Load())
	if verified+proxy+dynamic != 0 || hits.Load() != 0 {
		t.Fatal("media admission mismatch")
	}
}

func TestWorldMediaAdmission(t *testing.T) {
	for _, name := range worldMediaCases {
		domain, _, _ := strings.Cut(name, ".")
		args := map[string]any{"project_id": desktopArtifactID(), "prior_revision_id": desktopArtifactID(), "input_file_ids": []string{"file-1", desktopArtifactID()}, "route": "route_a", "idempotency_key": "one"}
		for _, tool := range []string{name, domain + ".budget"} {
			outer := args
			if tool != name {
				outer = map[string]any{"tool": name, "arguments": args}
			}
			if !validWorldMediaArguments(tool, outer) {
				t.Fatal("valid project selector", tool)
			}
			tools := []ToolDefinition{{Name: tool}}
			if tool != name {
				tools = append(tools, ToolDefinition{Name: name})
			}
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": tool, "arguments": outer}); (err == nil) == (domain == "worldcapture") {
				t.Errorf("valid %s: %v", tool, err)
			}
		}
		for _, invalid := range []any{[]string{"file-1", "art_old"}, []string{"https://invalid"}, []string{"../private"}, []string{"data:image/png;base64,QQ=="}, []map[string]string{{"content_ref": "private"}}, []byte("private")} {
			args["input_file_ids"] = invalid
			g := NewGatewayWithClient(nil)
			if _, status, _ := g.call(t.Context(), name, args, nil); status != 400 {
				t.Errorf("%s file selector: %d", name, status)
			}
		}
	}
}

func TestWorldMediaDirectoryAndReceipts(t *testing.T) {
	for _, name := range worldMediaCases {
		domain, _, _ := strings.Cut(name, ".")
		g := NewGatewayWithClient(nil)
		props := map[string]any{"input_file_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}
		tool := ToolDefinition{Name: name, InputSchema: map[string]any{"properties": props}}
		g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: "http://world.invalid/mcp", Tools: []ToolDefinition{tool}}
		if len(g.ListTools()) != 1 {
			t.Fatal("missing definition", name)
		}
		props["content_base64"] = map[string]any{"type": "string"}
		if len(g.ListTools()) != 0 || len(SiteTools([]ToolDefinition{tool})) != 0 {
			t.Fatal("legacy definition visible", name)
		}
		delete(props, "content_base64")
		props["input_file_ids"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		if fixedWorldDefinition(tool) {
			t.Fatal("object file selectors", name)
		}
		job, ok := businessMediaResult([]byte(`{"job_id":"one","state":"queued","content_ref":{"version_id":"private"}}`), name)
		if !ok || job["job_id"] != "one" || job["state"] != "queued" || len(job) != 2 {
			t.Fatal(job)
		}
		quote, ok := businessMediaResult([]byte(`{"basis":{"input_count":3,"frame_count":null,"source_url":"private"},"points":null}`), domain+".budget")
		raw, _ := json.Marshal(quote)
		if !ok || string(raw) != `{"basis":{"frame_count":null,"input_count":3},"points":null}` {
			t.Fatal(string(raw))
		}
	}
	manifest := map[string]any{"mode": "commit", "manifest": map[string]any{"files": []any{map[string]any{"path": "images/frame.png", "content_ref": map[string]any{"store_id": desktopArtifactID(), "artifact_id": desktopArtifactID(), "version_id": desktopArtifactID()}}}}}
	if !validWorldMediaArguments("world.draft", manifest) || !validWorldMediaArguments("world.budget", map[string]any{"tool": "world.draft", "arguments": manifest}) {
		t.Fatal("draft manifest changed")
	}
}

func TestVideoPreflightProjectScope(t *testing.T) {
	const name = "video.preflight"
	var args map[string]any
	if err := json.Unmarshal([]byte(singleFrameInput), &args); err != nil {
		t.Fatal(err)
	}
	pid := args["project_id"].(string)
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Project-Id") != pid {
			t.Error("preflight did not use the supplied project")
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"structuredContent": map[string]any{"status": "ready"}}})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	tools := []ToolDefinition{{Name: name, InputSchema: map[string]any{"type": "object", "required": []any{"project_id"}}}}
	g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: peer.URL, Tools: tools}
	check := func(header string, want int, dynamic bool) {
		t.Helper()
		_, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args})
		_, direct, _ := g.CallVerified(t.Context(), name, args, p, header)
		_, proxy, _ := g.call(t.Context(), name, args, map[string]string{"X-Project-Id": header, "X-Request-Id": p.RequestID})
		if (err == nil) != dynamic || direct != want || proxy != want {
			t.Fatalf("dynamic=%v direct=%d proxy=%d", err, direct, proxy)
		}
	}
	check(pid, 200, true)
	refs := args["references"].(map[string]any)
	first := refs["images"].([]any)[0]
	last := map[string]any{"purpose": "last_frame", "artifact_id": "vfa1_" + desktopArtifactID()}
	for _, images := range [][]any{
		{map[string]any{"purpose": "first_frame"}},
		{first, map[string]any{"purpose": "last_frame"}},
		{first, map[string]any{"purpose": "last_frame", "artifact_id": nil}},
		{last}, {first, first}, {first, last, last},
	} {
		refs["images"] = images
		check(pid, 400, false)
		for _, tool := range []string{"video.create", "video.generate"} {
			if validVideoArguments(tool, args) || validVideoArguments("video.budget", map[string]any{"tool": tool, "arguments": args}) {
				t.Fatal("invalid explicit frame accepted", tool)
			}
		}
	}
	if hits.Load() != 2 {
		t.Fatal("invalid frames reached upstream")
	}
	refs["images"] = []any{last, first}
	check(pid, 200, true)
	refs["images"] = []any{first}
	check(desktopArtifactID(), 400, true)
	for _, bad := range []any{nil, "", "legacy", 1} {
		args["project_id"] = bad
		check(pid, 400, false)
	}
	delete(args, "project_id")
	check(pid, 400, false)
	check("", 400, false)
	args["project_id"] = pid
	_, status, _ := g.CallVerified(t.Context(), name, args, p, "")
	if status != 200 || hits.Load() != 5 {
		t.Fatalf("single frame status=%d upstream=%d", status, hits.Load())
	}
}

func TestVideoPrivateBindingReply(t *testing.T) {
	if _, ok := businessMediaResult([]byte(`{"structuredContent":{"items":["data:image/png; base64,AA=="]}}`), "video.preflight"); ok {
		t.Fatal("inline media in result array")
	}
	fixed := "vfa1_" + desktopArtifactID()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := map[string]string{"source_artifact_id": fixed}
		fields["prompt"] = "data:image/png; base64,private"
		fields["sourceArtifactId"] = "art_private"
		fields["fixedInputs"] = "private"
		fields["upload-id"] = "private"
		fields["blob"] = "private"
		for _, key := range strings.Fields("FIXED_SOURCE_ID fixed_audio_id fixed_motion_inputs fixed_swap_inputs fixed_inputs station_inputs input_sha256") {
			fields[key] = "private"
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": r.Header.Get("X-Request-Id"), "result": map[string]any{
			"structuredContent": map[string]any{"items": []any{fields}},
			"content":           []any{map[string]string{"type": "text", "text": "private"}},
		}})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: peer.URL, Tools: []ToolDefinition{{Name: "video.preflight"}}}
	var args map[string]any
	if err := json.Unmarshal([]byte(singleFrameInput), &args); err != nil {
		t.Fatal(err)
	}
	reply, status, err := g.call(t.Context(), "video.preflight", args, nil)
	raw, marshalErr := json.Marshal(reply)
	if err != nil || status != 200 || marshalErr != nil || strings.Contains(string(raw), "private") || strings.Count(string(raw), fixed) != 2 {
		t.Fatalf("reply %s status %d err %v", raw, status, err)
	}
}

func TestVideoPrivateBindingDiscovery(t *testing.T) {
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer peer.Close()
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	snapshot := desktopSnapshotFixture()
	snapshot.AccessSources = []snapshotAccessSource{{Kind: "personal", Role: "owner"}}
	pid := snapshot.ProjectID
	projects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", p.RequestID)
		json.NewEncoder(w).Encode(snapshot)
	}))
	defer projects.Close()
	worldMediaTestEnv(t)
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", projects.URL)
	for _, name := range strings.Fields("video.preflight videoh3.generate h3motion.transfer h3charswap.swap videolipsync.sync") {
		domain, _, _ := strings.Cut(name, ".")
		g := NewGatewayWithClient(nil)
		for _, key := range strings.Fields("source_artifact_id fixed_source_id fixedAudioId fixed-motion-inputs fixed_swap_inputs fixedInputs station_inputs inputSHA256") {
			schema := map[string]any{"oneOf": []any{map[string]any{"properties": map[string]any{key: map[string]any{"type": "string"}}}}}
			tools := []ToolDefinition{{Name: name, InputSchema: schema}}
			g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: peer.URL, Tools: tools}
			safe := key == "source_artifact_id"
			found, err := Discover(tools, map[string]any{"name": name})
			if err != nil || (found.(map[string]any)["structuredContent"].(map[string]any)["total"] == 1) != safe ||
				(len(g.ListTools()) == 1) != safe || (len(SiteTools(tools)) == 1) != safe {
				t.Fatalf("discovery %s %s", name, key)
			}
			if safe {
				continue
			}
			args := map[string]any{"project_id": pid}
			_, direct, _ := g.CallVerified(t.Context(), name, args, p, pid)
			_, proxy, _ := g.call(t.Context(), name, args, nil)
			_, _, _, err = UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args})
			if direct != 404 || proxy != 404 || err == nil || hits.Load() != 0 {
				t.Fatalf("%s %s direct=%d proxy=%d dynamic=%v upstream=%d", name, key, direct, proxy, err, hits.Load())
			}
		}
	}
}

func TestVideoPrivateBindings(t *testing.T) {
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid := desktopArtifactID()
	var tools []ToolDefinition
	for _, name := range strings.Fields("h3motion.preflight h3motion.transfer videolipsync.sync h3charswap.swap videoh3.generate video.preflight video.budget h3motion.budget videolipsync.budget h3charswap.budget videoh3.budget") {
		domain, _, _ := strings.Cut(name, ".")
		reg := g.services[domain]
		reg.Domain, reg.Endpoint = domain, peer.URL
		tool := ToolDefinition{Name: name}
		reg.Tools = append(reg.Tools, tool)
		g.services[domain] = reg
		tools = append(tools, tool)
	}
	var direct, proxy, dynamic int
	for _, tool := range tools {
		for _, field := range strings.Fields("fixed_source_id fixed_audio_id fixed_motion_inputs fixed_swap_inputs fixed_inputs station_inputs input_sha256 fixedInputs fixed-swap-inputs stationInputs inputSha256 sourceArtifactId upload-id includeOriginal") {
			args := map[string]any{"project_id": pid, field: "art_private"}
			if strings.HasSuffix(tool.Name, ".budget") {
				target := map[string]string{"video.budget": "video.preflight", "h3motion.budget": "h3motion.transfer", "videolipsync.budget": "videolipsync.sync", "h3charswap.budget": "h3charswap.swap", "videoh3.budget": "videoh3.generate"}[tool.Name]
				args = map[string]any{"tool": target, "arguments": args}
			}
			if _, status, _ := g.CallVerified(t.Context(), tool.Name, args, p, pid); status != 400 {
				direct++
			}
			if _, status, _ := g.call(t.Context(), tool.Name, args, nil); status != 400 {
				proxy++
			}
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": tool.Name, "arguments": args}); err == nil {
				dynamic++
			}
		}
	}
	if direct+proxy+dynamic != 0 || hits.Load() != 0 {
		t.Fatalf("non400=%d/%d dynamic accepted=%d upstream=%d", direct, proxy, dynamic, hits.Load())
	}
	if !validVideoArguments("video.shot_preview", map[string]any{"bindings": map[string]string{"fixed_inputs": "vfa1_" + desktopArtifactID()}}) {
		t.Fatal("reserved user asset name")
	}
	if validVideoArguments("video.preflight", map[string]any{"prompt": "data:image/png; base64,AA=="}) ||
		!validVideoArguments("video.preflight", map[string]any{"prompt": "film https://example.invalid"}) {
		t.Fatal("inline media in prompt")
	}
}

func TestVideoShotBindings(t *testing.T) {
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": r.Header.Get("X-Request-Id"), "result": map[string]any{"structuredContent": map[string]any{"status": "ok"}}})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	tools := []ToolDefinition{{Name: "video.shot_preview"}, {Name: "video.shot_generate"}, {Name: "video.budget"}}
	g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: peer.URL, Tools: tools}
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	fixed := "vfa1_" + desktopArtifactID()
	var direct, proxy, dynamic int
	for _, tool := range tools {
		name := tool.Name
		wrap := func(bindings any) map[string]any {
			args := map[string]any{"bindings": bindings, "shot_yaml": "shot_id: scene"}
			if name == "video.budget" {
				return map[string]any{"tool": "video.shot_generate", "arguments": args}
			}
			return args
		}
		for _, bad := range []any{map[string]string{"actor": "art_" + strings.Repeat("a", 32)}, map[string]any{"actor": fixed, "room": "old"}, map[string]any{"room": map[string]any{"bytes": "private"}}, []string{fixed}, map[string]string{"actor": "vfa1_bad"}} {
			args := wrap(bad)
			if _, status, _ := g.CallVerified(t.Context(), name, args, p, ""); status != 400 {
				direct++
			}
			if _, status, _ := g.call(t.Context(), name, args, nil); status != 400 {
				proxy++
			}
			if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args}); err == nil {
				dynamic++
			}
		}
		if !validVideoArguments(name, wrap(map[string]string{"actor": fixed, "room": fixed})) || !validVideoArguments(name, wrap(nil)) {
			t.Fatal("fixed or unbound preview", name)
		}
	}
	t.Logf("non400=%d/%d accepted=%d upstream=%d", direct, proxy, dynamic, hits.Load())
	if direct+proxy+dynamic != 0 || hits.Load() != 0 {
		t.Fatal("bad shot bindings")
	}
}

func TestBusinessMediaTypedValues(t *testing.T) {
	fixed := "vfa1_" + desktopArtifactID()
	for _, name := range []string{"video.create", "music.generate", "image.create", "videoh3.generate", "acestep.generate", "imagemoss.generate"} {
		for _, value := range []any{
			[]map[string]string{{"content_base64": "private"}},
			[]map[string]any{{"content_ref": map[string]string{"artifact_id": "old"}}},
			[]any{map[string]any{"audio": "data:audio/wav;base64,QUJD"}},
			map[string]string{"source_uri": "file:///private"},
			map[string]any{"artifact_ids": []string{fixed, "old"}},
		} {
			args := map[string]any{"inputs": value}
			if validVideoArguments(name, args) && validImageArguments(name, args) && validMusicArguments(name, args) {
				t.Errorf("%s allowed %v", name, value)
			}
		}
	}
	var single map[string]any
	if json.Unmarshal([]byte(singleFrameInput), &single) != nil || !validVideoArguments("video.preflight", single) {
		t.Fatal("single frame")
	}
	if !validMusicArguments("music.mix.master", map[string]any{"audio_asset_ids": []string{fixed}, "plan_asset_id": "art_plan", "lyrics": "https://example.invalid/lyrics"}) {
		t.Fatal("typed fixed tracks or lyrics")
	}
}

func businessMediaResult(raw json.RawMessage, name string) (map[string]any, bool) {
	return businessMediaReply(raw, name, nil)
}

func musicResult(raw json.RawMessage) json.RawMessage {
	result, ok := businessMediaResult(raw, "music.result")
	if !ok {
		return nil
	}
	b, _ := json.Marshal(result)
	return b
}

func TestSpeechOperatorMedia(t *testing.T) {
	id := "vfa1_" + desktopArtifactID()
	for _, domain := range []string{"indextts2", "cosyvoice3"} {
		name := domain + ".synthesize"
		args := map[string]any{"text": "https://example.invalid", "voice_profile": id, "request_id": "one"}
		quote := map[string]any{"tool": name, "arguments": args}
		if !validSpeechArguments(name, args) || !validSpeechArguments(domain+".budget", quote) {
			t.Fatal("valid voice rejected", name)
		}
		for _, key := range strings.Fields("voice_profile lexicon_ref script_ref content_ref audio_base64") {
			args[key] = "art_old"
			if validSpeechArguments(name, args) || validSpeechArguments(domain+".budget", quote) {
				t.Error("legacy voice accepted", name, key)
			}
			delete(args, key)
		}
		quote["tool"] = "speech.create"
		if validSpeechArguments(domain+".budget", quote) {
			t.Error("wrong quote target", name)
		}
		props := map[string]any{"voice_profile": map[string]any{"type": "object"}}
		tool := ToolDefinition{Name: name, InputSchema: map[string]any{"properties": props}}
		if fixedSpeechDefinition(tool) {
			t.Error("old voice schema visible", name)
		}
	}
}

func TestSpeechOperatorProjection(t *testing.T) {
	raw := json.RawMessage(`{"structuredContent":{"operators":[{"app_id":"speech-test","capabilities":["indextts2.synthesize"],"url":"private"}]}}`)
	out, ok := speechResult("speech.capabilities", nil, raw)
	if !ok || strings.Contains(string(out), "private") || strings.Count(string(out), "indextts2.synthesize") != 2 {
		t.Fatalf("speech operator projection: %s", out)
	}
}

func TestBusinessMediaEnvelopes(t *testing.T) {
	path := "/artifacts/art_" + strings.Repeat("a", 32) + "/content"
	for _, tc := range []struct{ raw, want string }{
		{`{"data":{"task_id":"one","url":"private"},"content":[{"type":"text","text":"private"}]}`, `"data":{"task_id":"one"}`},
		{`{"content":[{"type":"text","text":"{\"size\":9007199254740993,\"bytes\":\"private\"}"}]}`, "9007199254740993"},
		{`{"content":[]}`, `"content":[]`},
		{`{"source_audio_asset_id":"art_private","audio_asset_ids":["art_private"],"plan_asset_id":"art_plan"}`, "art_plan"},
		{`{"media_type":"application/json","download_path":"` + path + `","uri":"https://private` + path + `"}`, musicContentPrefix + path},
		{`{"lyrics":"https://example.invalid","url":"private"}`, "https://example.invalid"},
	} {
		out := musicResult([]byte(tc.raw))
		if !strings.Contains(string(out), tc.want) || strings.Contains(string(out), "private") || string(musicResult(out)) != string(out) {
			t.Errorf("projection: %s", out)
		}
	}
	for _, raw := range []string{`{"content":[{"type":"audio","data":"private"}]}`, `{"content":[{"type":"text","text":"private"}]}`, `{"structuredContent":{"items":["https://private"]}}`} {
		if _, ok := businessMediaResult([]byte(raw), "video.generate"); ok {
			t.Error("unexpected unstructured payload")
		}
	}
}

func TestSpeechOperatorDirectResult(t *testing.T) {
	for _, domain := range []string{"indextts2", "cosyvoice3"} {
		task, ok := businessMediaResult([]byte(`{"task_id":"one","operator_app_id":"speech","voice_profile":"old","audio_base64":"old"}`), domain+".synthesize")
		if !ok || task["task_id"] != "one" || task["operator_app_id"] != "speech" || len(task) != 2 {
			t.Fatal(task)
		}
		quote, ok := businessMediaResult([]byte(`{"items":[{"source":"speech","unit":null,"amount":null}],"basis":{"characters":10,"shot_window_seconds":3,"audio":"private"},"points":null}`), domain+".budget")
		raw, _ := json.Marshal(quote)
		if !ok || strings.Contains(string(raw), "private") || !strings.Contains(string(raw), `"shot_window_seconds":3`) || !strings.Contains(string(raw), `"amount":null`) {
			t.Fatal(string(raw))
		}
	}
}

func TestBusinessMediaReplies(t *testing.T) {
	worldMediaTestEnv(t)
	fixed := "vfa1_" + desktopArtifactID()
	projectID, comparison := desktopArtifactID(), "vfa1_"+desktopArtifactID()
	for _, failed := range []bool{false, true} {
		peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data := map[string]any{"task_id": "one", "artifact_id": fixed, "extras": []any{map[string]any{
				"content_base64": "private", "dataUrl": "private", "file_path": "private", "chunk_index": "private",
				"audioBytes": "private", "input_stream": "private", "chunkData": "private",
				"artifact_id": "art_private", "payload": "data:audio/wav;base64,private", "content_ref": map[string]string{"version_id": "private"},
			}}}
			var call struct{ Params struct{ Name string } }
			if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
				t.Error(err)
			}
			if videoFileTool(call.Params.Name) {
				data["project_id"] = projectID
				data["status"] = "succeeded"
				data["media"] = map[string]any{"mime": "video/mp4", "size": 42, "sha256": strings.Repeat("a", 64), "url": "private"}
			}
			if operatorTaskTool(call.Params.Name) {
				data["project_id"] = projectID
				data["status"] = "succeeded"
				data["output_artifact_id"] = fixed
				data["artifact_id"] = fixed
				data["output_sha256"] = strings.Repeat("a", 64)
				data["comparison_artifact_id"] = comparison
				data["comparison_sha256"] = strings.Repeat("b", 64)
				data["stage_outputs"] = map[string]string{"generation": "art_private"}
			}
			if failed {
				data = map[string]any{"error": map[string]any{"code": "invalid", "audio_url": "private", "chunk": "private", "data": "private", "outputStream": "private", "imageB64": "private"}}
			}
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": r.Header.Get("X-Request-Id"), "result": map[string]any{"structuredContent": data, "isError": failed,
				"_meta": map[string]any{"secret": "private"}, "content": []any{map[string]any{"type": "text", "text": "private"}, map[string]any{"type": "audio", "data": "private"}}}})
		}))
		g := NewGatewayWithClient(nil)
		for _, name := range append(strings.Fields("video.generate video.preflight video.depth.preview videoh3.generate h3motion.result videolipsync.sync image.capabilities imagemoss.generate imagesr.upscale facefusion.swap music.result music.mix.master music3.generate acestep.generate uvr5.separate indextts2.synthesize cosyvoice3.synthesize"), worldMediaCases...) {
			domain, _, _ := strings.Cut(name, ".")
			g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: peer.URL, Tools: []ToolDefinition{{Name: name}}}
			var args map[string]any
			if videoFileTool(name) {
				if _, status, _ := g.call(t.Context(), name, nil, nil); status != 400 {
					t.Error("missing task accepted", name)
				}
				args = map[string]any{"video_task_id": "one"}
				if !failed {
					if _, _, err := g.call(t.Context(), name, map[string]any{"video_task_id": "other"}, nil); err == nil {
						t.Error("wrong video task accepted", name)
					}
				}
			}
			if name == "music.result" || name == "h3motion.result" {
				args = map[string]any{"task_id": "one"}
			}
			result, status, err := g.call(t.Context(), name, args, nil)
			raw, _ := json.Marshal(result)
			expected := fixed
			if failed {
				expected = "invalid"
			}
			count := 2
			if !failed && operatorTaskTool(name) {
				count = 4
			}
			if err != nil || status != 200 || strings.Contains(string(raw), "private") || strings.Count(string(raw), expected) != count {
				t.Errorf("%s error=%v status=%d leaked=%v", name, err, status, strings.Contains(string(raw), "private"))
			}
			if !failed && operatorTaskTool(name) {
				for _, args := range []map[string]any{{"task_id": "other"}, {"project_id": desktopArtifactID()}} {
					if _, _, err := g.call(t.Context(), name, args, nil); err == nil {
						t.Errorf("%s accepted mismatched receipt", name)
					}
				}
			}
		}
		peer.Close()
	}
}
