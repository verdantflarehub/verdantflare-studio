package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMotionPreflightProjection(t *testing.T) {
	for _, failed := range []bool{false, true} {
		data := map[string]any{"status": "unavailable", "can_submit": false, "gpu_verified": false, "candidate_recipe": "hmt-14s-v2", "reason": "RECIPE_NOT_READY",
			"source_media":        map[string]any{"frames": 336, "has_audio": true, "native": "art_private"},
			"resolved_output":     map[string]any{"audio_mode": "mute", "width": 576, "fps": map[string]any{"extra": "private"}},
			"fixed_motion_inputs": map[string]any{"source": "art_private"}}
		if failed {
			data["error"] = map[string]any{"code": "INVALID_ARGUMENT", "message": "private"}
		}
		raw, _ := json.Marshal(map[string]any{"isError": failed, "structuredContent": data, "content": []any{"private"}})
		reply, ok := businessMediaResult(raw, "h3motion.preflight")
		encoded, _ := json.Marshal(reply)
		if !ok || strings.Contains(string(encoded), "private") {
			t.Fatal("private preflight data escaped")
		}
		got := reply["structuredContent"].(map[string]any)
		text, _ := json.Marshal(got)
		if reply["content"].([]map[string]string)[0]["text"] != string(text) {
			t.Fatal("text mismatch")
		}
		if failed {
			if got["source_media"] != nil || got["error"].(map[string]any)["code"] != "INVALID_ARGUMENT" {
				t.Fatal("error projection")
			}
		} else if got["can_submit"] != false || got["source_media"].(map[string]any)["frames"] != json.Number("336") || got["resolved_output"].(map[string]any)["audio_mode"] != "mute" {
			t.Fatal("missing preflight details")
		}
	}
}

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
