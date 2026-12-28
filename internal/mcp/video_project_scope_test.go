package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestTelaSiteTools(t *testing.T) {
	if !siteBusinessTool("tela.render") || !siteBusinessTool("tela.status") || !siteBusinessTool("tela.budget") || siteBusinessTool("tela.admin") || siteBusinessTool("tela.render.extra") {
		t.Fatal("unexpected Tela tool visibility")
	}
	if operatorMediaDomain("", "tela", []string{"tela.render", "tela.status"}) != "video" {
		t.Fatal("missing video domain")
	}
}
func TestVideoGenerationProjectScope(t *testing.T) {
	snapshot := desktopSnapshotFixture()
	snapshot.AccessSources = []snapshotAccessSource{{Kind: "personal", Role: "owner"}}
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	g := NewGatewayWithClient(nil)
	projectCalls, videoCalls := 0, 0
	projectStatus := http.StatusOK
	engineProject := ""
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID {
			t.Error("lost verified identity")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", p.RequestID)
		switch r.URL.Path {
		case "/internal/v1/project/open":
			projectCalls++
			var q struct {
				ProjectID    string `json:"project_id"`
				RequireWrite bool   `json:"require_write"`
			}
			if json.NewDecoder(r.Body).Decode(&q) != nil || q.ProjectID != snapshot.ProjectID || !q.RequireWrite {
				t.Error("wrong membership check")
			}
			switch projectStatus {
			case http.StatusOK:
				json.NewEncoder(w).Encode(snapshot)
			case http.StatusForbidden:
				w.WriteHeader(403)
				json.NewEncoder(w).Encode(map[string]string{"code": "PERMISSION_DENIED", "message": "access denied", "request_id": p.RequestID})
			default:
				w.WriteHeader(projectStatus)
				code := "UNAVAILABLE"
				if projectStatus == http.StatusConflict {
					code = "CONTENT_NOT_READY"
				}
				json.NewEncoder(w).Encode(map[string]string{"code": code, "message": "unavailable", "request_id": p.RequestID})
			}
		case "/mcp":
			videoCalls++
			engineProject = r.Header.Get("X-Project-Id")
			var rpc struct{ Params struct{ Name string } }
			if json.NewDecoder(r.Body).Decode(&rpc) != nil {
				t.Error("missing request")
				return
			}
			var result any = map[string]bool{"ok": true}
			if publicTelaTool(rpc.Params.Name) {
				result = map[string]any{"structuredContent": map[string]string{"task_id": "tela-20261225000000-0001", "project_id": snapshot.ProjectID, "status": "queued"}}
			}
			json.NewEncoder(w).Encode(map[string]any{"id": p.RequestID, "jsonrpc": "2.0", "result": result})
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}))
	defer peer.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", peer.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	submit := []string{"tela.render", "videoh3.generate", "videoh3.regenerate2k", "videoh3.interpolate", "videoh3.depth", "h3charswap.swap", "h3motion.transfer", "videolipsync.sync"}
	reads := []string{"tela.status", "videoh3.status", "h3motion.status", "h3motion.result", "videolipsync.status"}
	register := func(domain string, names ...string) {
		tools := make([]ToolDefinition, 0, len(names))
		for _, name := range names {
			tools = append(tools, ToolDefinition{Name: name})
		}
		g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: peer.URL + "/mcp", Tools: tools}
	}
	register("tela", "tela.render", "tela.status")
	register("videoh3", "videoh3.generate", "videoh3.regenerate2k", "videoh3.interpolate", "videoh3.depth", "videoh3.status")
	register("h3charswap", "h3charswap.swap")
	register("h3motion", "h3motion.transfer", "h3motion.status", "h3motion.result")
	register("videolipsync", "videolipsync.sync", "videolipsync.status")
	args := map[string]any{"project_id": snapshot.ProjectID}

	// Writers reach the engine with the verified project, with or without a header.
	for _, name := range submit {
		for _, header := range []string{"", snapshot.ProjectID} {
			engineProject = ""
			if _, s, e := g.CallVerified(t.Context(), name, args, p, header); s != 200 || e != nil {
				t.Fatalf("%s writer: %d %v", name, s, e)
			}
			if engineProject != snapshot.ProjectID {
				t.Fatalf("%s engine project %q", name, engineProject)
			}
		}
	}
	if projectCalls != 2*len(submit) || videoCalls != 2*len(submit) {
		t.Fatalf("writer calls project=%d video=%d", projectCalls, videoCalls)
	}

	// Reads forward the named project, or no project at all, never the default.
	projectCalls, videoCalls = 0, 0
	for _, name := range reads {
		args := map[string]any{"project_id": snapshot.ProjectID}
		if name == "h3motion.result" {
			args["task_id"] = "t"
		}
		if name == "tela.status" {
			args["task_id"] = "tela-20261225000000-0001"
		}
		engineProject = "unset"
		if _, s, e := g.CallVerified(t.Context(), name, args, p, ""); s != 200 || e != nil || engineProject != snapshot.ProjectID {
			t.Fatalf("%s named read: %d %v %q", name, s, e, engineProject)
		}
		engineProject = "unset"
		taskID := "t"
		if name == "tela.status" {
			taskID = "tela-20261225000000-0001"
		}
		if _, s, e := g.CallVerified(t.Context(), name, map[string]any{"task_id": taskID}, p, ""); s != 200 || e != nil || engineProject != "" {
			t.Fatalf("%s unscoped read: %d %v %q", name, s, e, engineProject)
		}
		if _, s, _ := g.CallVerified(t.Context(), name, args, p, desktopArtifactID()); s != 400 {
			t.Fatalf("%s read conflict: %d", name, s)
		}
	}
	if projectCalls != 0 || videoCalls != 2*len(reads) {
		t.Fatalf("read calls project=%d video=%d", projectCalls, videoCalls)
	}

	// Rejections stop before the engine.
	projectCalls, videoCalls = 0, 0
	for _, name := range submit {
		for status, want := range map[int]int{http.StatusForbidden: 403, http.StatusConflict: 409, http.StatusBadGateway: 503} {
			projectStatus = status
			if _, s, _ := g.CallVerified(t.Context(), name, args, p, ""); s != want {
				t.Fatalf("%s project %d: got %d want %d", name, status, s, want)
			}
		}
		projectStatus = http.StatusOK
		if _, s, _ := g.CallVerified(t.Context(), name, args, p, desktopArtifactID()); s != 400 {
			t.Fatalf("%s conflict: %d", name, s)
		}
		if _, s, _ := g.CallVerified(t.Context(), name, nil, p, ""); s != 400 {
			t.Fatalf("%s missing: %d", name, s)
		}
		if _, s, _ := g.CallTool(t.Context(), name, args, nil); s != 403 {
			t.Fatalf("%s unverified: %d", name, s)
		}
	}
	if videoCalls != 0 {
		t.Fatalf("rejected requests reached the engine: %d", videoCalls)
	}
}

func frameSpec(args, data map[string]any) {
	for k, v := range map[string]string{"route": "h3-singularity", "model": "minimax-h3-ref2va", "quality_profile": "du-0"} {
		args[k], data[k] = v, v
	}
	args["aspect_ratio"], args["duration_seconds"] = "9:16", json.Number("8")
	data["image_guidance"] = "first_frame"
	data["source_size"] = []int{1080, 1920}
	data["resolved_output"] = map[string]any{"requested_aspect_ratio": "9:16", "requested_seconds": 8, "width": 768, "height": 1344}
	data["options"] = map[string]any{"pad": map[string]any{"resized": []int{756, 1344}, "left": 6, "right": 6, "top": 0, "bottom": 0}}
}

func inspectionFacts() map[string]any {
	return map[string]any{"sha256": strings.Repeat("1", 64), "size": 912, "frames": 24, "duration_seconds": 1.0,
		"width": 128, "height": 72, "fps": 23.976, "decoded": true, "complete_decode_verified": true, "has_audio": false, "audio_streams": []any{}}
}

func TestShotDeliveryScope(t *testing.T) {
	pid, fixed, task := desktopArtifactID(), "vfa1_"+desktopArtifactID(), "vec-20261228075351-0107"
	hash := strings.Repeat("a", 64)
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	for _, name := range []string{"video.prepare_first_frame", "video.inspect_result"} {
		t.Run(name, func(t *testing.T) {
			args := map[string]any{"project_id": pid, "artifact_id": fixed}
			data := map[string]any{"project_id": pid}
			wrong := map[string]any{"project_id": desktopArtifactID(), "artifact_id": "vfa1_" + desktopArtifactID()}
			if name == "video.prepare_first_frame" {
				frameSpec(args, data)
				args["source_sha256"] = hash
				data["source_artifact_id"], data["source_sha256"], data["status"], data["plan_digest"] = fixed, hash, "decision_required", hash
				wrong["model"], wrong["quality_profile"], wrong["route"] = "old", "old", "old"
				wrong["options"], wrong["resolved_output"] = map[string]any{}, map[string]any{}
				wrong["source_artifact_id"], wrong["source_sha256"] = "vfa1_"+desktopArtifactID(), strings.Repeat("b", 64)
			} else {
				args["task_id"] = task
				data["artifact_id"], data["task_id"], data["status"], data["scope"] = fixed, task, "inspected", "technical_only"
				data["media"] = inspectionFacts()
				wrong["task_id"], wrong["scope"], wrong["media"] = "other", "approved", map[string]any{"complete_decode_verified": false}
			}
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Project-Id") != pid {
					t.Error("missing or conflicting project")
				}
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"structuredContent": data}})
			}))
			defer peer.Close()
			g := NewGatewayWithClient(nil)
			g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: peer.URL, Tools: []ToolDefinition{{Name: name, InputSchema: map[string]any{"type": "object"}}}}
			for _, header := range []string{"", pid, desktopArtifactID()} {
				_, code, e := g.CallVerified(WithSiteOAuth(t.Context()), name, args, p, header)
				if header != "" && header != pid {
					if code != 400 || e == nil {
						t.Error("conflicting project reached service")
					}
				} else if code != 200 || e != nil {
					t.Fatal(code, e)
				}
			}
			for key, bad := range wrong {
				old, ok := data[key]
				data[key] = bad
				raw, _ := json.Marshal(map[string]any{"structuredContent": data})
				if _, accept := businessMediaReply(raw, name, args); accept {
					t.Error("accepted unrelated or incomplete receipt", key)
				}
				if ok {
					data[key] = old
				} else {
					delete(data, key)
				}
			}
			delete(args, "project_id")
			if _, code, _ := g.CallVerified(t.Context(), name, args, p, pid); code != 400 {
				t.Error("accepted missing project")
			}
		})
	}
}

func TestShotFrameDecision(t *testing.T) {
	pid, source, derived := desktopArtifactID(), "vfa1_"+desktopArtifactID(), "vfa1_"+desktopArtifactID()
	hash, plan := strings.Repeat("a", 64), strings.Repeat("b", 64)
	args := map[string]any{"project_id": pid, "artifact_id": source, "source_sha256": hash}
	data := map[string]any{"project_id": pid, "source_artifact_id": source, "source_sha256": hash,
		"plan_digest": plan, "status": "ready", "artifact_id": source, "sha256": hash, "fit": "reuse", "size": 1024, "mime": "image/png"}
	frameSpec(args, data)
	data["source_size"] = []int{768, 1344}
	full := map[string]any{"resized": []int{768, 1344}}
	data["options"] = map[string]any{"reuse": full}
	check := func(want bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"structuredContent": data})
		if _, ok := businessMediaReply(raw, "video.prepare_first_frame", args); ok != want {
			t.Fatalf("fit=%v accepted=%t", data["fit"], ok)
		}
	}
	check(true)
	data["source_size"] = []int{384, 672}
	check(false)
	data["artifact_id"] = derived
	check(false)
	data["fit"] = "resize"
	data["options"] = map[string]any{"resize": full}
	check(false)
	data["derivation_id"] = "fit.test"
	check(true)
	data["size"] = 0
	check(false)
	data["source_size"] = []int{1080, 1920}
	data["size"] = 1024
	check(false)
	frameSpec(args, data)
	data["options"].(map[string]any)["center_crop"] = map[string]any{"resized": []int{768, 1365}, "left": 0, "right": 0, "top": 10, "bottom": 11}
	for _, fit := range []string{"pad", "center_crop"} {
		data["fit"], data["decision_ref"] = fit, "r1"
		check(false)
		args["fit"], args["plan_digest"], args["decision_ref"] = fit, plan, "r1"
		check(true)
		args["plan_digest"] = hash
		check(false)
		args["plan_digest"], args["decision_ref"] = plan, "r2"
		check(false)
	}
}

func TestShotDeliveryFacts(t *testing.T) {
	pid, fixed, task := desktopArtifactID(), "vfa1_"+desktopArtifactID(), "vec-20261228075351-0107"
	hash := strings.Repeat("b", 64)
	args := map[string]any{"project_id": pid, "artifact_id": fixed, "source_sha256": hash}
	data := map[string]any{"project_id": pid, "source_artifact_id": fixed, "source_sha256": hash, "plan_digest": hash, "status": "decision_required"}
	frameSpec(args, data)
	check := func(name, problem string, want bool) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"structuredContent": data})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := businessMediaReply(raw, name, args); ok != want {
			t.Errorf("%s: accepted=%t", problem, ok)
		}
	}
	const prepare, inspect = "video.prepare_first_frame", "video.inspect_result"
	check(prepare, "current plan", true)
	for field, stale := range map[string]any{"decision_ref": "prev", "fit": "pad", "derivation_id": "old", "size": 1024} {
		data[field] = stale
		check(prepare, "pending plan with "+field, false)
		delete(data, field)
	}
	args["duration_seconds"] = json.Number("9")
	check(prepare, "previous duration", false)
	args["duration_seconds"] = float64(8)
	args["aspect_ratio"] = "16:9"
	check(prepare, "previous aspect ratio", false)
	args["aspect_ratio"] = "9:16"
	check(prepare, "numeric seconds", true)
	options := data["options"].(map[string]any)
	delete(data, "source_size")
	check(prepare, "missing source size", false)
	data["source_size"] = []int{1920, 1080}
	check(prepare, "wrong orientation despite correct canvas", false)
	data["source_size"] = []int{0, 1920}
	check(prepare, "zero width", false)
	data["source_size"] = []int{5400, 9600}
	check(prepare, "source exceeds Video pixel limit", false)
	data["source_size"] = []int{501, 1152}
	pad := options["pad"]
	options["pad"] = map[string]any{"resized": []int{584, 1344}, "left": 92, "right": 92, "top": 0, "bottom": 0}
	check(prepare, "584.5 pixels rounds to even", true)
	options["pad"] = pad
	data["source_size"] = []int{1080, 1920}
	crop := map[string]any{"resized": []int{781, 1344}, "left": 6, "right": 7, "top": 0, "bottom": 0}
	options["center_crop"] = crop
	check(prepare, "crop and pad describe different source shapes", false)
	crop = map[string]any{"resized": []int{768, 1365}, "left": 0, "right": 0, "top": 10, "bottom": 11}
	options["center_crop"] = crop
	check(prepare, "two valid choices with odd crop", true)
	crop["bottom"] = 13
	check(prepare, "second choice contradicts canvas", false)
	delete(options, "pad")
	check(prepare, "incorrect crop height", false)
	data["options"] = map[string]any{"pad": map[string]any{"resized": []int{756, 1344}}}
	check(prepare, "missing pixel margins", false)
	data["options"] = map[string]any{"reuse": map[string]any{}}
	check(prepare, "no composition decision available", false)
	args = map[string]any{"project_id": pid, "artifact_id": fixed, "task_id": task}
	facts := inspectionFacts()
	data = map[string]any{"project_id": pid, "artifact_id": fixed, "task_id": task, "scope": "technical_only", "status": "inspected", "media": facts}
	check(inspect, "complete silent clip", true)
	for key, bad := range map[string]any{"decoded": false, "duration_seconds": 0, "width": nil, "height": -1, "fps": "24", "frames": 1.5, "sha256": "bad", "size": 0, "audio_streams": nil, "has_audio": true} {
		old := facts[key]
		facts[key] = bad
		check(inspect, key, false)
		facts[key] = old
	}
	facts["audio_streams"] = []any{map[string]any{"sample_rate": 48000, "channels": 1, "decoded_frames": 48}}
	check(inspect, "track reported absent", false)
	facts["has_audio"] = true
	check(inspect, "decoded audio", true)
	first := map[string]any{"index": 0, "codec": "aac", "sample_rate": 48000, "channels": 1, "decoded_frames": 48}
	second := map[string]any{"index": 2, "codec": "aac", "sample_rate": 48000, "channels": 2, "decoded_frames": 49, "duration_seconds": 1.01}
	facts["video_duration_seconds"] = 0.99
	facts["audio_streams"] = []any{first, second}
	check(inspect, "multiple tracks with optional stream durations", true)
	for field, bad := range map[string]any{"index": 0, "duration_seconds": -1, "codec": " "} {
		old := second[field]
		second[field] = bad
		check(inspect, "bad second track "+field, false)
		second[field] = old
	}
	facts["video_duration_seconds"] = "unknown"
	check(inspect, "invalid video stream duration", false)
	delete(facts, "video_duration_seconds")
	facts["audio_streams"] = []any{nil}
	check(inspect, "missing audio facts", false)
}

func TestShotDeliveryFailuresNeverReturnSuccessEvidence(t *testing.T) {
	for _, tool := range []string{"video.prepare_first_frame", "video.inspect_result"} {
		t.Run(tool, func(t *testing.T) {
			detail := map[string]any{"code": "inspection_unavailable", "message": "try later", "source": "video", "retryable": true, "http_status": 503, "accepted": false}
			data := map[string]any{"error": detail}
			reply := func(want bool) {
				t.Helper()
				raw, _ := json.Marshal(map[string]any{"isError": true, "structuredContent": data})
				got, ok := businessMediaReply(raw, tool, nil)
				if ok != want {
					t.Errorf("accepted=%t for %v", ok, data)
				}
				if ok && want && (got["isError"] != true || !sameContent(got["structuredContent"], data)) {
					t.Error("lost business error")
				}
			}
			reply(true)
			for k, v := range map[string]any{"status": "ready", "artifact_id": "vfa1_" + desktopArtifactID(), "task_id": "other", "media": inspectionFacts(), "approved": true} {
				data[k] = v
				reply(false)
				delete(data, k)
			}
			detail["media"] = inspectionFacts()
			reply(false)
			delete(detail, "media")
			detail["message"] = map[string]any{"status": "inspected"}
			reply(false)
			delete(detail, "message")
			detail["code"] = " "
			reply(false)
		})
	}
}
