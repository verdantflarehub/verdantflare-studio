package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

var worldOtherNames = strings.Fields("world.job_status world.job_cancel world.job_result world.publish world.register world.get world.list world.commit_status world.grant world.revoke world.analyze world.draft world.review_open world.review_append world.review_status world.stage.open world.stage.status world.stage.control_light world.stage.sequence_lights world.stage.set_camera world.stage.enhancer.set world.stage.record_take world.stage.close world.stage.replay_render world.stage.transfer_director world.stage.replay_status")

func TestWorldBusinessMedia(t *testing.T) {
	worldMediaTestEnv(t)
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": r.Header.Get("X-Request-Id"), "result": map[string]any{"structuredContent": map[string]any{"status": "ok"}}})
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	reg := ServiceRegistration{Domain: "world", Endpoint: peer.URL, Tools: []ToolDefinition{{Name: "world.budget"}}}
	for _, name := range worldOtherNames {
		reg.Tools = append(reg.Tools, ToolDefinition{Name: name})
	}
	g.services["world"] = reg
	tools := g.ListTools()
	if len(tools) != 27 {
		t.Fatal(len(tools))
	}
	var direct, proxy, dynamic, n int
	for _, name := range worldOtherNames {
		for _, key := range strings.Fields("audio_base64 chunk_index source_url upload_id dataUrl content_ref artifact_id bytes original local_path") {
			args := map[string]any{"params": []map[string]string{{key: "private"}}}
			for _, op := range []string{name, "world.budget"} {
				if op != name {
					args = map[string]any{"tool": name, "arguments": args}
				}
				n++
				if _, status, _ := g.CallVerified(t.Context(), op, args, p, ""); status != 400 {
					direct++
				}
				if _, status, _ := g.call(t.Context(), op, args, map[string]string{"X-Request-Id": p.RequestID}); status != 400 {
					proxy++
				}
				if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": op, "arguments": args}); err == nil {
					dynamic++
				}
			}
		}
	}
	t.Logf("cases=%d non400=%d/%d accepted=%d upstream=%d", n, direct, proxy, dynamic, calls.Load())
	if direct+proxy+dynamic != 0 || calls.Load() != 0 {
		t.Fatal("invalid media admission")
	}
}

func TestWorldBusinessReplies(t *testing.T) {
	worldMediaTestEnv(t)
	var leaked, invalid int
	for _, failed := range []bool{false, true} {
		peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": r.Header.Get("X-Request-Id"), "result": map[string]any{"isError": failed, "structuredContent": map[string]any{"status": "kept", "result": map[string]any{"upload_id": "private", "output_preview": "private", "audio_base64": "private", "download_url": "private", "chunk": "private", "artifact_id": "art_private"}}, "content": []any{map[string]string{"type": "text", "text": "private"}}}})
		}))
		g := NewGatewayWithClient(nil)
		for _, name := range worldOtherNames {
			g.services["world"] = ServiceRegistration{Domain: "world", Endpoint: peer.URL, Tools: []ToolDefinition{{Name: name}}}
			var args map[string]any
			if name == "world.job_result" {
				args = map[string]any{"job_id": "one"}
			}
			result, status, err := g.call(t.Context(), name, args, map[string]string{"X-Request-Id": desktopArtifactID()})
			raw, _ := json.Marshal(result)
			if strings.Contains(string(raw), "private") {
				leaked++
			}
			if err != nil || status != 200 || strings.Count(string(raw), "kept") != 2 {
				invalid++
			}
		}
		peer.Close()
	}
	t.Logf("leaked=%d invalid=%d", leaked, invalid)
	if leaked+invalid != 0 {
		t.Fatal("world media projection")
	}
}

func TestWorldBusinessReferences(t *testing.T) {
	for _, name := range worldOtherNames {
		tool := ToolDefinition{Name: name, InputSchema: map[string]any{"oneOf": []any{map[string]any{"properties": map[string]any{"files": map[string]any{"items": map[string]any{"properties": map[string]any{"image_base64": map[string]any{"type": "string"}}}}}}}}}
		if fixedWorldDefinition(tool) || len(SiteTools([]ToolDefinition{tool})) != 0 {
			t.Fatal("legacy schema", name)
		}
	}
	ref := map[string]any{"artifact_id": desktopArtifactID(), "store_id": desktopArtifactID(), "version_id": desktopArtifactID()}
	file := map[string]any{"file_id": desktopArtifactID(), "path": "images/frame.png", "role": "preview", "content_ref": ref}
	manifest := map[string]any{"files": []map[string]any{file}}
	args := map[string]any{"mode": "commit", "manifest": manifest}
	quote := map[string]any{"tool": "world.draft", "arguments": args}
	check := func(want bool) {
		t.Helper()
		if validWorldMediaArguments("world.draft", args) != want || validWorldMediaArguments("world.budget", quote) != want {
			t.Fatal("manifest admission", want)
		}
	}
	check(true)
	if file["path"] == nil || file["content_ref"] == nil || validWorldMediaArguments("world.register", args) {
		t.Fatal("mutated or reused manifest")
	}
	ref["chunk"] = "private"
	check(false)
	delete(ref, "chunk")
	file["path"] = "../outside"
	check(false)
	file["path"] = "images/frame.png"
	for _, name := range []string{"world.draft", "world.get", "world.review_open", "world.job_result"} {
		body, _ := json.Marshal(map[string]any{"structuredContent": map[string]any{"manifest": manifest, "manifest_ref": ref, "size_bytes": 9007199254740993, "body": "review https://example.invalid", "upload_id": "private"}})
		out, ok := businessMediaResult(body, name)
		raw, _ := json.Marshal(out)
		if !ok || strings.Contains(string(raw), "private") || strings.Count(string(raw), ref["version_id"].(string)) != 4 || strings.Count(string(raw), "images/frame.png") != 2 || strings.Count(string(raw), "9007199254740993") != 2 || !strings.Contains(string(raw), "https://example.invalid") {
			t.Fatal(name, string(raw))
		}
	}
	take, _ := json.Marshal(map[string]any{"artifact_id": ref["artifact_id"], "artifact_store_id": ref["store_id"], "artifact_version_id": ref["version_id"], "size_bytes": 123})
	out, ok := businessMediaResult(take, "world.stage.record_take")
	if !ok || len(out) != 4 {
		t.Fatal("take receipt")
	}
	ref["audio_url"] = "private"
	body, _ := json.Marshal(manifest)
	if _, ok := businessMediaResult(body, "world.get"); ok {
		t.Fatal("invalid reference")
	}
}

func TestWorldBusinessDesktopPin(t *testing.T) {
	desktopSplitCredentials(t)
	var calls atomic.Int32
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		imageReply(w, r, json.RawMessage(`{"content":[{"type":"text","text":"private"}],"structuredContent":{"items":[],"bytes":"private","size_bytes":31}}`))
	}))
	defer peer.Close()
	g := &Gateway{httpClient: peer.Client(), services: desktopRegistrations(t)}
	r := g.services["world"]
	r.Endpoint = peer.URL + "/mcp"
	g.services["world"] = r
	d := desktopBuild(t, g, &desktopconnection.CredentialConsumer{}, &desktopconnection.UploadRegistry{})
	args, err := d.arguments("world.list", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	call := func() (any, int, error) {
		return g.callPinned(t.Context(), "world.list", args, map[string]string{"X-Request-Id": desktopArtifactID()}, r.Version, imageDefinitionSHA(d.definitions["world.list"]))
	}
	out, status, err := call()
	raw, _ := json.Marshal(out)
	if err != nil || status != 200 || strings.Contains(string(raw), "private") || strings.Count(string(raw), "size_bytes") != 2 {
		t.Fatal(status, err, string(raw))
	}
	args["upload_id"] = "private"
	if _, status, _ := call(); status != 400 || calls.Load() != 1 {
		t.Fatal("pinned request reached peer", status, calls.Load())
	}
}
