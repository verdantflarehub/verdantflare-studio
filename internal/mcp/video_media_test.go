package mcp

import (
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const singleFrameInput = `{"project_id":"019ac000-1111-7000-8000-000000000004","prompt":"move","route":"jimeng","model":"seedance_2_6","mode":"first_last_frame_to_video","duration_seconds":8,"aspect_ratio":"16:9","references":{"images":[{"purpose":"first_frame","artifact_id":"vfa1_019b1234-4321-7123-8123-123456789abc"}]}}`

func TestVideoFixedOnlyCatalog(t *testing.T) {
	r := desktopVideoRegistration(t)
	_, legacy, _ := videoDefinitions(r)
	all := r.Tools
	r.Tools = nil
	var previews []ToolDefinition
	for _, tool := range all {
		switch tool.Name {
		case "video.depth.preview", "video.interpolate.preview", "video.regenerate_2k.preview":
			previews = append(previews, tool)
		default:
			if !legacyVideoImport(tool.Name) {
				r.Tools = append(r.Tools, tool)
			}
		}
	}
	tools, pin, err := videoDefinitions(r)
	if err != nil || len(tools) != 36 || pin == legacy {
		t.Fatal("fixed catalog", err)
	}
	g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{"video": r}}
	d, err := NewDesktopVideo(g, &desktopconnection.CredentialConsumer{}, DesktopVideoPolicy{r.Version, pin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.arguments("video.preflight", []byte(singleFrameInput)); err != nil {
		t.Fatal(err)
	}
	missing := strings.Replace(singleFrameInput, `}]}`, `},{"purpose":"last_frame"}]}`, 1)
	if _, err = d.arguments("video.preflight", []byte(missing)); err == nil {
		t.Fatal("desktop accepted an unbound last frame")
	}
	for _, tool := range previews {
		if _, err := d.arguments(tool.Name, []byte(`{"video_task_id":"shot"}`)); err == nil {
			t.Fatal(tool.Name)
		}
		mixed := r
		mixed.Tools = append(mixed.Tools, tool)
		if _, _, err := videoDefinitions(mixed); err == nil {
			t.Fatal("partial preview group", tool.Name)
		}
	}
}

func TestVideoMigrationPins(t *testing.T) {
	old := desktopVideoRegistration(t)
	_, oldHash, _ := videoDefinitions(old)
	r := old
	r.Tools = nil
	for _, tool := range old.Tools {
		if !legacyVideoImport(tool.Name) {
			r.Tools = append(r.Tools, tool)
		}
	}
	checkCurrentVideo(t, r)
	mixed := r
	mixed.Tools = append(mixed.Tools, ToolDefinition{Name: "video.import_chunk", InputSchema: map[string]any{}})
	if _, _, err := videoDefinitions(mixed); err == nil {
		t.Fatal("partial import directory")
	}
	g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{"video": r}}
	if _, err := NewDesktopVideo(g, &desktopconnection.CredentialConsumer{}, DesktopVideoPolicy{r.Version, oldHash}); err == nil {
		t.Fatal("silent pin change")
	}
	r.Tools = r.Tools[1:]
	if _, _, err := videoDefinitions(r); err == nil {
		t.Fatal("missing operation")
	}
}

func checkCurrentVideo(t *testing.T, r ServiceRegistration) {
	t.Helper()
	_, digest, err := videoDefinitions(r)
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{"video": r}}
	d, err := NewDesktopVideo(g, &desktopconnection.CredentialConsumer{}, DesktopVideoPolicy{r.Version, digest})
	if err != nil || len(d.validators) != 39 {
		t.Fatal("current directory", err)
	}
	if _, err = d.arguments("video.preflight", []byte(singleFrameInput)); err != nil {
		t.Fatal("single frame", err)
	}
}

func TestVideoMediaBoundaries(t *testing.T) {
	hits := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write([]byte(`{"jsonrpc":"2.0","result":{"structuredContent":{"tasks":[{"task_id":"one","content_ref":"private","media":{"download_url":"private","size":9007199254740993},"artifact_id":"art_private"}]},"content":[{"type":"text","text":"private"}]}}`))
	}))
	defer s.Close()
	g := NewGatewayWithClient(nil)
	r := desktopVideoRegistration(t)
	r.Endpoint = s.URL
	r.Tools = append(r.Tools, ToolDefinition{Name: "artifact.import"})
	g.services["video"] = r
	tools := g.ListTools()
	if natureAvailable(tools) {
		t.Fatal("legacy handoff advertised")
	}
	for _, tool := range tools {
		if legacyVideoImport(tool.Name) || tool.Name == "artifact.import" {
			t.Fatal(tool.Name)
		}
	}
	for name, args := range map[string]map[string]any{
		"video.import": {}, "video.import_status": {}, "video.import_chunk": {}, "video.import_commit": {}, "video.import_prepare": {},
		"video.result": {"original": false}, "video.generate": {"references": map[string]any{"images": []any{map[string]any{"artifact_id": "art_old"}}}},
		"video.create": {"workflow_params": map[string]any{"content_base64": "private"}}, "video.preflight": {"source_url": "private"},
	} {
		if _, _, err := g.call(t.Context(), name, args, nil); err == nil {
			t.Fatal(name)
		}
		if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": args}); err == nil {
			t.Fatal("dynamic", name)
		}
	}
	if hits != 0 {
		t.Fatal("invalid request forwarded")
	}
	out, _, err := g.call(t.Context(), "video.list", map[string]any{}, nil)
	raw, _ := json.Marshal(out)
	if err != nil || hits != 1 || strings.Contains(string(raw), "private") || strings.Count(string(raw), "9007199254740993") != 2 {
		t.Fatal(string(raw), err)
	}
}

func TestVideoReceiptText(t *testing.T) {
	row := map[string]any{
		"task_id": "one", "status": "running", "title": "https://example.invalid/private",
		"collection": "data:video/mp4,private", "delivery": "file:///private",
		"parameters": map[string]any{"label": "data:image/png,private"},
		"media":      map[string]any{"video_codec": "blob://private"},
	}
	read := func() (json.RawMessage, bool) {
		raw, _ := json.Marshal(map[string]any{"structuredContent": map[string]any{"tasks": []any{row}}})
		return videoReadResult("video.list", nil, "", raw)
	}
	out, ok := read()
	if !ok || strings.Contains(string(out), "private") || strings.Count(string(out), "running") != 2 {
		t.Fatal(string(out))
	}
	for _, key := range []string{"project_id", "idempotency_key", "request_id", "task_id"} {
		row[key] = "data:audio/wav,%41"
		if _, ok := read(); ok {
			t.Fatal(key)
		}
		delete(row, key)
	}
}

func TestVideoPairedFiles(t *testing.T) {
	pid, film, aux := desktopArtifactID(), "vfa1_"+desktopArtifactID(), "vfa1_"+desktopArtifactID()
	for _, tc := range []struct{ prefix, role, preview string }{
		{"hcs", "preview", "video.character_swap.preview"},
		{"hmt", "comparison", "video.motion_transfer.preview"},
	} {
		t.Run(tc.role, func(t *testing.T) {
			task := tc.prefix + "-20261225000000-0001"
			args := map[string]any{"video_task_id": task}
			key, meta := tc.role+"_artifact_id", tc.role+"_media"
			media := map[string]any{"mime": "video/mp4", "size": 42, "sha256": strings.Repeat("a", 64), "download_path": "private"}
			pair := map[string]any{"task_id": task, "project_id": pid, "status": "succeeded", "artifact_id": film, "media": media, key: aux, meta: media, "fixed_inputs": "private"}
			preview := map[string]any{"task_id": task, "project_id": pid, "status": "succeeded", key: aux, "media": media}
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Params struct {
						Name      string
						Arguments map[string]any
					}
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Params.Arguments["video_task_id"] != task {
					t.Error("bad call")
				}
				data := pair
				if req.Params.Name == tc.preview {
					data = preview
				}
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"structuredContent": data, "content": "private"}})
			}))
			defer s.Close()
			g := NewGatewayWithClient(nil)
			reg := desktopVideoRegistration(t)
			reg.Endpoint = s.URL
			if tc.prefix == "hmt" {
				reg.Tools = append(reg.Tools, ToolDefinition{Name: tc.preview, InputSchema: map[string]any{"type": "object"}})
			}
			g.services["video"] = reg
			names := []string{"video.result", tc.preview}
			if tc.prefix == "hcs" {
				names = append(names, "video.character_swap.result")
			}
			for _, name := range names {
				out, status, err := g.call(t.Context(), name, args, map[string]string{"X-Project-Id": pid})
				b, _ := json.Marshal(out)
				if err != nil || status != 200 || strings.Contains(string(b), "private") || strings.Count(string(b), aux) != 2 || strings.Contains(string(b), film) != (name != tc.preview) {
					t.Fatalf("%s %d %v %s", name, status, err, b)
				}
			}
			for _, invalid := range []struct {
				name string
				data map[string]any
			}{
				{tc.preview, pair}, {"video.result", preview}, {"video.depth.result", pair},
				{"video.result", map[string]any{"task_id": task, "project_id": pid, "status": "succeeded", "artifact_id": film, "media": media}},
			} {
				raw, _ := json.Marshal(map[string]any{"structuredContent": invalid.data})
				if _, ok := videoReadResult(invalid.name, args, pid, raw); ok {
					t.Error("mixed or missing pair", invalid.name)
				}
			}
			for field, bad := range map[string]any{key: film, meta: map[string]any{"size": 2}, "task_id": "other", "project_id": desktopArtifactID(), "output_artifact_id": aux} {
				data := map[string]any{}
				for k, v := range pair {
					data[k] = v
				}
				data[field] = bad
				raw, _ := json.Marshal(map[string]any{"structuredContent": data})
				if _, ok := videoReadResult("video.result", args, pid, raw); ok {
					t.Error("accepted", field)
				}
			}
			if validVideoArguments(tc.preview, map[string]any{"video_task_id": task, "include_file": true}) {
				t.Error("preview switch")
			}
		})
	}
}

func TestVideoFixedResult(t *testing.T) {
	fixed := "vfa1_019b1234-4321-7123-8123-123456789abc"
	project := "019ac000-1111-7000-8000-000000000004"
	args := map[string]any{"task_id": "shot"}
	media := map[string]any{"size": 120, "sha256": strings.Repeat("a", 64), "mime": "video/mp4", "download_path": "private"}
	data := map[string]any{"status": "succeeded", "task_id": "shot", "video_task_id": "shot", "project_id": project,
		"artifact_id": fixed, "output_artifact_id": fixed, "media": media, "outputs": []any{map[string]any{"title": "private"}}}
	read := func(want bool) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"structuredContent": data, "content": "private"})
		out, ok := videoReadResult("video.result", args, project, raw)
		if ok != want || strings.Contains(string(out), "private") {
			t.Fatalf("accepted=%v want=%v", ok, want)
		}
		return string(out)
	}
	if strings.Count(read(true), fixed) != 4 {
		t.Fatal("missing fixed ID in text or structured result")
	}
	for key, bad := range map[string]any{"task_id": "other", "video_task_id": "other", "project_id": "other",
		"artifact_id": "art_old", "output_artifact_id": fixed[:len(fixed)-1] + "d", "media": nil, "status": "completed"} {
		old := data[key]
		data[key] = bad
		read(false)
		data[key] = old
	}
	for key, bad := range map[string]any{"size": 1.5, "mime": "image/png", "sha256": "broken"} {
		old := media[key]
		media[key] = bad
		read(false)
		media[key] = old
	}
	delete(data, "output_artifact_id")
	read(true)
	data["artifact_id"] = "art_old"
	read(false)
	data["status"] = "running"
	read(true)
	args["execution_proof_only"] = true
	data["execution_proof"] = map[string]any{"task_id": "shot"}
	if strings.Contains(read(true), "media") {
		t.Fatal("proof leaked media")
	}
}

func TestVideoProofRelay(t *testing.T) {
	pid, digest := desktopArtifactID(), strings.Repeat("a", 64)
	args := map[string]any{"video_task_id": "shot", "execution_proof_only": true, "project_id": pid}
	proof := map[string]any{"task_id": "other", "order_id": "order"}
	hits := 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": r.Header.Get("X-Request-Id"), "result": map[string]any{
			"structuredContent": map[string]any{"execution_proof": proof}, "content": "private",
		}})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: peer.URL, Tools: []ToolDefinition{{Name: "video.result"}}}
	read := func(want bool) string {
		t.Helper()
		result, status, err := g.call(t.Context(), "video.result", args, nil)
		raw, _ := json.Marshal(result)
		if (err == nil && status == 200) != want || strings.Contains(string(raw), "private") {
			t.Fatalf("want %v status %d err %v result %s", want, status, err, raw)
		}
		return string(raw)
	}
	args["task_id"] = "other"
	read(false)
	delete(args, "task_id")
	args["execution_proof_only"] = "true"
	read(false)
	if hits != 0 {
		t.Fatal("invalid arguments forwarded")
	}
	args["execution_proof_only"] = true
	read(false)
	proof["task_id"] = "shot"
	proof["media"] = map[string]string{"title": "private"}
	read(true)
	media := map[string]any{"size": 12, "sha256": digest, "mime": "video/mp4", "title": "private"}
	proof = map[string]any{"schema_version": 1, "service_id": "video", "run_id": "shot", "project_id": pid, "state": "succeeded",
		"route": "h3-fasth3", "model_id": "minimax-h3-ref2va", "prompt_sha256": digest,
		"inputs": []any{map[string]any{"size": 10, "mime": "image/png", "sha256": digest}}, "outputs": []any{media},
		"parameters": map[string]any{"image_guides": []any{map[string]any{"image_index": 0, "frame_index": 0, "title": "private"}}}}
	if raw := read(true); strings.Count(raw, "frame_index") != 2 || strings.Count(raw, "image_index") != 2 {
		t.Fatal(raw)
	}
	for key, bad := range map[string]any{"run_id": "other", "service_id": "image", "project_id": desktopArtifactID(), "schema_version": 2, "outputs": []any{}} {
		old := proof[key]
		proof[key] = bad
		read(false)
		proof[key] = old
	}
}

func TestVideoStatusMediaScope(t *testing.T) {
	pid, task, fixed := desktopArtifactID(), "shot", "vfa1_"+desktopArtifactID()
	for _, state := range []string{"task", "key", "foreign", "missing", "alias", "other", "error", "wrongKey", "conflict"} {
		t.Run(state, func(t *testing.T) {
			args := map[string]any{"video_task_id": task}
			data := map[string]any{"project_id": pid, "task_id": task, "status": "succeeded", "artifact_id": fixed,
				"outputs": []any{map[string]any{"output_artifact_id": fixed}}}
			switch state {
			case "foreign":
				data["project_id"] = desktopArtifactID()
			case "missing":
				delete(data, "project_id")
			case "alias":
				data["video_task_id"] = "wrong"
			case "other":
				args["video_task_id"] = "other"
			case "key", "wrongKey", "conflict":
				args = map[string]any{"idempotency_key": "key"}
				data["request_id"] = state
				if state == "conflict" {
					data["request_id"], data["idempotency_key"] = "key", "other"
				}
			}
			raw, _ := json.Marshal(map[string]any{"structuredContent": data, "isError": state == "error"})
			out, ok := videoReadResult("video.status", args, pid, raw)
			want := 0
			if state == "task" || state == "key" {
				want = 4
			}
			if ok != (want > 0 || state == "error") || strings.Count(string(out), fixed) != want {
				t.Fatalf("unexpected status media: %s", out)
			}
		})
	}
}

func TestVideoHistoryProjection(t *testing.T) {
	pid, task := desktopArtifactID(), "vec-20261201000000-0012"
	first, second := "vfa1_"+desktopArtifactID(), "vfa1_"+desktopArtifactID()
	for _, state := range []string{"valid", "wrongProject", "wrongTask", "wrongAlias", "legacy", "wrongDigest", "error", "list"} {
		t.Run(state, func(t *testing.T) {
			a := map[string]any{"role": "images", "artifact_id": first, "sha256": strings.Repeat("a", 64), "url": "private"}
			b := map[string]any{"role": "images", "artifact_id": second, "sha256": strings.Repeat("b", 64), "purpose": "private"}
			args := map[string]any{"task_id": task}
			data := map[string]any{"project_id": pid, "task_id": task, "video_task_id": task, "reference_mapping": []any{a, b}}
			name := "video.status"
			switch state {
			case "wrongProject":
				data["project_id"] = desktopArtifactID()
			case "wrongTask":
				args["task_id"] = "other"
			case "wrongAlias":
				args["video_task_id"] = "other"
			case "legacy":
				a["artifact_id"] = "art_private"
			case "wrongDigest":
				a["sha256"] = "bad"
			case "list":
				name = "video.list"
			}
			raw, _ := json.Marshal(map[string]any{"structuredContent": data, "isError": state == "error"})
			out, ok := videoReadResult(name, args, pid, raw)
			if state == "wrongProject" || state == "wrongTask" || state == "wrongAlias" {
				if ok || len(out) != 0 {
					t.Fatal("accepted mismatched task identity")
				}
				return
			}
			if !ok || strings.Contains(string(out), "private") {
				t.Fatal(string(out))
			}
			if state == "valid" {
				if strings.Count(string(out), first) != 2 || strings.Count(string(out), second) != 2 || strings.Index(string(out), first) > strings.Index(string(out), second) {
					t.Fatal(string(out))
				}
			} else if strings.Contains(string(out), "reference_mapping") {
				t.Fatal(string(out))
			}
		})
	}
}
