package mcp

// Clients can skip initialize instructions and search by exact tool name.
// Keep the handoff rule ahead of any upstream download or upload wording.
func generatedMediaHint(name string) string {
	switch name {
	case "imagemoss.generate":
		return "Direct operator only. Its ID is NOT an image.archive_for_video task. For an image that will animate, use image.create in the Image queue instead."
	case "image.capabilities", "image.create":
		return "For a new landscape photo that will become a 4–15s nature video, first discover 自然单镜. Use image.create via Studio preset nature_first_frame once; never call imagemoss.generate for this handoff."
	case "video.create", "video.generate", "videoh3.generate":
		return "Raw task only: no shot collection. For an approved shot use video.production_shoot; never switch to reference mode on failure."
	case "video.production_shoot":
		return "Only submit via this tool for reviewed nature shots. Use approved input_digest throughout; submit also takes preflight_digest from the preflight response's input_digest. Wait for archived, then verify production.file_id via project.production_read and return the clickable playback_url."
	case "project.production_read":
		return "For an archived shot verify production.file_id and return the top-level playback_url as a clickable Studio link."
	case "image.result", "video.result":
		return "Use fixed references and Studio previews by default. Allow authorized download or export on explicit user request only, never for handoff or recovery."
	case "video.import_prepare":
		return "For MOSS pass image_task_id and source_content_ref together. Never fall back to a client upload."
	case "video.import_status":
		return "For MOSS require committed and station_artifact. Resume the same server import on failure."
	}
	return ""
}

// Match intent keywords only against the caller's live directory. Hints are
// for short search results, never tool definitions, arguments or dispatch.
func mediaDiscoveryHints(query string) map[string]string {
	const space = "未指定项目时先查本人空间，首次写入才创建。指定项目无权时停止。"
	const check = "先核对可用模型和费用，免费要求下不得切换到付费路线。"
	const video = "普通任务不收片。已审镜头禁用；横版4至15秒自然景物先查“自然单镜”，仅用 video.production_shoot。"
	const shoot = "横版4至15秒自然景物用 creative_video。出图前查“自然单镜”，仅用正式投送，锁首帧并等项目自动归档。"
	const frame = "要拍横版4至15秒自然景物时先查“自然单镜”，在 studio.invoke_tool 顶层设 preset=nature_first_frame。只要图不加预设。"
	switch query {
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
			"video.production_shoot": shoot,
		}
	case "图生视频", "图片转视频", "让图片动起来":
		return map[string]string{
			"image.create":            frame,
			"image.archive_for_video": "在服务器按原项目、图片任务和摘要固定原图，不下载。",
			"video.import_prepare":    "同项目传 image_task_id、source_content_ref 和 purpose=reference。不得转本地上传。",
			"video.import_status":     "核对 committed、station_artifact、原图版本及摘要。失败查原交接，禁止客户端补传。",
			"video.preflight":         "只用于普通任务。正式单镜使用 video.production_shoot 的 preflight。",
			"video.production_shoot":  shoot,
		}
	case "自然单镜", "镜头排演", "导演派单":
		hints := map[string]string{
			"project.production_read":  "读取原项目的当前修订和拍摄进度。",
			"project.skill_guide":      "出图前传 stage=plan 和创意，按未决问题取专员方法。具体争议才查专家。同修订按实际采用绑定 ref。",
			"project.production_apply": "只排演传 rehearse，不传图。新镜建议 15 秒 360 帧。正式 draft 绑定原图和 start_check，审后才 approve。",
			"video.production_shoot":   "action 先 preflight，核对首帧和提示，绑定预检摘要只 submit 一次。用原 attempt 和已审摘要查 status。",
		}
		if query != "自然单镜" {
			delete(hints, "video.production_shoot")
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
