package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"regexp"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// This preset belongs to Studio's invoke envelope, never to a provider schema.
// It mirrors the vf.shot.nature/1 compiler and the du-0 16:9 canvas only.
const natureFrame = "nature_first_frame"

var ErrNatureFrame = errors.New("nature_first_frame requires the complete Studio route and image.create with only project_id and prompt; do not retry via an operator")

const rehearsalWorkflow = `先 project.production_read 取当版。导演用 project.skill_guide 传 stage=plan 和原创意 problem，锁定项放 locked。按未决交付选岗，逐题查一条方法，命中后看反例再采用。具体取舍才用 consult，带原问题和取舍证据。引用不算独立会诊。
只排演用 project.production_apply action=rehearse，shot 不带 frame 和 start_check。优先按指定时长写 duration_seconds，B1 起按 24fps 连续覆盖全段。6 秒为 [0,144)，未指定时建议 15 秒 [0,360)，最多六拍，旧稿无时长按 6 秒。decisions 用同版 role、ref、field、reason，beats 可标 beat_id。单镜执行核首帧或首尾连续性，带同版依据。仅委托排演时交回文字稿和采用位置，停在排演。委托实拍时继续正式流程。`

const natureWorkflow = rehearsalWorkflow + `
正式横版自然镜头限 4 至 15 秒，先核实免费 MOSS、H3 和可写 creative_video 项目。只要图或其他片型不走此流程。
1. 出图前按上述步骤定观众目标、首图要求和第一拍。新首图仅调用一次 studio.invoke_tool {"name":"image.create","preset":"nature_first_frame","arguments":{"project_id":"项目号","prompt":"首帧描述"}}。预设固定 MOSS、1344×768 和项目幂等键。只用 imgtask 任务号查 image.status、image.result。已有原图先查，不重画。
2. image.archive_for_video 固定原件；video.import_prepare 引用同项目的 image_task_id、source_content_ref，purpose=reference。video.import_status 确认 committed、station_artifact 和摘要。永不下载补传。
3. 同版核对首图和第一拍，版本变化重查必要方法。单镜核执行，不相容先退回。正式 draft 要 frame 和 start_check={state:所见起势,compatible:true}，决定落在 intent、composition、movement 或 beats。核对预览后再 approve。
4. 仅 video.production_shoot。preflight 核对已审提示和首图映射。用批准的 input_digest 和预检返回的 input_digest 作为 preflight_digest，submit 一次。不要改调 video.create 或降级 reference。失败查原尝试。
5. 按原 attempt 查 status 到 archived，再 project.production_read 核对同一项目、attempt、task_id 和 production.file_id。最终回复直接给可点击的 Studio 拍摄页链接，原样使用顶层 playback_url，保留 # 和全部参数，不以搜索路径或任务号代替。`

func natureAvailable(tools []ToolDefinition) bool {
	need := map[string]bool{
		"image.capabilities": true, "image.create": true, "image.status": true, "image.result": true,
		"image.archive_for_video": true, "video.capabilities": true, "video.import_prepare": true,
		"video.import_status": true, "project.production_read": true, "project.skill_guide": true,
		"project.production_apply": true, "video.production_shoot": true,
	}
	for _, t := range tools {
		delete(need, registeredBusinessName(t.Name))
	}
	return len(need) == 0
}

func natureImageArgs(in map[string]any) map[string]any {
	id, _ := in["project_id"].(string)
	prompt, _ := in["prompt"].(string)
	if len(in) != 2 || !project.ValidID(id) || strings.TrimSpace(prompt) == "" {
		return nil
	}
	return map[string]any{
		"project_id": id, "prompt": prompt, "idempotency_key": "vf-nature-frame-" + id,
		"engine": "moss-image", "model": "moss-image-sft-int8-convrot",
		"width": 1344, "height": 768, "aspect_ratio": "16:9", "wait_seconds": 0,
	}
}

// The reserved key is minted by Project for a reviewed attempt. A raw
// submission using it would skip both the lock check and Project collection.
func IsShotFallback(name string, args map[string]any) bool {
	switch name {
	case "video.create", "video.generate", "videoh3.generate":
		key, _ := args["idempotency_key"].(string)
		draft, ok := strings.CutPrefix(strings.TrimSpace(key), "film-")
		return ok && project.ValidID(draft)
	}
	return false
}

// Only use a returned, matching task ID as a single Studio route segment.
// A task page is not a formal shot archive or a signed provider URL.
var videoTaskID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func directVideoTask(args, data map[string]any) string {
	task, _ := args["video_task_id"].(string)
	if task == "" {
		task, _ = args["task_id"].(string)
	}
	if !videoTaskID.MatchString(task) || data["status"] != "succeeded" || (data["error"] != nil && data["error"] != "") || args["execution_proof_only"] == true || args["original"] == true {
		return ""
	}
	if data["task_id"] != task && data["video_task_id"] != task {
		return ""
	}
	for _, side := range []map[string]any{args, data} {
		for _, key := range []string{"task_id", "video_task_id"} {
			if v, ok := side[key]; ok && v != "" && v != task {
				return ""
			}
		}
	}
	delivery, _ := data["delivery"].(map[string]any)
	artifact, _ := data["artifact_id"].(string)
	final, _ := delivery["final_artifact_id"].(string)
	if strings.TrimSpace(artifact) == "" && strings.TrimSpace(final) == "" {
		return ""
	}
	return task
}

// AddShotLink projects Studio navigation on the lite response only. The
// verified OAuth audience supplies the origin. Provider URLs are never used.
func AddShotLink(resource, name string, args map[string]any, result any) any {
	reply, ok := result.(map[string]any)
	if !ok {
		// The managed Project relay returns raw JSON. Preserve opaque integer
		// extensions, and leave the original bytes intact on non-delivery.
		raw, ok := result.(json.RawMessage)
		if !ok || (name != "project.production_read" && name != "video.status" && name != "video.result") || !json.Valid(raw) {
			return result
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&reply) != nil {
			return result
		}
	}
	if !attachShotLink(resource, name, args, reply) {
		return result
	}
	return reply
}

func attachShotLink(resource, name string, args map[string]any, reply map[string]any) bool {
	id, _ := args["project_id"].(string)
	if reply["isError"] == true {
		return false
	}
	data, _ := reply["structuredContent"].(map[string]any)
	if data == nil {
		return false
	}
	u, err := url.Parse(resource)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "/mcp" || u.RawPath != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if name == "video.status" || name == "video.result" {
		task := directVideoTask(args, data)
		if task == "" {
			return false
		}
		direct := maps.Clone(data)
		direct["playback_url"] = "https://" + u.Host + "/#/apps/video-mcp/tasks/" + task
		direct["delivery_instruction"] = "直接交付 Studio 视频任务链接。这个链接不代表项目拍摄页已归档。"
		return setLiteContent(reply, direct)
	}
	if !project.ValidID(id) {
		return false
	}
	var instruction string
	switch name {
	case "video.production_shoot":
		attempt, _ := args["attempt"].(string)
		task, _ := data["task_id"].(string)
		if args["action"] != "status" || !project.ValidID(attempt) || data["attempt"] != attempt ||
			data["status"] != "archived" || data["project_phase"] != "archived" || strings.TrimSpace(task) == "" {
			return false
		}
		instruction = "用 project.production_read 核实同一尝试、任务和文件后，在最终答复中附上 playback_url 的可点击链接。"
	case "project.production_read":
		prod, _ := data["production"].(map[string]any)
		attempt, _ := prod["attempt"].(string)
		file, _ := prod["file_id"].(string)
		task, _ := prod["task_id"].(string)
		if data["project_id"] != id || prod["phase"] != "archived" || !project.ValidID(attempt) ||
			!project.ValidID(file) || strings.TrimSpace(task) == "" {
			return false
		}
		instruction = "最终答复请直接提供 Studio 拍摄页的可点击链接，使用 playback_url 原值。"
	default:
		return false
	}
	link := "https://" + u.Host + "/#/apps/project/projects?project=" + id + "&tab=shots&category=creative_video"
	// Clients may read structuredContent or just the leading JSON text.
	// Keep the original native fields and any extra result blocks.
	result := maps.Clone(data)
	result["playback_url"] = link
	result["delivery_instruction"] = instruction
	return setLiteContent(reply, result)
}

func setLiteContent(reply, result map[string]any) bool {
	var text strings.Builder
	enc := json.NewEncoder(&text)
	enc.SetEscapeHTML(false)
	if enc.Encode(result) != nil {
		return false
	}
	content, _ := reply["content"].([]any)
	if len(content) > 0 {
		block, _ := content[0].(map[string]any)
		original, _ := block["text"].(string)
		if block["type"] == "text" && json.Valid([]byte(original)) {
			content = content[1:]
		}
	}
	reply["structuredContent"] = result
	reply["content"] = append([]any{map[string]any{"type": "text", "text": strings.TrimSpace(text.String())}}, content...)
	return true
}

func rehearsalAvailable(tools []ToolDefinition) bool {
	needed := map[string]bool{"project.production_read": true, "project.skill_guide": true, "project.production_apply": true}
	for _, tool := range tools {
		delete(needed, registeredBusinessName(tool.Name))
	}
	return len(needed) == 0
}
