package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProjectH3Start(t *testing.T) {
	const route = "h3-singularity"
	frame := "vfa1_" + desktopArtifactID()
	args := map[string]any{"project_id": "p", "route": route, "mode": "reference_to_video", "image_guidance": "first_frame", "idempotency_key": "key", "prompt": "move",
		"references": map[string]any{"images": []map[string]string{{"purpose": "first_frame", "artifact_id": frame}}}}
	row := map[string]any{"artifact_id": frame, "role": "images", "tag": "<Picture 1>", "purpose": "first_frame", "private": "hidden"}
	data := map[string]any{"reference_mapping": []any{row}, "status": "queued", "task_id": "task", "video_task_id": "task",
		"project_id": "p", "route": route, "request_id": "key", "image_guidance": "first_frame"}
	check := func(name string, failed, want bool) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"isError": failed, "structuredContent": data})
		reply, ok := businessMediaReply(raw, name, args)
		b, _ := json.Marshal(reply)
		if ok != want || strings.Contains(string(b), "hidden") {
			t.Fatalf("%s: %s", name, b)
		}
		obj, _ := reply["structuredContent"].(map[string]any)
		return obj
	}
	for _, name := range []string{"video.create", "video.generate"} {
		check(name, false, true)
		for _, key := range []string{"project_id", "request_id", "route", "image_guidance", "task_id", "video_task_id", "status"} {
			old := data[key]
			data[key] = "different"
			check(name, false, false)
			data[key] = old
		}
		for key := range row {
			if key == "private" {
				continue
			}
			old := row[key]
			row[key] = "different"
			check(name, false, false)
			row[key] = old
		}
		data["error"] = map[string]any{"code": "submission_unconfirmed", "message": "hidden"}
		check(name, false, false)
		result := check(name, true, true)
		if result["task_id"] != "task" || result["request_id"] != "key" || result["status"] != nil || result["error"] == nil {
			t.Fatal(result)
		}
		delete(data, "error")
	}
	data = map[string]any{"status": "validated", "prompt": "move", "image_guidance": "first_frame", "input_digest": "sha256:" + strings.Repeat("a", 64),
		"reference_mapping": []any{row}, "resolved_output": map[string]any{"width": 1344, "height": 768, "frames": 158},
		"runtime_readiness": "operator_managed", "operator_app_id": "video-engine-cluster", "wake_on_task": true}
	image := map[string]any{"width": 1344, "height": 768}
	data["reference_media"] = map[string]any{"images": []any{image}}
	check("video.preflight", false, true)
	image["width"] = 768
	check("video.preflight", false, false)
	image["width"] = 1344
	data["wake_on_task"] = false
	check("video.preflight", false, false)
	for _, name := range []string{"video.preflight", "video.create", "video.generate"} {
		for _, code := range []string{"APP_STOPPED", "project_access_denied", "project_unavailable", "frame_unavailable", "private_failure"} {
			data["error"] = map[string]any{"code": code, "message": "hidden"}
			want := code
			if code == "private_failure" {
				want = "generation_failed"
			}
			result := check(name, true, true)
			failure, _ := result["error"].(map[string]any)
			if len(result) != 1 || len(failure) != 1 || failure["code"] != want {
				t.Fatalf("%s lost rejection %s: %v", name, code, result)
			}
		}
	}
}
