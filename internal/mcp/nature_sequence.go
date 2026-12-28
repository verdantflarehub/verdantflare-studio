package mcp

import (
	"maps"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

const sequenceIntro = `仅限明确委托导演的横版自然景物。用原项目 project.production_read 恢复，先定场景、动作、光向与切点。只用站内免费模型。
1. 新项目用 project.production_apply，带 project_id、expected_revision_id、operation_id（新 UUIDv7）、reason，action=sequence，sequence={script,preparation,shots:[{shot_id,description,frames}]}。`
const sequenceShoot = `24fps。每项文字不超过 256 字。镜号使用 S01、S02 等。
2. 按 sequence.shots 顺序逐镜查“自然单镜”，用当前 revision 取文和核对，按本镜时长排拍。自然单镜示例里的 nature_first_frame 在 arguments 必须多带 shot_id，首图逐镜独立。镜头时长向上取足帧数，最少 4 秒。rehearse、draft、approve 和 video.production_shoot 逐镜进行。跨镜不传 parent。回读该镜 archived 和 takes 后才能开始下一镜。分镜图、原片都走同项目服务端引用。
`
const extendedSequenceWorkflow = sequenceIntro + "2–12 镜共至多 2880 帧，每镜 1–360 帧，" + sequenceShoot + "3. 收齐原片后查“基础剪辑”，按 clips 和目标帧数提交剪辑决定、导演复核并回读候审片。"
const sequenceWorkflow = sequenceIntro + "两至三镜共 360 帧，" + sequenceShoot + `3. 收齐后检查动作接点。在项目最终修订用 project.skill_guide stage=review、role=crew-editing 或 crew-videoedit 按问题取文，核实方法。project.production_apply action=cut，带相同四项公共字段和 clips（按分镜顺序列 take_key、source_in_frame、source_out_frame，入含出不含，各段帧数等于计划），edit_decision={role,ref,field:"clips",reason}。服务器按原速硬切并保留原声。超时原操作号原参恢复。
4. 用 project.production_read 核实 production.cut 的时间线和候审包，向用户给出回读的 playback_url。缺图、缺片或能力缺失时报告具体镜号，禁止下载转交。`

// Existing sources can be cut without any image or video generation tools.
const basicCutWorkflow = `仅用于已委托的导演剪辑。project.production_read 取最新 revision。短剧生产记录为空仍可用 project.open 核对原有集、场、镜，不得重建项目或冒充自然景物。
1. 剪辑岗核技术条件，导演按“导演收片”连看当版声画后审定选段。挂接缺失交项目岗只补挂。按成片顺序选 2–12 镜同尺寸 24fps MP4。入帧含、出帧不含，单段至多 360 帧、原片至多 384 帧，target_frames 等于各段帧数之和，最多 2880 帧。单文件含输出最多 64 MiB，输入合计至多 384 MiB。
2. 在同一修订用 project.skill_guide stage=review，剪辑专员 crew-editing 或 crew-videoedit 按实际动作、声音选片、定入出帧与顺序，按委托由对应导演（如 director-drama、director-film）复核切点前后信息与约定时长。逐岗核对 matched 和正文。缺依据或复核不通过先退回。两项决定各填 {role,ref,field:"clips",reason}，理由明确到切点。
3. project.production_apply 传 project_id、expected_revision_id、operation_id（新 UUIDv7）、reason、action=cut、target_frames、edit_decision 和 director_review。仅传一组列表。creative_video 用 clips，每项 {take_key,source_in_frame,source_out_frame}，从 production.takes 每镜选一条，长度符合计划。ai_short_drama 用 drama_clips，每项 {episode_key,scene_key,shot_key,artifact_id,source_in_frame,source_out_frame}，artifact_id 用同项目 Video 输出的 vfa1_ 版本，已有选片须一致。缺片先报告，不下载或上传中转。
4. 原声随画面硬切，超时原操作号原参恢复。project.production_read 回读 production.cut，核对 edit_id、target_frames、timeline_file_id、file_id 和两项决定，再返回可点击的 playback_url，标明候审。`

func basicCutAvailable(tools []ToolDefinition) bool {
	if !rehearsalAvailable(tools) {
		return false
	}
	for _, t := range tools {
		if t.Name == "project.production_apply" {
			props, _ := t.InputSchema["properties"].(map[string]any)
			return props["clips"] != nil && props["edit_decision"] != nil && props["director_review"] != nil && props["target_frames"] != nil && props["drama_clips"] != nil
		}
	}
	return false
}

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
	edit := textOf(cut, "edit_id")
	if data["project_id"] != id || !project.ValidID(textOf(data, "revision")) || !project.ValidID(edit) ||
		!project.ValidID(textOf(cut, "file_id")) || !project.ValidID(textOf(cut, "timeline_file_id")) ||
		!validMediaID(textOf(cut, "artifact_id")) {
		return false
	}
	result := maps.Clone(data)
	result["playback_url"] = "https://" + host + "/#/apps/project/projects?project=" + id + "&tab=delivery&category=creative_video&variant=" + edit + "&package=" + edit
	if items, ok := cut["drama_clips"].([]any); ok && len(items) >= 2 {
		result["playback_url"] = "https://" + host + "/#/apps/project/ai_short_drama/" + id + "/delivery/" + edit
	}
	result["delivery_instruction"] = "请返回可点击的 Studio 成片交付页链接，并标为候审版。技术岗核解码和音轨，导演实际连看声画后再判叙事与表演，不自动选用。"
	return setLiteContent(reply, result)
}
