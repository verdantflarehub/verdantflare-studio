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

var ErrNatureFrame = errors.New("nature_first_frame requires the complete Studio route and image.create with project_id and prompt (add shot_id for a sequence); do not retry via an operator")

const directorWorkflow = `先 project.production_read 查当版。` + filmRepairHint + `新作用 project.skill_guide 的 stage=plan 传原话和 locked。按本次交件分流。完整短片先审分场剧本、人物关系与读本估时，再核人物、造型、场景与用光依据，按调度和有声草板复核分镜。缺哪项先补哪项，前期止于给出缺口和决定，不以单镜绕过。单镜练习查“镜头排演”，组稿前另存预定的拍号、时段、全文和整镜限制。只用 rehearse。已有稿从受影响的决定续作。
` + directorHandoff + decisionTiming

const decisionTiming = `影响新首图的判断须在出图前取文。已有首图只核兼容，后取意见只影响后续可变项。按起势、触发、结果逐项核对，原话未覆盖的部分分问。只收到候选、例行检查或没有时序证据，均不能宣称已影响首图。`

const rehearsalWorkflow = decisionTiming + `
先 project.production_read 取当版。` + filmRepairHint + `新作用 project.skill_guide 传 stage=plan、原话 problem 和已定条件 locked。保留原候选，按未决交付拆题。director_next 仅给建议，前期或复用先按其范围处理。逐题沿用项目、修订和 locked，只传问题、阶段和建议的岗位与编号。plan 分题重查，read 查一题。unresolved 回原问题，冲突先澄清。只有例行检查不算答题。无匹配时按交付物改问一次，仍不明就保留疑问。复用、专项或无 ref 不新增采用。核对入口、触发和反例，错题说明拒用原因。具体取舍才用 consult，带原问题和证据。引用不算独立会诊。
单镜新稿或返修先用 project.production_apply action=rehearse，shot 不带 frame 和 start_check。优先按指定时长写 duration_seconds，B1 起按 24fps 连续覆盖全段。6 秒为 [0,144)，未指定时建议 15 秒 [0,360)，最多六拍，旧稿无时长按 6 秒。decisions 用同版 role、ref、field、reason，明确改动与保留项，按拍采用须标 beat_id。单镜核起势与连续性并带依据。遮住理由，按拍对照 shot、used 和 prompt_preview。director_review 的三项一致只核传回文字和位置，不证明动作符合要求。只核对或修时间线不改镜头稿。只排演时停在文字稿，不出图或视频。`

const checkedRehearsal = `
组稿前另存 director_expectation={project_id,expected_revision_id,skill_version,shot,selected}。shot 是已定文字稿，含 schema_version、shot_id、duration_seconds、intent、composition、movement 和完整 beats（id、start、end、action）。整镜要求和拍内行为须写入可见正文，不能只在 intent 或理由中。selected 是按决定顺序的数组，每项写 role、field、适用的 beat_id 和原取文 method 的 source、sha256、id（改名 method_id，无编号写 title）。不可据成稿倒填。
排演时 director_expectation 与 studio.invoke_tool 的 name、arguments 同级，仅此一步携带。另在 arguments.shot 提交组稿和 decisions。逐拍查实际正文和 director_review.independent。非 matched_text、缺 rehearsal_receipt 或来源有误都退回原决定，按 mismatch 核对。凭据另存，不写入提示词。只排演到此停止。`

const checkedDraft = `
正式新稿及返修须先完成同版核对。保留原排演请求的 shot 含 decisions，添真实 frame 和 start_check。draft 用新 operation_id、同一账号项目与 expected_revision_id，将 rehearsal_receipt 原样放 arguments 顶层，返修带 parent。目标或修订变化先重核，禁止自动补票或切换路线。旧未批预览按当前版重排。已交操作原样重试。approve 只按新预览 input_digest，不附排演凭据。`

const natureWorkflow = rehearsalWorkflow + natureSteps
const natureSteps = `
导演审定动作与取舍，以下能力核对、适配、预检和查单交单镜及服务。正式横版自然镜头限 4 至 15 秒，先核实免费 MOSS、H3 和可写 creative_video 项目。只要图或其他片型不走此流程。
1. 出图前按上述步骤定观众目标、首图要求和第一拍。新首图仅调用一次 studio.invoke_tool {"name":"image.create","preset":"nature_first_frame","arguments":{"project_id":"项目号","prompt":"首帧描述"}}。多镜须在 arguments 另带计划中的 shot_id。预设固定 MOSS、1344×768，单镜按项目、多镜按项目和镜号去重。只用 imgtask 任务号查 image.status、image.result。已有原图先查，不重画。
2. 从 image.result 取得原图固定版本。frame 只传同项目的 image_task_id、artifact_id（vfa1_ 固定号）和 sha256。只需首帧，永不下载补传。
3. 同版核对首图和第一拍，版本变化重查必要方法。单镜核执行，不相容先退回。正式 draft 要 frame 和 start_check={state:所见起势,compatible:true}，实际要求写入 composition、movement 或具体 beats。每个新操作用独立 UUIDv7 作 operation_id，同操作重试复用。仅改旧稿带 parent。approve 用最新修订和预览的 input_digest，不传 parent 和 shot。
4. 仅 video.production_shoot。preflight 核对已审提示和首图映射。用批准的 input_digest 和预检返回的 input_digest 作为 preflight_digest，submit 一次。不要改调 video.create 或降级 reference。失败查原尝试。
5. 按原 attempt 查 status 到 archived，再 project.production_read 核对同一项目、attempt、task_id 和 production.file_id。多镜核实后按“自然多镜”继续。单镜最终回复直接给可点击的 Studio 拍摄页链接，原样使用顶层 playback_url，保留 # 和全部参数，不以搜索路径或任务号代替。`

func natureAvailable(tools []ToolDefinition) bool {
	need := map[string]bool{
		"image.capabilities": true, "image.create": true, "image.status": true, "image.result": true,
		"video.capabilities": true, "project.production_read": true, "project.skill_guide": true,
		"project.production_apply": true, "video.production_shoot": true,
	}
	for _, t := range tools {
		name := registeredBusinessName(t.Name)
		if (name == "project.production_apply" || name == "video.production_shoot") && !strings.Contains(t.Description, "fixed_frame_v1") {
			continue
		}
		delete(need, name)
	}
	return len(need) == 0
}

var boardID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func natureImageArgs(in map[string]any) map[string]any {
	id, _ := in["project_id"].(string)
	prompt, _ := in["prompt"].(string)
	key := "vf-nature-frame-" + id
	if raw, present := in["shot_id"]; present {
		shot, ok := raw.(string)
		if len(in) != 3 || !ok || !boardID.MatchString(shot) {
			return nil
		}
		key += "-" + shot
	} else if len(in) != 2 {
		return nil
	}
	if !project.ValidID(id) || strings.TrimSpace(prompt) == "" {
		return nil
	}
	return map[string]any{
		"project_id": id, "prompt": prompt, "idempotency_key": key,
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
	reply := liteReply(result, name == "project.production_read" || name == "video.status" || name == "video.result")
	if !attachShotLink(resource, name, args, reply) {
		return result
	}
	return reply
}

func liteReply(result any, allowRaw bool) map[string]any {
	reply, ok := result.(map[string]any)
	if !ok {
		// The managed Project relay returns raw JSON. Preserve opaque integer
		// extensions, and leave the original bytes intact on non-delivery.
		raw, ok := result.(json.RawMessage)
		if !ok || !allowRaw || !json.Valid(raw) {
			return nil
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&reply) != nil {
			return nil
		}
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
		if prod["phase"] == "cut" {
			return attachCutLink(u.Host, id, data, prod, reply)
		}
		if prod["sequence"] != nil && prod["phase"] == "archived" && data["project_id"] == id {
			next := maps.Clone(data)
			next["delivery_instruction"] = "当前仅归档一镜。核对当版技术回执，导演实际连看声画前不得选用。核对 production.takes，对照 sequence.shots 继续下一镜，收齐后按“自然多镜”选段 cut 并回读。"
			return setLiteContent(reply, next)
		}
		attempt, _ := prod["attempt"].(string)
		file, _ := prod["file_id"].(string)
		task, _ := prod["task_id"].(string)
		if data["project_id"] != id || prod["phase"] != "archived" || !project.ValidID(attempt) ||
			!project.ValidID(file) || strings.TrimSpace(task) == "" {
			return false
		}
		instruction = "最终答复请直接提供 Studio 拍摄页的可点击链接，使用 playback_url 原值。归档仅为候审，按“导演收片”核对技术报告并实际连看声画后再决定选用或返修。"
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
