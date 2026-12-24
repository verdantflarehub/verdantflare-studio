package mcp

import (
	"maps"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

const sequenceWorkflow = `仅限明确委托导演的横版自然景物。用原项目 project.production_read 恢复，先定场景、动作、光向与切点。只用站内免费模型。
1. 新项目用 project.production_apply，带 project_id、expected_revision_id、operation_id（新 UUIDv7）、reason，action=sequence，sequence={script,preparation,shots:[{shot_id,description,frames}]}。两至三镜共 360 帧，24fps。每项文字不超过 256 字。镜号使用 S01、S02 等。
2. 按 sequence.shots 顺序逐镜查“自然单镜”，用当前 revision 取文和核对，按本镜时长排拍。自然单镜示例里的 nature_first_frame 在 arguments 必须多带 shot_id，首图逐镜独立。镜头时长向上取足帧数，最少 4 秒。rehearse、draft、approve 和 video.production_shoot 逐镜进行。跨镜不传 parent。回读该镜 archived 和 takes 后才能开始下一镜。分镜图、原片都走同项目服务端引用。
3. 收齐后检查动作接点。在项目最终修订用 project.skill_guide stage=review、role=crew-editing 或 crew-videoedit 按问题取文，核实方法。project.production_apply action=cut，带相同四项公共字段和 clips（按分镜顺序列 take_key、source_in_frame、source_out_frame，入含出不含，各段帧数等于计划），edit_decision={role,ref,field:"clips",reason}。服务器按原速硬切并保留原声。超时原操作号原参恢复。
4. 用 project.production_read 核实 production.cut 的时间线和候审包，向用户给出回读的 playback_url。缺图、缺片或能力缺失时报告具体镜号，禁止下载转交。`

func sequenceAvailable(tools []ToolDefinition) bool {
	if !natureAvailable(tools) {
		return false
	}
	for _, tool := range tools {
		if tool.Name == "project.production_apply" {
			props, _ := tool.InputSchema["properties"].(map[string]any)
			return props["sequence"] != nil && props["clips"] != nil && props["edit_decision"] != nil
		}
	}
	return false
}

func attachCutLink(host, id string, data, prod, reply map[string]any) bool {
	cut, _ := prod["cut"].(map[string]any)
	ref, _ := cut["content_ref"].(map[string]any)
	edit := textOf(cut, "edit_id")
	if data["project_id"] != id || !project.ValidID(textOf(data, "revision")) || !project.ValidID(edit) ||
		!project.ValidID(textOf(cut, "file_id")) || !project.ValidID(textOf(cut, "timeline_file_id")) ||
		!project.ValidID(textOf(ref, "store_id")) || !project.ValidID(textOf(ref, "artifact_id")) || !project.ValidID(textOf(ref, "version_id")) {
		return false
	}
	result := maps.Clone(data)
	result["playback_url"] = "https://" + host + "/#/apps/project/projects?project=" + id + "&tab=delivery&category=creative_video&variant=" + edit + "&package=" + edit
	result["delivery_instruction"] = "请返回可点击的 Studio 成片交付页链接，并标为候审版。"
	return setLiteContent(reply, result)
}
