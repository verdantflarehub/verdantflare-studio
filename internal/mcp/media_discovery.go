package mcp

// Selection belongs to the host conversation. Never infer a commission
// from generated text (especially dialogue, lyrics or a creative brief).
const CreationModes = "Image、Video、Music、Speech 默认直出，不调用导演或岗位方法。只有用户明确委托导演才先取指定导演方法；片型、风格、歌词和台词不触发。无须本地 Skill 或 CLI。已审镜头沿原流程，不改走直出。"

const discoveryHelp = CreationModes + " 直出查出图、出视频、图生视频、音乐、配音或找回作品。明确请电影导演时先查电影导演。其他指定导演查导演派单。Use exact name for inputSchema. Page with next_offset."

// Clients can skip initialize instructions and search by exact tool name.
// Keep the handoff rule ahead of any upstream download or upload wording.
func generatedMediaHint(name string) string {
	switch name {
	case "imagemoss.generate":
		return "Direct operator only. Its ID is NOT an image.archive_for_video task. For an image that will animate, use image.create in the Image queue instead."
	case "image.capabilities", "image.create":
		return "Use image.create directly. For video handoff, keep the imgtask ID. Only use nature_first_frame for a commissioned nature shot. Never use imagemoss.generate for handoff."
	case "video.create", "video.generate", "videoh3.generate":
		return "Check inputs and admission with preflight. Quote the generation separately and disclose unknown costs. Submit once if approved. Check video.status and return the Studio link. For an approved shot use video.production_shoot; never switch to reference mode on failure."
	case "video.status":
		return "For a completed direct video return playback_url. If absent check video.result with the same task ID. Never submit again to obtain a link."
	case "video.production_shoot":
		return "For reviewed nature shots, quote action=submit separately from preflight. Disclose unknown costs. Use the approved input_digest throughout. Submit once if approved, with the preflight response's input_digest as preflight_digest. Wait for archived, then verify production.file_id via project.production_read and return the clickable playback_url."
	case "project.production_read":
		return "For an archived shot verify production.file_id and return the top-level playback_url as a clickable Studio link."
	case "image.result", "video.result":
		return "Use fixed references and Studio previews by default. Allow authorized download or export on explicit user request only, never for handoff or recovery."
	case "video.preflight":
		return "Use fixed Artifact IDs. A first frame alone is valid. Check dual-frame support only for an explicit last frame."
	case "artifact.lookup":
		return "Verify the fixed version in the same project. Never relay media through Video."

	}
	return ""
}

const inspectionHint = "按项目、原任务和固定视频核对解码与音轨。只返回技术结果，仍需实际听看。"

// Match intent keywords only against the caller's live directory. Hints are
// for short search results, never tool definitions, arguments or dispatch.
func mediaDiscoveryHints(query string) map[string]string {
	const space = "未指定项目时先查本人空间，首次写入才创建。指定项目无权时停止。"
	const check = "先核对可用模型和费用，免费要求下不得切换到付费路线。"
	const video = "预检核对输入与准入条件。用 video.budget 查询本次生成，说明未知费用，沿用覆盖本次的批准，只投一次。已审镜头不可改走此工具。"
	const frame = "直接用 image.create，做视频首图时保留原项目及 imgtask 编号。"
	switch query {
	case "剧本改写", "改写剧本", "剧本试写":
		return map[string]string{"project.drama_rewrite": "按指定项目、修订和稿次返回建议。由创作者决定是否保存。"}
	case "首帧适配", "准备首帧":
		return map[string]string{"video.prepare_first_frame": "核对 H3 原图版本和摘要。裁切或补边先确认方案，得到首帧后仍需预检。"}
	case "回片检查", "检查回片":
		return map[string]string{"video.inspect_result": inspectionHint}
	case "舞蹈", "舞台舞蹈", "舞蹈单镜":
		return mediaDiscoveryHints("出视频")
	case "音乐", "歌曲", "生成音乐":
		return map[string]string{"music.generate": check + " 直接生成，歌词与曲风分开。", "music.duet.instrumental": "仅伴奏先核对节奏。", "music.mix.master": "已有分轨先核对人声遮蔽。"}
	case "配音", "语音", "生成语音":
		return map[string]string{"speech.create": check + " 按原文配音，语气与停顿不写入台词。"}
	case "出图", "生成图片", "生成图像", "文生图":
		return map[string]string{
			"project.creation_space": space,
			"image.capabilities":     check,
			"image.create":           frame,
			"image.status":           "用原任务号查进度。",
			"image.result":           "保留项目、任务和原图版本，默认交付 Studio 预览链接。用户明确要求下载或导出时，按权限交付指定文件，不能用于制作中转。",
		}
	case "出视频", "生成视频", "制作视频", "文生视频", "拍视频":
		return map[string]string{
			"project.creation_space": space,
			"video.capabilities":     check + " 路线需要首图时按需查“出图”和“图生视频”。",
			"video.preflight":        "先核对实际输入、参考和输出规格。",
			"video.generate":         video,
			"video.create":           video,
			"video.status":           "按原任务号等完成，交付 playback_url。",
			"video.result":           "查原任务结果及 Studio 播放链接，不下载。",
		}
	case "图生视频", "图片转视频", "让图片动起来":
		return map[string]string{
			"image.create":    frame,
			"image.result":    "按原任务号取得固定版本，禁止客户端补传。",
			"artifact.lookup": "核对同项目固定版本和权限。",
			"video.preflight": "允许只传首帧。明确指定尾帧时才核对双帧能力和尾帧版本，失败即停。",
			"video.generate":  video,
			"video.create":    video,
			"video.status":    "按原任务号等完成，交付 playback_url。",
			"video.result":    "查原任务结果及 Studio 播放链接，不下载。",
		}
	case "电影导演", "电影总导演", "自然单镜", "人物单镜", "镜头排演", "导演派单", "完整短片", "短片前期":
		hints := map[string]string{
			"project.production_read":  "读取原项目的当前修订和拍摄进度。",
			"project.skill_guide":      "电影导演受托返修先查 review，新作查 stage=plan 原话和 locked。按 director_next 和原候选分题，一次只取一条。检查入口及反例，具体争议才查专家。仅实际改稿绑定同版 ref。",
			"project.production_apply": "只排演传 rehearse，不传图。按指定时长和 24fps 排拍。正式 draft 绑定原图和 start_check，审后才 approve。",
			"video.production_shoot":   "先 preflight 核对首帧和提示。用 video.budget 查询 action=submit，预检免费不代表拍摄免费。说明未知费用，批准覆盖本次后绑定预检摘要只提交一次。用原 attempt 和已审摘要查 status。",
		}
		if query == "导演派单" {
			hints["project.skill_guide"] = "明确委托时先按用户指定的导演角色、当前项目修订与问题读取方法，电影导演返修先查 review，按 director_next 分题。新作确认匹配后再按原话查 plan。找不到时说明缺口，不换导演。"
		}
		if query != "自然单镜" && query != "电影导演" && query != "电影总导演" {
			delete(hints, "video.production_shoot")
		}
		if query != "自然单镜" && query != "电影导演" && query != "电影总导演" && query != "镜头排演" {
			hints["project.production_apply"] = "仅单镜文字练习用 rehearse。完整短片先审剧本、备料和分镜，不以单镜代替。"
		}
		if query == "人物单镜" {
			hints["project.production_apply"] = "仅在支持该片型时使用。自然单镜排演凭据不能用作人物镜的签发。"
		}
		return hints
	case "播放链接", "预览链接", "拍摄页", "找回作品", "查看进度", "查询进度":
		return map[string]string{
			"project.list":            "查本人可见的原项目，重名需核对。",
			"project.open":            "查原项目的固定版本与任务，返回 Studio 链接。缺件只在服务端恢复。",
			"project.production_read": "回读已归档镜头的任务和文件，直接返回可点击的 playback_url。",
			"image.status":            "核对原图片任务，状态未知时不重投。",
			"video.status":            "核对原视频任务，状态未知时不重投。",
		}
	}
	return nil
}
