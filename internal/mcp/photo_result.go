package mcp

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

var (
	photoOperationID = regexp.MustCompile("^pcop_[0-9a-f]{32}$")
	photoDigest      = regexp.MustCompile("^[0-9a-f]{64}$")
	photoErrorCode   = regexp.MustCompile("^[A-Z][A-Z0-9_]{0,79}$")
)

func photoScopeMatches(reply map[string]any, header string, status int) bool {
	if reply["isError"] == true {
		return true
	}
	return status >= 200 && status < 300 && (header == "" || reply["project_id"] == nil || reply["project_id"] == header)
}

// Never relay the provider's extra top-level fields or its independent text copy.
func photoReply(name string, args, envelope map[string]any) (map[string]any, bool) {
	failed, ok := envelope["isError"].(bool)
	data, _ := envelope["structuredContent"].(map[string]any)
	if !ok || data == nil {
		return nil, false
	}
	switch {
	case failed:
		e := photoFailure(data["error"])
		if e == nil {
			return nil, false
		}
		data = map[string]any{"error": e}
	case name == "photocraft.budget":
		if !photoQuote(data, args) {
			return nil, false
		}
	case name == "photocraft.document.inspect":
		if !photoDigest.MatchString(photoString(data["source_sha256"])) || !photoLayers(data, "layers") {
			return nil, false
		}
		photoFields(data, "width height depth mode source_sha256 layers")
	default:
		if !photoOperation(name, args, data) {
			return nil, false
		}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, false
	}
	out := maps.Clone(data)
	out["isError"], out["structuredContent"] = failed, data
	out["content"] = []map[string]string{{"type": "text", "text": string(raw)}}
	return out, true
}

func photoString(v any) string { s, _ := v.(string); return s }

func photoFailure(v any) map[string]any {
	e, _ := v.(map[string]any)
	if !photoErrorCode.MatchString(photoString(e["code"])) {
		return nil
	}
	out := map[string]any{"code": e["code"]}
	status, _ := e["http_status"].(json.Number)
	if n, err := status.Int64(); err == nil && n >= 400 && n < 600 {
		out["http_status"] = status
	}
	return out
}

func photoOperation(name string, args, d map[string]any) bool {
	op, tool, pid := photoString(d["operation_id"]), photoString(d["tool_name"]), photoString(d["project_id"])
	if !photoOperationID.MatchString(op) || !project.ValidID(pid) || !photoSourceTool(tool) || tool == "photocraft.document.inspect" {
		return false
	}
	if name == "photocraft.operation.get" {
		if op != strings.TrimSpace(photoString(args["operation_id"])) || args["project_id"] != nil && args["project_id"] != pid {
			return false
		}
	} else if tool != name || pid != args["project_id"] {
		return false
	}
	if !slices.Contains([]string{"running", "completed", "failed", "retryable", "unknown"}, photoString(d["state"])) ||
		!slices.Contains([]string{"queued", "executing", "done"}, photoString(d["queue_state"])) {
		return false
	}
	photoFields(d, "operation_id tool_name project_id state queue_state queue_position created_at started_at finished_at error result provenance")
	if d["error"] != nil {
		d["error"] = photoFailure(d["error"])
	}
	if p, ok := d["provenance"].(map[string]any); ok {
		if p["source_project_id"] != nil && p["source_project_id"] != pid || p["operation_id"] != nil && p["operation_id"] != op {
			return false
		}
		photoFields(p, "operation_id source_project_id source_revision_id source_artifact_id patch_artifact_id mask_artifact_id source_sha256 engine_version reversibility_max_diff psd_tools_parity")
		for _, k := range []string{"source_artifact_id", "patch_artifact_id", "mask_artifact_id"} {
			if !validMediaID(photoString(p[k])) {
				delete(p, k)
				continue
			}
			if args[k] != nil && args[k] != p[k] {
				return false
			}
		}
		if args["source_revision_id"] != nil && p["source_revision_id"] != nil && args["source_revision_id"] != p["source_revision_id"] {
			return false
		}
		if !project.ValidID(photoString(p["source_revision_id"])) {
			delete(p, "source_revision_id")
		}
		if !photoDigest.MatchString(photoString(p["source_sha256"])) {
			delete(p, "source_sha256")
		}
		if parity, ok := p["psd_tools_parity"].(map[string]any); ok {
			photoFields(parity, "checked matched reason psd_tools_layers engine_layers")
			for _, k := range []string{"psd_tools_layers", "engine_layers"} {
				if parity[k] != nil && !photoLayers(parity, k) {
					return false
				}
			}
		}
	}
	if d["state"] != "completed" {
		d["result"] = nil
		return true
	}
	r, ok := d["result"].(map[string]any)
	if !ok || r["project_id"] != pid || !project.ValidID(photoString(r["new_revision_id"])) {
		return false
	}
	photoFields(r, "project_id new_revision_id artifacts metrics layers source_sha256_unchanged")
	if r["layers"] != nil && !photoLayers(r, "layers") {
		return false
	}
	if m, ok := r["metrics"].(map[string]any); ok {
		photoMetrics(m)
	}
	return photoFiles(r, name == "photocraft.operation.get")
}

func photoFiles(r map[string]any, lookup bool) bool {
	files, ok := r["artifacts"].(map[string]any)
	if !ok {
		return false
	}
	clean := map[string]any{}
	for slot, v := range files {
		file, ok := v.(map[string]any)
		if !ok {
			return false
		}
		id := photoString(file["artifact_id"])
		if !validMediaID(id) {
			// Older servers return a private content reference. Keep the
			// operation searchable, but only the producer can publish a fixed ID.
			if lookup && project.ValidID(id) && project.ValidID(photoString(file["version_id"])) && project.ValidID(photoString(file["store_id"])) {
				continue
			}
			return false
		}
		filename, mime := "result.png", "image/png"
		switch slot {
		case "png":
		case "psd":
			filename, mime = "result.psd", "image/vnd.adobe.photoshop"
		case "comparison_ab":
			filename = "comparison_ab.png"
		default:
			return false
		}
		size, _ := file["bytes"].(json.Number)
		n, err := size.Int64()
		if err != nil || n <= 0 || file["filename"] != filename || file["mime"] != mime || !photoDigest.MatchString(photoString(file["sha256"])) {
			return false
		}
		photoFields(file, "artifact_id filename mime sha256 bytes")
		clean[slot] = file
	}
	if len(clean) != 3 && !(lookup && len(clean) == 0) {
		return false
	}
	r["artifacts"] = clean
	return true
}

func photoQuote(d, args map[string]any) bool {
	basis, ok := d["basis"].(map[string]any)
	target := photoString(args["tool"])
	if !ok || target == "" || d["tool"] != target || d["status"] != "free" || basis["operation"] != strings.TrimPrefix(target, "photocraft.") {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, photoString(d["estimated_at"])); err != nil {
		return false
	}
	items, ok := d["items"].([]any)
	if !ok || len(items) != 0 || d["points"] != nil || d["reason"] != nil {
		return false
	}
	photoFields(d, "basis tool estimated_at status items points reason")
	photoFields(basis, "operation count output_count outputs width height size_bytes crop roi")
	for _, k := range []string{"crop", "roi"} {
		if box, ok := basis[k].(map[string]any); ok {
			photoFields(box, "width height")
		}
	}
	if outputs, ok := basis["outputs"].([]any); ok {
		if len(outputs) != 3 || outputs[0] != "png" || outputs[1] != "psd" || outputs[2] != "comparison_ab" {
			return false
		}
	}
	return true
}
