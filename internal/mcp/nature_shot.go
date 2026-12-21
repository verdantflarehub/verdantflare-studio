package mcp

import (
	"errors"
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
5. 按原 attempt 查 status 到 archived，再 project.production_read 核对 file_id。交付拍摄页和原图链接，不将任务号当作成片。`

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

// Derive navigation only from the verified OAuth audience, not Host, a
// provider's output URL, or a request parameter. Preserve the native receipt.
func AddShotLink(resource string, args map[string]any, reply map[string]any) {
	id, _ := args["project_id"].(string)
	attempt, _ := args["attempt"].(string)
	if args["action"] != "status" || !project.ValidID(id) || !project.ValidID(attempt) || reply["isError"] == true {
		return
	}
	data, _ := reply["structuredContent"].(map[string]any)
	task, _ := data["task_id"].(string)
	if data["status"] != "archived" || data["project_phase"] != "archived" || data["attempt"] != attempt || task == "" {
		return
	}
	u, err := url.Parse(resource)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "/mcp" || u.RawQuery != "" || u.Fragment != "" {
		return
	}
	link := "https://" + u.Host + "/#/apps/project/projects?project=" + id + "&tab=shots&category=creative_video"
	content, ok := reply["content"].([]any)
	if !ok {
		return
	}
	reply["content"] = append(content, map[string]any{"type": "text", "text": "Studio 拍摄页 " + link + " 。用 project.production_read 核对同一任务的 file_id 后交付。"})
}
