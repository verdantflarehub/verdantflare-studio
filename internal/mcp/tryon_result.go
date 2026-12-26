package mcp

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	tryonLabel  = regexp.MustCompile("^[A-Za-z0-9_.-]{1,128}$")
	tryonAmount = regexp.MustCompile("^[0-9]{1,65}([.][0-9]{1,64})?$")
)

func tryonReply(raw json.RawMessage, name string, args map[string]any, projectID string) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var envelope map[string]any
	if dec.Decode(&envelope) != nil {
		return nil, false
	}
	failed, ok := envelope["isError"].(bool)
	d, _ := envelope["structuredContent"].(map[string]any)
	if !ok || d == nil {
		return nil, false
	}
	var out map[string]any
	switch {
	case failed:
		code := photoString(d["code"])
		if len(code) > 128 || !imageErrorCode(code) {
			return nil, false
		}
		out = map[string]any{"code": code}
		if field := photoString(d["field"]); tryonLabel.MatchString(field) {
			out["field"] = field
		}
	case name == "tryon.capabilities":
		out = tryonCapabilities(d)
	case name == "tryon.budget":
		out = tryonBudget(d, args)
	case name == "tryon.delete_upload":
		task := photoString(d["task_id"])
		id, err := uuid.Parse(task)
		if err != nil || id == uuid.Nil || id.String() != task || task != args["task_id"] || d["reuse_revoked"] != true ||
			(d["physical_deletion"] != "pending" && d["physical_deletion"] != "deleted") {
			return nil, false
		}
		out = map[string]any{"task_id": task, "reuse_revoked": true, "physical_deletion": d["physical_deletion"], "error": nil}
		if d["error"] != nil {
			failure, _ := d["error"].(map[string]any)
			if !photoErrorCode.MatchString(photoString(failure["code"])) {
				return nil, false
			}
			out["error"] = map[string]any{"code": failure["code"]}
		}
	case name == "tryon.get" || name == "tryon.retry" || name == "tryon.create" || name == "tryon.list":
		// Both transports pass this internal receipt to FilterTryonMCPResults.
		// It needs content_ref until it has verified the saved project version.
		if projectID != "" && name != "tryon.list" && d["project_id"] != projectID {
			return nil, false
		}
		return map[string]any{"isError": false, "structuredContent": d}, true
	default:
		return nil, false
	}
	if out == nil {
		return nil, false
	}
	result, err := imagePublicResult(out, failed)
	return result, err == nil
}

func tryonCapabilities(d map[string]any) map[string]any {
	shape := imageLeafShape("default_engine prompt_version", "public_transport_ready seed_control", "max_count", "")
	engines := imageLeafShape("", "face_lock tryon_private_photo tryon_private_face_lock", "", "")
	engine := imageLeafShape("", "available", "", "models")
	engines["google"], engines["openai"] = engine, engine
	shape["engines"] = engines
	out, err := projectImageFields(d, shape)
	if err != nil || len(out) != len(shape) || !tryonLabel.MatchString(photoString(out["prompt_version"])) {
		return nil
	}
	if out["default_engine"] != "google" && out["default_engine"] != "openai" {
		return nil
	}
	value, _ := out["max_count"].(json.Number)
	max, _ := value.Int64()
	if max < 1 || max > 4 {
		return nil
	}
	entries := out["engines"].(map[string]any)
	if entries["face_lock"] == nil {
		return nil
	}
	for _, key := range []string{"google", "openai"} {
		row, _ := entries[key].(map[string]any)
		if len(row) != len(engine) {
			return nil
		}
		for _, model := range row["models"].([]any) {
			if !tryonLabel.MatchString(photoString(model)) {
				return nil
			}
		}
	}
	return out
}

func tryonBudget(d, args map[string]any) map[string]any {
	target := photoString(args["tool"])
	if target == "" || target != d["tool"] || d["points"] != nil {
		return nil
	}
	if _, err := time.Parse(time.RFC3339Nano, photoString(d["estimated_at"])); err != nil {
		return nil
	}
	input, _ := d["basis"].(map[string]any)
	basis, err := projectImageFields(input, imageLeafShape("engine image_engine model", "pose face_lock", "count index person_count costume_count facefusion_count", ""))
	if err != nil {
		return nil
	}
	for _, k := range []string{"engine", "image_engine", "model"} {
		if basis[k] != nil && !tryonLabel.MatchString(photoString(basis[k])) {
			return nil
		}
	}
	count, _ := basis["count"].(json.Number)
	n, err := count.Int64()
	if err != nil || n < 1 || n > 4 {
		return nil
	}
	inner, _ := args["arguments"].(map[string]any)
	faceCount := int64(0)
	if target == "tryon.create" || target == "tryon.retry" {
		faces, _ := basis["facefusion_count"].(json.Number)
		faceCount, err = faces.Int64()
		if err != nil || faceCount < 0 || faceCount > n || faceCount > 0 && basis["face_lock"] != true {
			return nil
		}
		if target == "tryon.create" {
			engine := "google"
			if v, ok := inner["engine"].(string); ok {
				engine = v
			}
			requested := int64(1)
			if v, ok := inner["count"]; ok {
				raw, _ := json.Marshal(v)
				if json.Unmarshal(raw, &requested) != nil {
					return nil
				}
			}
			lock := inner["face_lock"] == true
			if basis["engine"] != engine || requested != n || basis["face_lock"] != lock || lock && faceCount != n {
				return nil
			}
		} else {
			index, _ := json.Marshal(inner["index"])
			if n != 1 || basis["index"] != json.Number(index) {
				return nil
			}
		}
	} else if n != 1 {
		return nil
	}
	rows, ok := d["items"].([]any)
	if !ok || len(rows) > 2 {
		return nil
	}
	items := []any{}
	reasons := []string{}
	seen := map[string]bool{}
	for _, raw := range rows {
		item, _ := raw.(map[string]any)
		source := photoString(item["source"])
		unit, amount := item["unit"], item["amount"]
		if seen[source] || (target != "tryon.create" && target != "tryon.retry") {
			return nil
		}
		seen[source] = true
		switch source {
		case "google", "chatgpt":
			if source == "google" && (basis["engine"] != "google" || unit != "USD") ||
				source == "chatgpt" && (basis["engine"] != "openai" || unit != nil && unit != "USD" && unit != "requests" && unit != "credits") {
				return nil
			}
			if amount == nil {
				reasons = append(reasons, "Image edit price unavailable.")
			} else if unit == nil || !tryonAmount.MatchString(photoString(amount)) {
				return nil
			}
		case "facefusion":
			if unit != nil || amount != nil || basis["face_lock"] != true {
				return nil
			}
			reasons = append(reasons, "FaceFusion price unknown until the target image exists.")
		default:
			return nil
		}
		items = append(items, map[string]any{"source": source, "unit": unit, "amount": amount})
	}
	status := "free"
	var reason any
	if len(items) > 0 {
		status = "estimated"
		if len(reasons) > 0 {
			status = "partial"
			if len(reasons) == len(items) {
				status = "unknown"
			}
			reason = strings.Join(reasons, " ")
		}
	}
	if d["status"] != status || seen["facefusion"] != (faceCount > 0) {
		return nil
	}
	return map[string]any{"tool": target, "estimated_at": d["estimated_at"], "basis": basis, "status": status, "items": items, "reason": reason, "points": nil}
}
