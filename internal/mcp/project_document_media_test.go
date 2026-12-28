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

func TestProjectDocumentTransport(t *testing.T) {
	worldMediaTestEnv(t)
	var count atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count.Add(1); w.WriteHeader(502) }))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	type obj = map[string]any
	var tools []ToolDefinition
	for _, name := range []string{"project.create", "project.commit", "project.open", "project.list", "project.crew_task", "project.review_append"} {
		tools = append(tools, ToolDefinition{Name: name, InputSchema: obj{"type": "object"}})
	}
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: peer.URL, Tools: tools}
	reject := func(name string, args obj) {
		t.Helper()
		if _, _, _, e := UnwrapInvocation(tools, obj{"name": name, "arguments": args}); e == nil {
			t.Error(name, "unwrapped")
		}
		if _, status, _ := g.call(t.Context(), name, args, nil); status != 400 {
			t.Error(name, "proxy", status)
		}
		if _, status, _ := g.CallVerified(t.Context(), name, args, p, ""); status != 400 {
			t.Error(name, "direct", status)
		}
	}
	for _, name := range []string{"project.commit", "project.revision.commit"} {
		declaration := ToolDefinition{Name: name, InputSchema: obj{"properties": obj{"changes": obj{"properties": obj{"upsert_files": obj{"items": obj{"properties": obj{"path": obj{"type": "string"}, "content_ref": obj{"type": "object"}}}}}}}}}
		if !fixedBusinessDefinition(declaration) {
			t.Error("document declaration rejected", name)
		}
	}
	for _, tool := range tools {
		for _, k := range []string{"input_stream", "output_stream", "audioBytes", "download_url", "chunk_index", "content_ref", "return_file"} {
			reject(tool.Name, obj{k: []int{1, 2}})
			bad := ToolDefinition{Name: tool.Name, InputSchema: obj{"allOf": []any{obj{"required": []any{k}}}}}
			if fixedBusinessDefinition(bad) {
				t.Error("unsafe declaration", tool.Name, k)
			}
		}
	}
	const fixed = "vfa1_" + shotAttempt
	hash := strings.Repeat("a", 64)
	update := func(item obj) obj { return obj{"project_id": shotProject, "changes": obj{"upsert_files": []obj{item}}} }
	ref := obj{"store_id": shotProject, "artifact_id": shotAttempt, "version_id": shotAttempt}
	for _, item := range []obj{
		{"path": "../local.wav", "text": "x", "mime": "text/plain"}, {"path": "https://example.invalid/file", "text": "x", "mime": "text/plain"},
		{"text": "AA==", "mime": "audio/wav"}, {"text": "abc", "mime": "image/png"}, {"text": "abc", "mime": "video/mp4"},
		{"text": "x", "mime": "text/plain", "content_ref": ref}, {"text": "x", "mime": "text/plain", "role": "audio"},
		{"artifact_id": fixed, "sha256": hash, "text": "text"}, {"artifact_id": fixed, "sha256": hash, "content_ref": ref},
		{"artifact_id": fixed, "sha256": hash, "mime": "audio/wav"}, {"artifact_id": shotAttempt, "sha256": hash},
		{"artifact_id": fixed}, {"sha256": hash}, {"text": "data:audio/wav;base64,AA==", "mime": "text/plain"},
		{"role": "image", "content_ref": ref}, {"role": "video", "content_ref": ref}, {"role": "audio", "content_ref": ref},
		{"content_ref": obj{"store_id": shotProject, "artifact_id": shotAttempt, "version_id": shotAttempt, "bytes": []int{1}}},
	} {
		reject("project.commit", update(item))
	}
	reject("project.create", obj{"entry_path": "C:/x.md"})
	reject("project.commit", obj{"manifest": obj{"extensions": obj{"app.notes": obj{"type": "image", "data": "AA=="}}}})
	reject("project.crew_task", obj{"submission": obj{"file": obj{"audio_bytes": []int{1, 2}}}})
	if validProjectArguments("project.budget", obj{"tool": "project.revision.commit", "arguments": update(obj{"chunk_index": 1})}) {
		t.Fatal("quoted media transfer")
	}
	if !validProjectArguments("project.budget", obj{"tool": "project.revision.commit", "arguments": update(obj{"path": "media/frame.png", "artifact_id": fixed, "sha256": hash})}) {
		t.Fatal("quoted fixed reference")
	}
	d := Desktop{definitions: map[string]ToolDefinition{"project.open": {Name: "project.open", InputSchema: obj{"properties": obj{"audio_bytes": obj{"type": "string"}}}}}}
	if d.admitted("project.open") {
		t.Fatal("desktop exposed a transfer field")
	}
	if count.Load() != 0 {
		t.Fatal("upstream called", count.Load())
	}
	for name, cases := range map[string][]obj{
		"project.create": {{"entry_path": "docs/brief.md", "entry_text": "See https://example.invalid for notes."}},
		"project.commit": {
			update(obj{"role": "image", "path": "images/frame.png", "artifact_id": fixed, "sha256": hash}),
			update(obj{"role": "report", "path": "docs/notes.pdf", "content_ref": ref}),
			update(obj{"role": "notes", "path": "docs/notes.md", "text": "Notes", "mime": "text/markdown"}),
			{"manifest": obj{"files": []obj{{"path": "audio/old.wav", "role": "audio", "content_ref": ref}}, "extensions": obj{"app.notes": obj{"data": "draft"}}}},
		},
		"project.crew_task": {{"submission": obj{"file": obj{"file_id": shotProject, "version_id": shotAttempt}}}},
	} {
		for _, args := range cases {
			if !validProjectArguments(name, args) {
				t.Error("valid fields rejected", name, args)
			}
		}
	}
}

func TestProjectDocumentReply(t *testing.T) {
	for _, failed := range []bool{false, true} {
		reply := func(data string) (string, bool) {
			raw := json.RawMessage(fmt.Sprintf(`{"structuredContent":%s,"isError":%t,"content":[{"type":"image","data":"private"}],"extra":"private"}`, data, failed))
			result, ok := businessMediaReply(raw, "project.open", nil)
			b, _ := json.Marshal(result)
			return string(b), ok
		}
		valid := fmt.Sprintf(`{"manifest":{"files":[{"path":"docs/file.md","content_ref":{"store_id":%q,"artifact_id":%q,"version_id":%q}}],"extensions":{"app.notes":{"size_bytes":9007199254740993,"data":null}}}}`, shotProject, shotProject, shotAttempt)
		out, ok := reply(valid)
		if !ok || strings.Contains(out, "private") || strings.Count(out, "9007199254740993") != 2 || !strings.Contains(out, shotAttempt) || !strings.Contains(out, fmt.Sprintf(`"isError":%t`, failed)) {
			t.Fatal("manifest or error lost", out)
		}
		for _, bad := range []string{`{"details":{"content_ref":"not-a-reference"}}`, `{"content_ref":{"store_id":"missing"}}`, `{"items":[{"audio_bytes":[1]}]}`, `{"extras":{"download_url":"private"}}`, `{"path":"https://example.invalid/file"}`, `{"message":"data:audio/wav;base64,AA=="}`, `{"output_stream":true}`, `{"content":[{"type":"image","data":"AA=="}]}`} {
			if _, ok := reply(bad); ok {
				t.Error("unsafe reply", bad)
			}
		}
	}
}
