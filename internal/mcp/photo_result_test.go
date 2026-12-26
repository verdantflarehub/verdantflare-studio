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

func TestPhotoOperationGateway(t *testing.T) {
	const name = "photocraft.operation.get"
	op := "pcop_" + strings.Repeat("a", 32)
	pid, req := desktopArtifactID(), desktopArtifactID()
	hidden := "/private/path"
	files := map[string]any{}
	for slot, filename := range map[string]string{"png": "result.png", "psd": "result.psd", "comparison_ab": "comparison_ab.png"} {
		mime := "image/png"
		if slot == "psd" {
			mime = "image/vnd.adobe.photoshop"
		}
		files[slot] = map[string]any{"filename": filename, "mime": mime, "sha256": strings.Repeat("d", 64), "bytes": 321, "artifact_id": "vfa1_" + desktopArtifactID(), "path": hidden}
	}
	result := map[string]any{"project_id": pid, "new_revision_id": desktopArtifactID(), "artifacts": files,
		"layers":  []any{map[string]any{"name": "高光", "visible": true, "path": hidden}},
		"metrics": map[string]any{"warp": map[string]any{"affected_pixels": 51, "dump": hidden}}}
	data := map[string]any{"operation_id": op, "tool_name": "photocraft.color_grade", "project_id": pid, "state": "completed", "queue_state": "done", "result": result,
		"provenance": map[string]any{"source_project_id": pid, "source_file_id": hidden, "source_artifact_id": "vfa1_" + desktopArtifactID()}}
	envelope := map[string]any{"structuredContent": data, "isError": false, "content": hidden, "result": hidden}
	// Freeze each response before dispatch to keep the handler independent of later mutations.
	var body atomic.Value
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body.Load().([]byte)) }))
	defer peer.Close()
	t.Setenv("STUDIO_PHOTOCRAFT_TOKEN", "internal")
	g := NewGatewayWithClient(nil)
	g.services["photocraft"] = ServiceRegistration{Domain: "photocraft", Endpoint: peer.URL, Tools: []ToolDefinition{{Name: name}}}
	args := map[string]any{"operation_id": op}
	headers := map[string]string{"X-Project-Id": pid, "X-Request-Id": req, "X-User-Id": desktopArtifactID(), "X-Organization-Id": desktopArtifactID()}
	check := func(want int) string {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req, "result": envelope})
		body.Store(b)
		got, status, err := g.call(t.Context(), name, args, headers)
		if status != want {
			t.Fatalf("status %d want %d: %v", status, want, err)
		}
		raw, _ := json.Marshal(got)
		if strings.Contains(string(raw), hidden) {
			t.Fatal("private fields escaped")
		}
		if status == 200 {
			var reply map[string]any
			if json.Unmarshal(raw, &reply) != nil {
				t.Fatal("missing reply")
			}
			text := reply["content"].([]any)[0].(map[string]any)["text"]
			structured, _ := json.Marshal(reply["structuredContent"])
			delete(reply, "structuredContent")
			delete(reply, "content")
			delete(reply, "isError")
			top, _ := json.Marshal(reply)
			if string(top) != string(structured) || text != string(top) {
				t.Fatal("inconsistent receipt")
			}
			return string(top)
		}
		return ""
	}
	got := check(200)
	p := project.Principal{SubjectID: headers["X-User-Id"], OrganizationID: headers["X-Organization-Id"], RequestID: req}
	if _, status, err := g.CallVerified(t.Context(), name, args, p, ""); status != 200 || err != nil {
		t.Fatal("lookup with no project header", status, err)
	}
	headers["X-Request-Id"] = desktopArtifactID()
	check(502)
	headers["X-Request-Id"] = req
	for _, field := range []string{"result.psd", "comparison_ab.png", "高光", "affected_pixels", "\"bytes\":321"} {
		if !strings.Contains(got, field) {
			t.Fatal(field)
		}
	}
	headers["X-Project-Id"] = desktopArtifactID()
	check(502)
	headers["X-Project-Id"] = pid
	args["operation_id"] = "pcop_" + strings.Repeat("b", 32)
	check(502)
	args["operation_id"] = op
	result["project_id"] = desktopArtifactID()
	check(502)
	result["project_id"] = pid
	file := files["png"].(map[string]any)
	for k, v := range map[string]any{"sha256": "short", "bytes": -1, "mime": "video/mp4", "filename": hidden, "artifact_id": desktopArtifactID()} {
		old := file[k]
		file[k] = v
		check(502)
		file[k] = old
	}
	data["state"] = "retryable"
	if got := check(200); strings.Contains(got, "result.png") || !strings.Contains(got, "retryable") {
		t.Fatal("unfinished delivery")
	}
	data["state"] = "completed"
	for _, v := range files {
		f := v.(map[string]any)
		f["store_id"], f["artifact_id"], f["version_id"] = desktopArtifactID(), desktopArtifactID(), desktopArtifactID()
	}
	if got := check(200); !strings.Contains(got, op) || !strings.Contains(got, "\"artifacts\":{}") || strings.Contains(got, "version_id") {
		t.Fatal("legacy operation")
	}
	envelope["isError"] = true
	envelope["structuredContent"] = map[string]any{"error": map[string]any{"code": "OPERATION_NOT_FOUND", "message": hidden, "details": hidden, "http_status": 404}}
	if got := check(200); !strings.Contains(got, "OPERATION_NOT_FOUND") {
		t.Fatal("missing code")
	}
}

func TestPhotoInspect(t *testing.T) {
	doc := map[string]any{"width": 500, "height": 600, "depth": 8, "mode": "RGB", "source_sha256": strings.Repeat("d", 64),
		"layers": []any{map[string]any{"name": "Portrait", "kind": "pixel", "id": 1, "visible": true, "path": "/private"}}}
	b, _ := json.Marshal(map[string]any{"isError": false, "structuredContent": doc, "content": "/private"})
	out, ok := businessMediaReply(b, "photocraft.document.inspect", nil)
	raw, _ := json.Marshal(out)
	if !ok || !strings.Contains(string(raw), "Portrait") || strings.Contains(string(raw), "/private") {
		t.Fatal("inspect projection")
	}
}
