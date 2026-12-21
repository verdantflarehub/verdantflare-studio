package mcp

// Clients can skip initialize instructions and search by exact tool name.
// Keep the handoff rule ahead of any upstream download or upload wording.
func generatedMediaHint(name string) string {
	switch name {
	case "image.result", "video.result":
		return "For VF outputs use references and Studio previews only. Do not fetch download URLs."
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
	const video = "核对预检后仅提交一次，保留任务号。视频留在 VF，交付 Studio 播放链接。"
	const shoot = "仅限 creative_video 项目的 6 秒自然单镜。查“自然单镜”准备首帧与镜头稿，预检后提交，服务端自动归档。"
	switch query {
	case "出图", "生成图片", "生成图像", "文生图":
		return map[string]string{
			"project.creation_space": space,
			"image.capabilities":     check,
			"image.create":           "按实际支持的归属提交一次。只要图时交付 Studio 预览链接，不启动视频。",
			"image.status":           "用原任务号查进度。",
			"image.result":           "原图留在 VF，保留项目、任务和版本。只交付 Studio 预览链接，不下载。",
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
			"image.archive_for_video": "在服务器按原项目、图片任务和摘要固定原图，不下载。",
			"video.import_prepare":    "同项目传 image_task_id、source_content_ref 和 purpose=reference。不得转本地上传。",
			"video.import_status":     "核对 committed、station_artifact、原图版本及摘要。失败查原交接，禁止客户端补传。",
			"video.preflight":         "核对首帧绑定。查“出视频”选择一条可用路线。",
			"video.production_shoot":  shoot,
		}
	case "自然单镜":
		return map[string]string{
			"project.production_read":  "读取原项目的当前修订和拍摄进度。",
			"project.skill_guide":      "同一修订按问题取 director-film、crew-camera、crew-shot 三项，每岗绑定返回的 ref 和采用理由。",
			"project.production_apply": "同项目首帧。B1 起连续覆盖 [0,144)，至多六拍。决定落在 intent、composition、movement 或 beats。先 draft，核对后按摘要 approve。",
			"video.production_shoot":   "action 先 preflight，核对首帧和提示，绑定预检摘要只 submit 一次。用原 attempt 和已审摘要查 status。",
		}
	case "找回作品", "查看进度", "查询进度":
		return map[string]string{
			"project.list":            "查本人可见的原项目，重名需核对。",
			"project.open":            "查原项目的固定版本与任务，返回 Studio 链接。缺件只在服务端恢复。",
			"project.production_read": "恢复原单镜的尝试、任务和文件引用。",
			"image.status":            "核对原图片任务，状态未知时不重投。",
			"video.status":            "核对原视频任务，状态未知时不重投。",
		}
	}
	return nil
}
