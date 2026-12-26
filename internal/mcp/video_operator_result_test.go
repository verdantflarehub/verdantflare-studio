package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOperatorTaskProjection(t *testing.T) {
	main, pair := "vfa1_"+desktopArtifactID(), "vfa1_"+desktopArtifactID()
	for _, name := range strings.Fields("videoh3.generate videoh3.regenerate2k videoh3.interpolate videoh3.depth videoh3.status videoh3.cancel videolipsync.sync videolipsync.status videolipsync.cancel h3motion.transfer h3motion.result h3motion.status h3motion.preview h3motion.cancel h3charswap.swap h3charswap.status h3charswap.cancel") {
		paired := strings.HasPrefix(name, "h3")
		in := map[string]any{"task_id": "one", "project_id": desktopArtifactID(), "status": "succeeded", "artifact_id": main, "output_artifact_id": main,
			"stage_outputs": map[string]any{"generation": "art_private", "postprocess_rife": "art_private"}, "reference_mapping": []any{"private"},
			"download_path": "/private", "media": map[string]any{"frames": 158, "other": "private"}, "output_sha256": strings.Repeat("a", 64)}
		read := func() map[string]any {
			t.Helper()
			raw, _ := json.Marshal(map[string]any{"structuredContent": in, "content": []any{"private"}})
			got, ok := businessMediaResult(raw, name)
			b, _ := json.Marshal(got)
			if !ok || strings.Contains(string(b), "private") {
				t.Fatalf("%s leaked internal fields", name)
			}
			data := got["structuredContent"].(map[string]any)
			encoded, _ := json.Marshal(data)
			if got["content"].([]map[string]string)[0]["text"] != string(encoded) {
				t.Fatal("inconsistent text")
			}
			return data
		}
		if paired {
			in["comparison_artifact_id"] = main
			in["comparison_sha256"] = strings.Repeat("b", 64)
			if out := read(); out["status"] != "unavailable" || out["artifact_id"] != nil {
				t.Fatal("duplicate pair")
			}
			in["comparison_artifact_id"] = pair
		}
		if out := read(); out["artifact_id"] != main || out["output_artifact_id"] != main || paired && out["comparison_artifact_id"] != pair {
			t.Fatal(name, "missing fixed receipt")
		}
		in["archive_pending"] = true
		if out := read(); out["status"] != "archiving" || out["artifact_id"] != nil || out["comparison_artifact_id"] != nil {
			t.Fatal("pending")
		}
		delete(in, "archive_pending")
		in["artifact_id"] = "art_private"
		if out := read(); out["status"] != "unavailable" || out["artifact_id"] != nil {
			t.Fatal("legacy")
		}
	}
}
