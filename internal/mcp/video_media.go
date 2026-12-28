package mcp

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func shotDeliveryTool(name string) bool {
	return name == "video.prepare_first_frame" || name == "video.inspect_result"
}

func validVideoProject(tool ToolDefinition, args map[string]any, header string) bool {
	if shotDeliveryTool(tool.Name) {
		id := textOf(args, "project_id")
		return project.ValidID(id) && (header == "" || header == id)
	}
	if tool.Name != "video.preflight" || HasMediaScope(tool.Name, args) {
		return true
	}
	raw, supplied := args["project_id"]
	if supplied {
		id, ok := raw.(string)
		return ok && project.ValidID(id) && (header == "" || header == id)
	}
	// Legacy registrations may not require a project. A header alone
	// cannot satisfy a required argument on the current Video service.
	switch required := tool.InputSchema["required"].(type) {
	case []any:
		return !slices.Contains(required, any("project_id"))
	case []string:
		return !slices.Contains(required, "project_id")
	}
	return true
}

// A failed call can carry Video's public error, never a usable result.
func shotDeliveryFailure(data map[string]any) bool {
	detail, _ := data["error"].(map[string]any)
	if len(data) != 1 || textOf(detail, "code") == "" {
		return false
	}
	for key, value := range detail {
		switch key {
		case "code", "message", "source":
			if _, ok := value.(string); !ok {
				return false
			}
		case "retryable", "accepted":
			if _, ok := value.(bool); !ok {
				return false
			}
		case "http_status":
			if frameNumber(value) < 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func positiveMeasurement(value any) bool {
	number, _ := value.(json.Number)
	n, err := number.Float64()
	return err == nil && n > 0 && !math.IsInf(n, 0)
}

// Inspection is a technical read. A missing stream list is not evidence
// of silence, and the complete-decode flag alone cannot describe a clip.
func inspectedMedia(media map[string]any) bool {
	audio, known := media["has_audio"].(bool)
	tracks, listed := media["audio_streams"].([]any)
	if !known || !listed || audio != (len(tracks) > 0) || media["decoded"] != true || media["complete_decode_verified"] != true ||
		!projectTransferSHA(textOf(media, "sha256")) || frameNumber(media["size"]) <= 0 ||
		frameNumber(media["width"]) <= 0 || frameNumber(media["height"]) <= 0 || frameNumber(media["frames"]) <= 0 {
		return false
	}
	if !positiveMeasurement(media["duration_seconds"]) || !positiveMeasurement(media["fps"]) {
		return false
	}
	if duration, ok := media["video_duration_seconds"]; ok && !positiveMeasurement(duration) {
		return false
	}
	seen := make(map[int]bool, len(tracks))
	for _, item := range tracks {
		track, _ := item.(map[string]any)
		if raw, ok := track["index"]; ok {
			index := frameNumber(raw)
			if index < 0 || seen[index] {
				return false
			}
			seen[index] = true
		}
		if _, ok := track["codec"]; ok && textOf(track, "codec") == "" {
			return false
		}
		if duration, ok := track["duration_seconds"]; ok && !positiveMeasurement(duration) {
			return false
		}
		if frameNumber(track["channels"]) <= 0 || frameNumber(track["sample_rate"]) <= 0 || frameNumber(track["decoded_frames"]) <= 0 {
			return false
		}
	}
	return true
}

// The same source image can be reused for several different requests.
// Compare the requested values, not the rounded canvas or rendered duration.
func matchesFrameSpec(args, data map[string]any) bool {
	for _, key := range []string{"route", "model", "quality_profile"} {
		if textOf(args, key) == "" || args[key] != data[key] {
			return false
		}
	}
	out, _ := data["resolved_output"].(map[string]any)
	seconds := frameNumber(args["duration_seconds"])
	return data["image_guidance"] == "first_frame" && seconds > 0 && seconds == frameNumber(out["requested_seconds"]) &&
		textOf(args, "aspect_ratio") != "" && out["requested_aspect_ratio"] == args["aspect_ratio"] &&
		frameNumber(out["width"]) > 0 && frameNumber(out["height"]) > 0
}

// Use Video's image pixel limit before multiplying dimensions.
func validFrameSize(w, h int) bool {
	return w > 0 && h > 0 && w <= (16<<20)/h
}

// Check each choice against the same oriented source. Margins alone can
// describe a perfectly centered but stretched image.
func validFrameOption(fit string, option map[string]any, sw, sh, tw, th int) bool {
	size, _ := option["resized"].([]any)
	if len(size) != 2 {
		return false
	}
	w, h := frameNumber(size[0]), frameNumber(size[1])
	if !validFrameSize(w, h) {
		return false
	}
	if int64(sw)*int64(th) == int64(sh)*int64(tw) {
		mode := "resize"
		if sw == tw && sh == th {
			mode = "reuse"
		}
		return fit == mode && w == tw && h == th
	}
	x, y := float64(tw)/float64(sw), float64(th)/float64(sh)
	scale := min(x, y)
	dx, dy := tw-w, th-h
	if fit == "center_crop" {
		scale = max(x, y)
		dx, dy = -dx, -dy
	} else if fit != "pad" {
		return false
	}
	// Video rounds both scaled dimensions to nearest, ties to even.
	if float64(w) != math.RoundToEven(float64(sw)*scale) || float64(h) != math.RoundToEven(float64(sh)*scale) {
		return false
	}
	return dx >= 0 && dy >= 0 && frameNumber(option["left"]) == dx/2 && frameNumber(option["right"]) == dx-dx/2 &&
		frameNumber(option["top"]) == dy/2 && frameNumber(option["bottom"]) == dy-dy/2
}

// Validate after transport cleanup. A proposed crop is not a usable frame,
// and an inspection only describes the exact task and version requested.
func matchesShotDelivery(name string, args, data map[string]any) bool {
	pid, fixed := textOf(args, "project_id"), textOf(args, "artifact_id")
	if !project.ValidID(pid) || data["project_id"] != pid || !validMediaID(fixed) || data["error"] != nil {
		return false
	}
	if name == "video.inspect_result" {
		task := textOf(args, "task_id")
		media, _ := data["media"].(map[string]any)
		return videoTaskID.MatchString(task) && data["task_id"] == task && data["artifact_id"] == fixed &&
			data["status"] == "inspected" && data["scope"] == "technical_only" && inspectedMedia(media)
	}
	source, plan := textOf(args, "source_sha256"), textOf(data, "plan_digest")
	if data["source_artifact_id"] != fixed || !projectTransferSHA(source) || data["source_sha256"] != source || !projectTransferSHA(plan) || !matchesFrameSpec(args, data) {
		return false
	}
	output, hash := textOf(data, "artifact_id"), textOf(data, "sha256")
	fit := textOf(args, "fit")
	auto := fit == "" || fit == "auto"
	if auto && (textOf(args, "decision_ref") != "" || textOf(args, "plan_digest") != "") {
		return false
	}
	options, _ := data["options"].(map[string]any)
	canvas, _ := data["resolved_output"].(map[string]any)
	size, _ := data["source_size"].([]any)
	if len(size) != 2 {
		return false
	}
	sw, sh := frameNumber(size[0]), frameNumber(size[1])
	tw, th := frameNumber(canvas["width"]), frameNumber(canvas["height"])
	if !validFrameSize(sw, sh) || !validFrameSize(tw, th) {
		return false
	}
	for name, raw := range options {
		option, _ := raw.(map[string]any)
		if !validFrameOption(name, option, sw, sh, tw, th) {
			return false
		}
	}
	if data["status"] == "decision_required" {
		for _, key := range []string{"artifact_id", "sha256", "size", "derivation_id", "decision_ref", "fit"} {
			if data[key] != nil {
				return false
			}
		}
		return auto && len(options) > 0 && options["reuse"] == nil && options["resize"] == nil
	}
	if data["status"] != "ready" || !validMediaID(output) || !projectTransferSHA(hash) || frameNumber(data["size"]) <= 0 ||
		options[textOf(data, "fit")] == nil || output != fixed && textOf(data, "derivation_id") == "" {
		return false
	}
	if auto {
		return data["fit"] == "reuse" && output == fixed && hash == source || data["fit"] == "resize" && output != fixed
	}
	decision := textOf(args, "decision_ref")
	return (fit == "pad" || fit == "center_crop") && data["fit"] == fit && output != fixed &&
		args["plan_digest"] == plan && decision != "" && data["decision_ref"] == decision
}

func legacyVideoImport(name string) bool {
	switch name {
	case "video.import", "video.import_prepare", "video.import_chunk", "video.import_status", "video.import_commit":
		return true
	}
	return false
}

// The shared reference schema allows arbitrary string fields. An explicit
// frame still needs its own fixed ID, even inside a budget request.
func validExplicitVideoFrames(refs map[string]any) bool {
	images, _ := refs["images"].([]any)
	var first, last bool
	for _, item := range images {
		frame, _ := item.(map[string]any)
		switch frame["purpose"] {
		case "first_frame":
			if first {
				return false
			}
			first = true
		case "last_frame":
			if last {
				return false
			}
			last = true
		default:
			continue
		}
		id, _ := frame["artifact_id"].(string)
		if !validMediaID(id) {
			return false
		}
	}
	return !last || first
}

func validVideoArguments(name string, args map[string]any) bool {
	if name == "h3motion.result" && !validResultLocator(args, "task_id") {
		return false
	}
	if videoFileTool(name) && name != "video.result" {
		task, _ := args["video_task_id"].(string)
		return len(args) == 1 && videoTaskID.MatchString(task)
	}
	switch name {
	case "video.shot_preview", "video.shot_generate":
		return validBusinessMedia(args, "video-shot")
	case "video.budget":
		if args["tool"] == "video.shot_generate" || args["tool"] == "video.shot_preview" {
			return validBusinessMedia(args, "video-shot")
		}
	}
	if name == "video.result" {
		if raw, present := args["execution_proof_only"]; present {
			if proof, ok := raw.(bool); !ok || proof && videoResultTask(args) == "" {
				return false
			}
		}
		for key := range args {
			switch key {
			case "task_id", "video_task_id", "execution_proof_only", "scope", "project_id":
			default:
				return false
			}
		}
	}
	return !videoMediaTool(name) || validBusinessMedia(args, "video")
}

func videoMediaTool(name string) bool {
	domain, _, _ := strings.Cut(name, ".")
	switch domain {
	case "video", "videoh3", "h3charswap", "h3motion", "videolipsync":
		return true
	}
	return false
}

func videoFileTool(name string) bool {
	switch name {
	case "video.result", "video.depth.result", "video.interpolate.result", "video.regenerate_2k.result",
		"video.lipsync.result", "video.lipsync.preview", "video.character_swap.result", "video.character_swap.preview", "video.motion_transfer.preview",
		"video.sr.result", "video.sr.preview", "video.h3.latent.upscale.result", "video.h3.latent.upscale.preview",
		"video.depth.preview", "video.interpolate.preview", "video.regenerate_2k.preview":
		return true
	}
	return false
}

func videoReadTool(name string) bool {
	switch name {
	case "video.status", "video.cancel", "video.list":
		return true
	}
	return videoFileTool(name)
}

// Older peers can duplicate private transport data in the text reply.
// Rebuild both representations from the same public task or proof.
func videoReadResult(name string, args map[string]any, projectID string, raw json.RawMessage) (json.RawMessage, bool) {
	var reply struct {
		Structured map[string]any `json:"structuredContent"`
		IsError    bool           `json:"isError"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&reply) != nil {
		return nil, false
	}
	if reply.Structured == nil && !reply.IsError {
		return nil, false
	}
	statusMedia := false
	if name == "video.status" && !reply.IsError {
		raw := reply.Structured
		if hasVideoField(raw, "task_id") || hasVideoField(raw, "video_task_id") {
			if !matchesVideoStatus(args, raw, projectID) {
				return nil, false
			}
			pid, _ := raw["project_id"].(string)
			statusMedia = pid != "" && (raw["error"] == nil || raw["error"] == "")
		}
	}
	data := projectVideoSummary(reply.Structured, name != "video.status" || statusMedia)
	if name == "video.status" && reply.IsError {
		data = videoFields(data, "error")
	}
	if statusMedia && projectID != "" && matchesHistoryTask(args, data, projectID) {
		if refs := videoHistoryImages(reply.Structured["reference_mapping"]); len(refs) > 0 {
			data["reference_mapping"] = refs
		}
	}
	if videoFileTool(name) {
		switch {
		case reply.IsError:
			data = map[string]any{"error": data["error"]}
		case name == "video.result" && args["execution_proof_only"] == true:
			proof, ok := videoExecutionProof(args, reply.Structured, projectID)
			if !ok {
				return nil, false
			}
			data = map[string]any{"execution_proof": proof}
		case data["status"] == "succeeded":
			var ok bool
			data, ok = fixedVideoResult(name, args, reply.Structured, projectID)
			if !ok {
				return nil, false
			}
		default:
			switch data["status"] {
			case "queued", "pending", "running", "processing", "failed", "cancelled":
				data = videoFields(data, "status", "task_id", "video_task_id", "project_id", "error")
			default:
				return nil, false
			}
		}
	}
	if reply.IsError && data["error"] == nil {
		data["error"] = map[string]any{"code": "video_error"}
	}
	if !cleanVideoReceipt(data) {
		return nil, false
	}
	text, _ := json.Marshal(data)
	out, err := json.Marshal(map[string]any{"structuredContent": data, "content": []any{map[string]string{"type": "text", "text": string(text)}}, "isError": reply.IsError})
	return out, err == nil
}

// Only presentation fields are dispensable. Never detach a task from its
// project or submission key to turn a malformed receipt into a success.
func cleanVideoReceipt(data map[string]any) bool {
	for key, value := range data {
		switch v := value.(type) {
		case string:
			if imageTransport.MatchString(v) {
				switch key {
				case "title", "label", "delivery", "collection", "video_codec":
					delete(data, key)
				default:
					return false
				}
			}
		case map[string]any:
			if !cleanVideoReceipt(v) {
				return false
			}
		case []any:
			for _, item := range v {
				if row, ok := item.(map[string]any); !ok || !cleanVideoReceipt(row) {
					return false
				}
			}
		}
	}
	return true
}

// Legacy status replies can report progress without identifying the task.
// Once an ID is present it can drive the next result lookup, even without media.
func matchesVideoStatus(args, data map[string]any, pid string) bool {
	task := videoResultTask(data)
	project, _ := data["project_id"].(string)
	if task == "" || pid != "" && project != pid ||
		hasVideoField(args, "project_id") && args["project_id"] != project {
		return false
	}
	if hasVideoField(args, "task_id") || hasVideoField(args, "video_task_id") {
		return task == videoResultTask(args)
	}
	key, _ := args["idempotency_key"].(string)
	if project == "" || strings.TrimSpace(key) == "" {
		return false
	}
	if hasVideoField(data, "idempotency_key") && data["idempotency_key"] != "" {
		return data["idempotency_key"] == key
	}
	return data["request_id"] == key
}

func hasVideoField(data map[string]any, key string) bool {
	_, ok := data[key]
	return ok
}

func videoResultTask(args map[string]any) string {
	var task string
	for _, key := range []string{"task_id", "video_task_id"} {
		if raw, present := args[key]; present {
			id, ok := raw.(string)
			if !ok || id != "" && (!videoTaskID.MatchString(id) || task != "" && task != id) {
				return ""
			}
			if id != "" {
				task = id
			}
		}
	}
	return task
}

func videoFields(data map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, key := range keys {
		if value, ok := data[key]; ok {
			out[key] = value
		}
	}
	return out
}

var pairedVideoTask = regexp.MustCompile("^(hcs|hmt)-[0-9]{14}-[0-9]{4,}$")

func fixedVideoResult(name string, args, data map[string]any, projectID string) (map[string]any, bool) {
	task, _ := args["video_task_id"].(string)
	if task == "" {
		task, _ = args["task_id"].(string)
	}
	role := ""
	if pairedVideoTask.MatchString(task) {
		role = "comparison"
		if strings.HasPrefix(task, "hcs-") {
			role = "preview"
		}
	}
	standalone := name == "video.character_swap.preview" || name == "video.motion_transfer.preview"
	switch name {
	case "video.character_swap.preview", "video.character_swap.result":
		if role != "preview" {
			return nil, false
		}
	case "video.motion_transfer.preview":
		if role != "comparison" {
			return nil, false
		}
	case "video.result":
	default:
		if role != "" {
			return nil, false
		}
	}
	for _, kind := range []string{"preview", "comparison"} {
		_, id := data[kind+"_artifact_id"]
		_, meta := data[kind+"_media"]
		if id != (role == kind) || meta != (role == kind && !standalone) {
			return nil, false
		}
	}
	// A preview-only receipt uses the role-specific ID and the common media
	// field. Normalize only for task validation, never promote it to a film.
	if standalone {
		if _, ok := data["artifact_id"]; ok {
			return nil, false
		}
		if _, ok := data["output_artifact_id"]; ok {
			return nil, false
		}
		data = videoFields(data, "task_id", "video_task_id", "project_id", "status", "error", "media", role+"_artifact_id")
		data["artifact_id"] = data[role+"_artifact_id"]
	}
	fixed, _ := data["artifact_id"].(string)
	project, _ := data["project_id"].(string)
	requested, _ := args["project_id"].(string)
	if directVideoTask(args, data) == "" || !validMediaID(fixed) || project == "" ||
		(projectID != "" && project != projectID) || (requested != "" && requested != project) {
		return nil, false
	}
	if output, present := data["output_artifact_id"]; present && output != fixed {
		return nil, false
	}
	media, ok := fixedVideoMedia(data["media"])
	if !ok {
		return nil, false
	}
	out := videoSummary(videoFields(data, "task_id", "video_task_id", "project_id", "order_id", "service", "route", "status", "artifact_id", "output_artifact_id"))
	out["media"] = media
	if standalone {
		delete(out, "artifact_id")
		out[role+"_artifact_id"] = fixed
	} else if role != "" {
		id, _ := data[role+"_artifact_id"].(string)
		aux, valid := fixedVideoMedia(data[role+"_media"])
		if !validMediaID(id) || id == fixed || !valid {
			return nil, false
		}
		out[role+"_artifact_id"] = id
		out[role+"_media"] = aux
	}
	return out, true
}

func fixedVideoMedia(value any) (map[string]any, bool) {
	media, _ := value.(map[string]any)
	digest, _ := media["sha256"].(string)
	mime, _ := media["mime"].(string)
	size, _ := media["size"].(json.Number)
	n, err := size.Int64()
	if err != nil || n <= 0 || !telaDigest.MatchString(digest) || (mime != "video/mp4" && mime != "video/webm") {
		return nil, false
	}
	return videoSummary(videoFields(media, "sha256", "size", "mime", "width", "height", "duration_ms", "frames", "frame_rate", "video_codec")), true
}

func videoSummary(data map[string]any) map[string]any {
	return projectVideoSummary(data, true)
}

func projectVideoSummary(data map[string]any, includeMediaIDs bool) map[string]any {
	out := map[string]any{}
	for key, value := range data {
		switch key {
		case "artifact_id", "output_artifact_id":
			if id, ok := value.(string); includeMediaIDs && ok && validMediaID(id) {
				out[key] = id
			}
		case "delivery", "collection":
			if s, ok := value.(string); ok {
				out[key] = s
				continue
			}
			fallthrough
		case "order", "error", "media", "parameters":
			if obj, ok := value.(map[string]any); ok {
				out[key] = projectVideoSummary(obj, includeMediaIDs)
			}
		case "tasks", "orders", "outputs", "inputs", "image_guides":
			if rows, ok := value.([]any); ok {
				items := []any{}
				for _, item := range rows {
					if obj, ok := item.(map[string]any); ok {
						items = append(items, projectVideoSummary(obj, includeMediaIDs))
					}
				}
				out[key] = items
			}
		case "task_id", "video_task_id", "project_id", "order_id", "status", "service", "route",
			"runtime_route", "stage", "created_at", "updated_at", "needs_attention", "progress", "request_id", "idempotency_key",
			"title", "operator_app_id", "canonical_tool", "image_guidance", "input_digest", "cancellation", "acceptance", "generation",
			"validation", "integrity", "output_id", "output_count",
			"stored_count", "readable_count", "validated_count", "recovery_count", "mismatch_count", "total", "offset", "limit",
			"code", "retryable", "sha256", "size", "mime", "width", "height", "duration_ms",
			"frames", "frame_rate", "video_codec", "schema_version", "service_id", "run_id", "state",
			"model_id", "prompt_sha256", "duration_seconds", "aspect_ratio", "quality_profile", "audio_guidance", "fps",
			"resolution", "mode", "purpose", "label":
			switch value.(type) {
			case string, json.Number, bool:
				out[key] = value
			}
		}
	}
	return out
}

// Preserve image positions or omit the whole mapping. Never promote arbitrary
// operator fields or a mapping from another task into a selectable reference.
func videoHistoryImages(value any) []map[string]string {
	rows, ok := value.([]any)
	if !ok || len(rows) > 9 {
		return nil
	}
	var out []map[string]string
	for _, entry := range rows {
		r, _ := entry.(map[string]any)
		id, _ := r["artifact_id"].(string)
		sha, _ := r["sha256"].(string)
		if r["role"] != "images" || !validMediaID(id) || !projectTransferSHA(sha) {
			return nil
		}
		out = append(out, map[string]string{"role": "images", "artifact_id": id, "sha256": sha})
	}
	return out
}

func matchesHistoryTask(args, data map[string]any, pid string) bool {
	task, _ := data["task_id"].(string)
	if !videoReferenceTask.MatchString(task) || data["video_task_id"] != task || args["task_id"] != task && args["video_task_id"] != task {
		return false
	}
	for _, key := range []string{"task_id", "video_task_id"} {
		if v, ok := args[key]; ok && v != task {
			return false
		}
	}
	requested, ok := args["project_id"]
	return !ok || requested == pid
}
