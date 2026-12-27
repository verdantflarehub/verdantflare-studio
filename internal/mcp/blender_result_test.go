package mcp

import (
	"encoding/json"
	"testing"
)

func TestBlenderBridgePayload(t *testing.T) {
	const id = `"01912345-1234-7123-8123-012345678901"`
	const ref = `"store_id":` + id + `,"artifact_id":` + id + `,"version_id":` + id
	for _, tc := range []struct {
		name, text    string
		failed, valid bool
	}{
		{"export", `{"files":[{"project_path":"scene/a.png","content_ref":{` + ref + `}}],"scene_version":9007199254740993}`, false, true},
		{"quota", `{"error":{"data":{"total_bytes":9007199254740993,"reserved_bytes":0}}}`, true, true},
		{"unexpected reference member", `{"content_ref":{` + ref + `,"extra":1}}`, false, false},
		{"bad id", `{"content_ref":{"store_id":"x","artifact_id":` + id + `,"version_id":` + id + `}}`, false, false},
		{"duplicate", `{"data":"x","data":{}}`, true, false},
		{"inline", `{"files":[{"note":"data:image/png;base64,AA=="}]}`, false, false},
		{"url", `{"error":{"data":{"hint":"https://example.invalid"}}}`, true, false},
		{"traversal", `{"path":"../invalid"}`, false, false},
		{"transfer", `{"download_path":"file"}`, false, false},
		{"quota type", `{"total_bytes":[1]}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]any{"isError": tc.failed, "content": []map[string]string{{"type": "text", "text": tc.text}}}
			if tc.valid {
				env["structuredContent"] = json.RawMessage(tc.text)
			}
			raw, _ := json.Marshal(env)
			failed, err := ValidateBlenderBridgeResult(raw)
			if (err == nil) != tc.valid || err == nil && failed != tc.failed {
				t.Fatal(failed, err)
			}
		})
	}
}
