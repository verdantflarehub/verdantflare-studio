package mcp

import (
	"encoding/json"
	"slices"
	"strings"
)

// Only named child objects are allowed. Callers project each child separately.
func photoFields(d map[string]any, fields string) {
	allowed := strings.Fields(fields)
	for k, v := range d {
		if !slices.Contains(allowed, k) {
			delete(d, k)
			continue
		}
		switch k {
		case "provenance", "psd_tools_parity", "metrics", "error", "result", "artifacts", "basis", "roi", "crop", "region_nonzero_pixels", "landmark_anchors":
			if _, ok := v.(map[string]any); !ok && v != nil {
				delete(d, k)
			}
		case "layers", "engine_layers", "psd_tools_layers", "outputs", "items":
			if _, ok := v.([]any); !ok {
				delete(d, k)
			}
		case "roi_box", "face_box", "tint_rgb", "center_px", "stamp_size", "mask_centroid_px", "mask_centroid_local", "left_eye", "right_eye", "origin", "id_0_wrist", "id_5_index_mcp", "id_9_middle_mcp", "id_17_pinky_mcp":
			nums, ok := v.([]any)
			if !ok || len(nums) > 4 {
				delete(d, k)
				continue
			}
			for _, num := range nums {
				if _, ok := num.(json.Number); !ok {
					delete(d, k)
					break
				}
			}
		case "operation_id", "tool_name", "project_id", "state", "queue_state", "new_revision_id", "source_project_id", "source_revision_id", "source_artifact_id", "patch_artifact_id", "mask_artifact_id", "source_sha256", "artifact_id", "filename", "mime", "sha256", "tool", "estimated_at", "operation", "status":
			if _, ok := v.(string); !ok {
				delete(d, k)
			}
		case "name", "kind", "mode", "engine_version", "reason", "file", "preset", "asset_source", "asset_sha256", "anchor_region", "anchor_method", "smoke_source", "matting_method", "id":
			if _, number := v.(json.Number); k == "id" && number {
				continue
			}
			s, ok := v.(string)
			if !ok || len(s) > 256 || strings.ContainsAny(s, "/\\:\r\n\x00") || strings.Contains(s, "..") {
				delete(d, k)
			}
		default:
			switch v.(type) {
			case nil, bool, json.Number:
			default:
				delete(d, k)
			}
		}
	}
}

func photoLayers(d map[string]any, key string) bool {
	layers, ok := d[key].([]any)
	if !ok {
		return false
	}
	for _, item := range layers {
		layer, ok := item.(map[string]any)
		if !ok {
			return false
		}
		photoFields(layer, "id name kind visible")
	}
	return true
}

var photoMetricFields = map[string]string{
	"skin":       "skin_coverage_pct strength landmarks_detected",
	"warp":       "max_displacement_px affected_pixels",
	"highlight":  "nonzero_pixels outside_face_neck_pixels region_nonzero_pixels landmarks_detected",
	"lut":        "file sha256 preset opacity",
	"film_grain": "grain_amount seed",
	"roi":        "roi_box feather_px",
	"sfx":        "anchor_region anchor_method scale_px asset_source asset_sha256 seed center_px stamp_size landmark_anchors mask_nonzero_pixels mask_centroid_px mask_centroid_local mask_major_axis_px mask_major_axis_normalized",
	"atmosphere": "smoke_source matting_method face_box face_box_smoke_opacity_mean face_box_fg_opacity_mean face_box_mid_effective_opacity_mean midground_nonzero_pixels subject_nonzero_pixels foreground_nonzero_pixels midground_opacity foreground_opacity tint_rgb",
}

func photoMetrics(m map[string]any) {
	for k, v := range m {
		if _, ok := v.(json.Number); k == "outside_diff" && ok {
			continue
		}
		fields, known := photoMetricFields[k]
		group, ok := v.(map[string]any)
		if !ok || !known {
			delete(m, k)
			continue
		}
		photoFields(group, fields)
		if regions, ok := group["region_nonzero_pixels"].(map[string]any); ok {
			photoFields(regions, "nose_bridge cheekbones cupids_bow eye_catchlights")
		}
		if anchors, ok := group["landmark_anchors"].(map[string]any); ok {
			photoFields(anchors, "left_eye right_eye origin ipd_px id_0_wrist id_5_index_mcp id_9_middle_mcp id_17_pinky_mcp hand_width_px palm_axis_len_px")
		}
	}
}
