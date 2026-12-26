package mcp

import (
	"encoding/json"
	"regexp"
)

var proofMime = regexp.MustCompile(`^(image|audio|video)/[a-z0-9.+-]+$`)

// Video returns either a native order summary or a versioned World proof.
// Neither is a file receipt. Project only the fields of the selected format.
func videoExecutionProof(args, reply map[string]any, project string) (map[string]any, bool) {
	proof, ok := reply["execution_proof"].(map[string]any)
	task := videoResultTask(args)
	if !ok || task == "" || reply["error"] != nil {
		return nil, false
	}
	for _, obj := range []map[string]any{args, reply, proof} {
		if v, present := obj["project_id"]; present {
			id, ok := v.(string)
			if !ok || id == "" || project != "" && id != project {
				return nil, false
			}
			project = id
		}
	}
	for _, obj := range []map[string]any{reply, proof} {
		for _, key := range []string{"run_id", "task_id", "video_task_id"} {
			if id, present := obj[key]; present && id != task {
				return nil, false
			}
		}
	}
	if !hasVideoField(proof, "run_id") && !hasVideoField(proof, "schema_version") && !hasVideoField(proof, "service_id") {
		if proof["task_id"] != task {
			return nil, false
		}
		return videoSummary(videoFields(proof, "order_id", "task_id", "input_digest", "status", "sha256")), true
	}
	if proof["schema_version"] != json.Number("1") || proof["service_id"] != "video" || proof["run_id"] != task ||
		project == "" || proof["project_id"] != project || proof["state"] != "succeeded" {
		return nil, false
	}
	out := videoSummary(videoFields(proof, "schema_version", "service_id", "run_id", "project_id", "state", "model_id", "route", "prompt_sha256"))
	params, ok := proof["parameters"].(map[string]any)
	digest, _ := proof["prompt_sha256"].(string)
	if !ok || len(out) != 8 || !telaDigest.MatchString(digest) {
		return nil, false
	}
	public := videoSummary(videoFields(params, "duration_seconds", "aspect_ratio", "quality_profile", "audio_guidance", "image_guidance", "fps", "resolution", "mode"))
	if raw, present := params["image_guides"]; present && raw != nil {
		guides, ok := raw.([]any)
		if !ok || len(guides) == 0 || len(guides) > 8 {
			return nil, false
		}
		rows := make([]map[string]any, 0, len(guides))
		for _, item := range guides {
			row, _ := item.(map[string]any)
			for _, key := range []string{"image_index", "frame_index"} {
				n, _ := row[key].(json.Number)
				if i, err := n.Int64(); err != nil || i < 0 {
					return nil, false
				}
			}
			rows = append(rows, videoFields(row, "image_index", "frame_index"))
		}
		public["image_guides"] = rows
	}
	out["parameters"] = public
	for _, key := range []string{"inputs", "outputs"} {
		list, ok := proof[key].([]any)
		if !ok || key == "outputs" && len(list) != 1 {
			return nil, false
		}
		rows := make([]map[string]any, 0, len(list))
		for _, item := range list {
			row, _ := item.(map[string]any)
			sha, _ := row["sha256"].(string)
			size, _ := row["size"].(json.Number)
			mime, _ := row["mime"].(string)
			if n, err := size.Int64(); err != nil || n <= 0 || !telaDigest.MatchString(sha) || !proofMime.MatchString(mime) {
				return nil, false
			}
			rows = append(rows, videoFields(row, "sha256", "size", "mime"))
		}
		out[key] = rows
	}
	return out, true
}
