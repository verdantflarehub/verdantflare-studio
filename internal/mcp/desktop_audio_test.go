package mcp

import (
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func desktopAudioRegistrations(t *testing.T, endpoint string) map[string]ServiceRegistration {
	t.Helper()
	all := map[string]ServiceRegistration{}
	for _, service := range []string{"music", "speech"} {
		raw, err := os.ReadFile("testdata/desktop-" + service + "-tools.json")
		if err != nil {
			t.Fatal(err)
		}
		var tools []ToolDefinition
		if json.Unmarshal(raw, &tools) != nil {
			t.Fatal("invalid source snapshot")
		}
		version := "0.12.9"
		if service == "speech" {
			version = "0.2.14"
		}
		for _, tool := range tools {
			domain := strings.SplitN(tool.Name, ".", 2)[0]
			r := all[domain]
			r.Domain, r.Endpoint, r.HealthEndpoint, r.Version, r.UpdatedAt = domain, endpoint, endpoint+"/health", version, "2026-11-24T00:00:00Z"
			r.Tools = append(r.Tools, tool)
			all[domain] = r
		}
	}
	return all
}

func desktopAudioFixturePolicy(t *testing.T, r map[string]ServiceRegistration) DesktopAudioPolicy {
	t.Helper()
	_, mv, md, me := audioDefinitions(r, true)
	_, sv, sd, se := audioDefinitions(r, false)
	if me != nil || se != nil {
		t.Fatal("actual audio definitions", me, se)
	}
	return DesktopAudioPolicy{Music: DesktopDomainPolicy{mv, md}, Speech: DesktopDomainPolicy{sv, sd}}
}

func desktopAudioCapabilityExample(t *testing.T, name string) map[string]any {
	t.Helper()
	if name == "workflow.preflight" {
		return map[string]any{"status": "ready", "workflow": "generate", "layers": map[string]any{"tool_registered": true, "orchestration_alive": true, "backend_ready": true}, "local_redraw": map[string]any{"configured": true, "ready": true, "backend": "PRIVATE_BACKEND"}, "blocking_conditions": []string{}, "checks": []map[string]any{{"service": "music3", "ready": true, "url": "PRIVATE_BACKEND"}}}
	}
	service := "music"
	if name == "speech.capabilities" {
		service = "speech"
	}
	raw, err := os.ReadFile("testdata/desktop-" + service + "-capabilities.json")
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil {
		t.Fatal("source capability sample")
	}
	data["private_config"] = "PRIVATE_BACKEND"
	return data
}

func TestDesktopAudioBoundaryActualSchemasAndPinnedDomains(t *testing.T) {
	registrations := desktopAudioRegistrations(t, "https://audio.test/mcp")
	p := desktopAudioFixturePolicy(t, registrations)
	g := &Gateway{httpClient: &http.Client{}, services: registrations}
	d, err := NewDesktopAudio(g, &desktopconnection.CredentialConsumer{}, p)
	if err != nil || len(d.validators) != 31 || d.validators["asset.import"] != nil || d.validators["speech.create"] != nil || d.validators["speech.rate_content"] != nil {
		t.Fatal("central Speech and actual Music schemas did not compile", err)
	}
	if !sort.StringsAreSorted(desktopMusicNames) || !sort.StringsAreSorted(desktopSpeechNames) {
		t.Fatal("unsorted admission")
	}
	for domain, r := range registrations {
		if !validRegistration(ServicesPrefix+domain, r) {
			t.Fatal("real domain rejected", domain)
		}
	}
	for name, raw := range map[string]string{
		"workflow.preflight":      `{"workflow":"generate"}`,
		"speech.capabilities":     `{}`,
		"speech.list":             `{}`,
		"music.list":              `{}`,
		"music.instrument_render": `{"project_id":"project","request_id":"original-key","config":{}}`,
	} {
		if _, err = d.arguments(name, []byte(raw)); err != nil {
			t.Fatal("original input rejected", name, err)
		}
	}
	for _, raw := range []string{`null`, `{"workflow":"generate","X-User-Id":"spoof"}`, `{"workflow":"generate","workflow":"cover"}`, `{"workflow":true}`} {
		if _, err = d.arguments("workflow.preflight", []byte(raw)); err == nil {
			t.Fatal("unsafe arguments admitted")
		}
	}
	for _, name := range []string{"speech.delete", "voice.hidden", "music.channel_config", "artifact.import"} {
		if _, err = d.arguments(name, []byte(`{}`)); err == nil {
			t.Fatal("unknown tool admitted", name)
		}
	}
	for _, domain := range desktopMusicDomains {
		original := g.services[domain]
		changed := original
		changed.Endpoint = "https://other.test/mcp"
		g.services[domain] = changed
		if d.current() == nil {
			t.Fatal("Music prefix routed to another service", domain)
		}
		g.services[domain] = original
	}
	delete(g.services, "workflow")
	if d.current() == nil {
		t.Fatal("missing Music prefix ignored")
	}
}

func TestDesktopAudioTLSProfilesCredentialsAndRevocation(t *testing.T) {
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
				if json.NewDecoder(r.Body).Decode(&rpc) != nil {
					t.Error("invalid peer request")
				}
				want := strings.Repeat("m", 32)
				if strings.HasPrefix(rpc.Params.Name, "speech.") {
					want = strings.Repeat("s", 32)
				}
				if r.Header.Get("Authorization") != "Bearer "+want || r.Header.Get("Cookie") != "" || r.Header.Get("X-Project-Id") != "" || r.Header.Get("X-User-Id") != f.identity.SubjectID || r.Header.Get("X-Organization-Id") != f.identity.OrganizationID || r.Header.Get("X-Request-Id") != f.requestID {
					t.Error("audio identity or service credential changed")
				}
				if rpc.Params.Name == "music.instrument_render" && rpc.Params.Arguments["request_id"] != "original-key" {
					t.Error("original media key changed")
				}
				if revoke.Load() {
					f.core.mu.Lock()
					f.core.denied = true
					f.core.mu.Unlock()
				}
				w.Header().Set("Content-Type", "application/json")
				var result any = json.RawMessage(`{"content":[{"type":"text","text":"original-result"}],"structuredContent":{"task_id":"original-task","extension":9007199254740993},"isError":false}`)
				if rpc.Params.Name == "speech.list" || rpc.Params.Name == "music.list" {
					result = json.RawMessage(`{"structuredContent":{"tasks":[],"total":9007199254740993},"isError":false}`)
				}
				if rpc.Params.Name == "speech.capabilities" || rpc.Params.Name == "music.production_capabilities" || rpc.Params.Name == "workflow.preflight" {
					result = map[string]any{"content": []map[string]string{{"type": "text", "text": "PRIVATE_BACKEND"}}, "structuredContent": desktopAudioCapabilityExample(t, rpc.Params.Name), "isError": false}
				}
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": result})
			})
			for domain, r := range desktopAudioRegistrations(t, g.services["image"].Endpoint) {
				g.services[domain] = r
			}
			audio := desktopAudioFixturePolicy(t, g.audioSnapshot())
			video := desktopVideoRegistration(t)
			video.Endpoint = g.services["image"].Endpoint
			g.services["video"] = video
			_, digest, _ := videoDefinitions(video)
			t.Setenv("STUDIO_MUSIC_TOKEN", strings.Repeat("m", 32))
			t.Setenv("STUDIO_SPEECH_TOKEN", strings.Repeat("s", 32))
			t.Setenv("STUDIO_VIDEO_TOKEN", strings.Repeat("v", 32))
			for _, domain := range desktopMusicDomains {
				if domain != "music" {
					t.Setenv("STUDIO_"+strings.ToUpper(domain)+"_TOKEN", strings.Repeat("x", 32))
				}
			}
			d, err := NewDiscoveringDesktopWithAudio(g, f.consumer, base.artifact, base.policy, base.image.policy, DesktopVideoPolicy{video.Version, digest}, audio)
			if err != nil {
				t.Fatal(err)
			}
			tools, err := d.Tools(t.Context(), f.resolve)
			want := 27
			if scope == desktopconnection.WorkBuddyVideoScope {
				want = 27 + 39
			}
			if scope == desktopconnection.WorkBuddyMediaScope {
				want = 27 + 39 + 31
			}
			if err != nil || len(tools) != want {
				t.Fatal("exact scope directory", len(tools), err)
			}
			for _, tool := range tools {
				if legacyVideoImport(tool.Name) || legacyMusicImport(tool.Name) {
					t.Fatal("retired import advertised", tool.Name)
				}
			}
			for _, name := range []string{"asset.import", "music.asset.import", "video.import", "video.import_prepare", "video.import_chunk", "video.import_commit", "video.import_status"} {
				if _, _, err = d.Call(t.Context(), f.resolve, name, []byte(`{}`)); err == nil || calls.Load() != 0 {
					t.Fatal("retired import dispatched", name)
				}
			}
			if scope != desktopconnection.WorkBuddyMediaScope {
				if _, _, err = d.Call(t.Context(), f.resolve, "workflow.preflight", []byte(`{"workflow":"generate"}`)); err == nil || calls.Load() != 0 {
					t.Fatal("old profile gained audio")
				}
				return
			}
			for _, domain := range desktopMusicDomains {
				// The old asset prefix contained only the retired import, checked above.
				if domain == "asset" {
					continue
				}
				// Every active prefix uses the dedicated Music credential.
				var name string
				for _, tool := range g.services[domain].Tools {
					if tool.Name != "workflow.preflight" && tool.Name != "music.production_capabilities" {
						name = tool.Name
						break
					}
				}
				if domain == "workflow" {
					continue
				}
				compiled, err := d.readyScope(t.Context(), scope)
				if err != nil {
					t.Fatal(err)
				}
				// Direct pinned transport exercises the exact same peer routing;
				// normal Call below additionally covers the original Schema.
				if _, status, err := g.callPinnedCredential(t.Context(), name, map[string]any{}, map[string]string{"X-User-Id": f.identity.SubjectID, "X-Organization-Id": f.identity.OrganizationID, "X-Request-Id": f.requestID}, audio.Music.Version, imageDefinitionSHA(compiled.audio.definitions[name]), strings.Repeat("m", 32)); err != nil || status != 200 {
					t.Fatal("Music prefix failed", domain, status, err)
				}
			}
			for name, raw := range map[string]string{"music.list": `{}`, "speech.list": `{}`} {
				value, status, err := d.Call(t.Context(), f.resolve, name, []byte(raw))
				if err != nil || status != 200 || !strings.Contains(string(value.(json.RawMessage)), "9007199254740993") {
					t.Fatal("native result changed", name, status, err)
				}
			}
			for name, raw := range map[string]string{"workflow.preflight": `{"workflow":"generate"}`, "speech.capabilities": `{}`, "music.production_capabilities": `{}`} {
				value, status, err := d.Call(t.Context(), f.resolve, name, []byte(raw))
				encoded, _ := json.Marshal(value)
				if err != nil || status != 200 || strings.Contains(string(encoded), "PRIVATE_BACKEND") {
					t.Fatal("audio capability route failed", name, status, err)
				}
			}
			before := calls.Load()
			if _, _, err = d.Call(t.Context(), f.resolve, "speech.list", []byte(`{"unknown":true}`)); err == nil || calls.Load() != before {
				t.Fatal("invalid input dispatched")
			}
			t.Setenv("STUDIO_MUSIC_TOKEN", "")
			if _, _, err = d.Call(t.Context(), f.resolve, "music.list", []byte(`{}`)); err == nil || calls.Load() != before {
				t.Fatal("missing Music credential fell back")
			}
			t.Setenv("STUDIO_MUSIC_TOKEN", strings.Repeat("m", 32))
			revoke.Store(true)
			value, status, err := d.Call(t.Context(), f.resolve, "music.instrument_render", []byte(`{"project_id":"project","request_id":"original-key","config":{}}`))
			if err == nil || value != nil || status != 403 || calls.Load() != before+1 {
				t.Fatal("revoked response returned or retried", status, err)
			}
		})
	}
}

func TestDesktopAudioCapabilityProjection(t *testing.T) {
	data := map[string]any{"status": "blocked", "workflow": "generate", "layers": map[string]any{"tool_registered": true, "orchestration_alive": false, "backend_ready": false}, "local_redraw": map[string]any{"configured": false, "ready": false, "backend": "PRIVATE_BACKEND"}, "private_config": "PRIVATE_BACKEND", "checks": []any{map[string]any{"service": "music3", "ready": false, "reason": "not_configured", "url": "PRIVATE_BACKEND"}}}
	raw, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": "PRIVATE_BACKEND"}}, "structuredContent": data})
	value, err := projectDesktopAudioCapabilities(raw, "workflow.preflight")
	encoded, _ := json.Marshal(value)
	if err != nil || strings.Contains(string(encoded), "PRIVATE_BACKEND") || !strings.Contains(string(encoded), "not_configured") {
		t.Fatal("preflight public projection", err)
	}
}

func TestDesktopAudioCapabilityActualProductionAndSpeechSamples(t *testing.T) {
	for _, name := range []string{"music.production_capabilities", "speech.capabilities"} {
		data := desktopAudioCapabilityExample(t, name)
		raw, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": "PRIVATE_BACKEND"}}, "structuredContent": data})
		value, err := projectDesktopAudioCapabilities(raw, name)
		encoded, _ := json.Marshal(value)
		if err != nil || strings.Contains(string(encoded), "PRIVATE_BACKEND") {
			t.Fatal("actual audio public capability rejected", name, err)
		}
		var envelope struct {
			Structured map[string]any `json:"structuredContent"`
			Content    []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(encoded, &envelope) != nil || len(envelope.Content) != 1 {
			t.Fatal("public envelope")
		}
		var text map[string]any
		if json.Unmarshal([]byte(envelope.Content[0].Text), &text) != nil {
			t.Fatal("public text JSON")
		}
		want, _ := json.Marshal(envelope.Structured)
		actual, _ := json.Marshal(text)
		if string(want) != string(actual) {
			t.Fatal("text and structured capability differ")
		}
		if name == "music.production_capabilities" {
			data["schemas"].(map[string]any)["voice.tune"] = map[string]any{"type": "object", "$ref": "https://external.invalid/schema"}
			raw, _ = json.Marshal(map[string]any{"content": []any{}, "structuredContent": data})
			if _, err := projectDesktopAudioCapabilities(raw, name); err == nil {
				t.Fatal("external capability schema admitted")
			}
		}
	}
}

func TestMusicCapabilityMediaDeclarations(t *testing.T) {
	const name = "music.production_capabilities"
	data := desktopAudioCapabilityExample(t, name)
	original, err := json.Marshal(map[string]any{"structuredContent": data, "content": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := businessMediaReply(original, name, nil); !ok {
		t.Fatal("gateway rejected original music capability")
	}
	schemas := data["schemas"].(map[string]any)
	for _, declaration := range []string{
		`{"type":"object","properties":{"blob":{"type":"string"}}}`,
		`{"type":"object","allOf":[{"required":["blob"]}]}`,
		`{"type":"object","properties":{"tracks":{"type":"array","items":{"type":"string","format":"binary"}}}}`,
		`{"type":"object","$defs":{"sample":{"type":"string","contentEncoding":"base64"}}}`,
	} {
		schemas["mix.render"] = json.RawMessage(declaration)
		raw, err := json.Marshal(map[string]any{"structuredContent": data, "content": []any{}})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := businessMediaReply(raw, name, nil); ok {
			t.Errorf("gateway admitted %s", declaration)
		}
		if _, err := projectDesktopAudioCapabilities(raw, name); err == nil {
			t.Errorf("desktop admitted %s", declaration)
		}
	}
}

func TestSpeechBudgetRequiresExpandedPin(t *testing.T) {
	regs := desktopAudioRegistrations(t, "https://audio.test/mcp")
	d := DesktopAudio{policy: desktopAudioFixturePolicy(t, regs)}
	s := regs["speech"]
	s.Tools = append(s.Tools, ToolDefinition{Name: "speech.budget", Description: "Quote only", InputSchema: map[string]any{"type": "object"}})
	regs["speech"] = s
	tools, err := d.pinnedAudio(regs, false)
	if err != nil || len(tools) != len(desktopSpeechNames) {
		t.Fatal("old pin changed", err)
	}
	_, _, digest, err := audioDefinitionsFor(regs, false, true)
	if err != nil {
		t.Fatal(err)
	}
	d.policy.Speech.ToolsSHA256 = digest
	tools, err = d.pinnedAudio(regs, false)
	if err != nil || len(tools) != len(desktopSpeechNames)+1 || tools[0].Name != "speech.budget" {
		t.Fatal("expanded pin rejected", err)
	}
}

func TestDesktopAudioBoundaryVerificationAcceptsActualSpeechSchema(t *testing.T) {
	registrations := desktopAudioRegistrations(t, "https://audio.test/mcp")
	response := &clientv3.GetResponse{Header: &pb.ResponseHeader{Revision: 1}}
	for domain, r := range registrations {
		raw, _ := json.Marshal(r)
		if domain == "speech" && len(raw) <= 64<<10 {
			t.Fatal("test no longer covers real large central Schema")
		}
		response.Kvs = append(response.Kvs, &mvccpb.KeyValue{Key: []byte(ServicesPrefix + domain), Value: raw})
	}
	response.Count = int64(len(response.Kvs))
	domains := append(append([]string{}, desktopMusicDomains...), "speech")
	if _, err := verificationCapabilityDigest(response, domains); err != nil {
		t.Fatal("actual audio registry rejected", err)
	}
	response.Kvs[0].Value = append(response.Kvs[0].Value, []byte(strings.Repeat(" ", 256<<10))...)
	if _, err := verificationCapabilityDigest(response, domains); err == nil {
		t.Fatal("unbounded registry entry admitted")
	}
}
