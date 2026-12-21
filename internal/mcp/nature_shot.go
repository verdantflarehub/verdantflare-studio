package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// This preset belongs to Studio's invoke envelope, never to a provider schema.
// It mirrors the vf.shot.nature/1 compiler and the du-0 16:9 canvas only.
const natureFrame = "nature_first_frame"

var ErrNatureFrame = errors.New("nature_first_frame requires the complete Studio route and image.create with only project_id and prompt; do not retry via an operator")

const natureWorkflow = `横版约6秒自然景物，要图和视频或只要视频时，先核实本站免费 MOSS、H3 和可写 creative_video 项目。只要图或其他片型不走此流程。
1. 新首图仅调用一次 studio.invoke_tool {"name":"image.create","preset":"nature_first_frame","arguments":{"project_id":"项目号","prompt":"首帧描述"}}。预设已固定 MOSS、1344×768 和项目幂等键。只用 imgtask 任务号查 image.status、image.result。已有原图先查，不重画。
2. image.archive_for_video 固定原件；video.import_prepare 引用原项目的 image_task_id、source_content_ref，purpose=reference。video.import_status 确认 committed、station_artifact 和摘要。永不下载补传。
3. project.production_read 后按同一 revision 调 project.skill_guide 取 director-film、crew-camera、crew-shot 的匹配 ref。project.production_apply 提交 draft，核对首图、提示和动作再 approve。镜头稿 B1 起连续覆盖 [0,144)。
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

// AddShotLink projects Studio navigation on the lite response only. The
// verified OAuth audience supplies the origin. Provider URLs are never used.
func AddShotLink(resource, name string, args map[string]any, result any) any {
	reply, ok := result.(map[string]any)
	if !ok {
		// The managed Project relay returns raw JSON. Preserve opaque integer
		// extensions, and leave the original bytes intact on non-delivery.
		raw, ok := result.(json.RawMessage)
		if !ok || name != "project.production_read" || !json.Valid(raw) {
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
	if !project.ValidID(id) || reply["isError"] == true {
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
