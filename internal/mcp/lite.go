package mcp

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"
)

// Only returned by an explicit director lookup. The method itself stays
// in Project, scoped to the authorized project and current revision.
const filmCommission = `仅限用户明确委托电影导演。先用 project.production_read 取当前修订。` + filmRepairHint + `新作出图前调用 project.skill_guide，带 project_id、revision、role=director-film、stage=story，problem 写本镜具体难点。景物按可见变化问“本场想让观众看懂的变化、所选方法和保留项”，切镜问“触发剪点的可见或可听事件和两侧各自的源位置”，人物戏按实际行动问。核对 matched、角色和 method 正文。缺少例证前提就拒用，按原意最多换问一次。新作用 stage=plan 传用户原话，不传 role，按需取专员方法和工艺建议。导演审核剧本、备料和分镜，每镜只用一份稿。仅横版 4–15 秒连续自然单镜再查“自然单镜”，保留指定时长。切镜须能交付一条成片，不能以连续动作代替。缺方法或路线时说明缺口，不降级、不要求安装。归档后交候审链接。` + directorHandoff

const DiscoverTools = "studio.discover_tools"
const InvokeTool = "studio.invoke_tool"

var liteCore = []string{"project.list", "project.open", "project.create", "project.commit", "project.commit_status", "artifact.read", "image.capabilities", "image.status", "image.result", "music.list", "speech.list", "video.status"}

func LiteTools(tools []ToolDefinition) []ToolDefinition {
	return LiteCatalog(tools, false)
}

func LiteCatalog(tools []ToolDefinition, siteReview bool) []ToolDefinition {
	out := make([]ToolDefinition, 0, len(liteCore)+2)
	for _, name := range liteCore {
		for _, t := range tools {
			if name == t.Name && siteBusinessTool(name) {
				switch name {
				case "project.list":
					t.Description += " 新建先传 include_creation_groups=true，查看归属和 create_hint。"
				case "project.create":
					t.Description += " 新建用 project.list 的 create_hint.commit_id（小写 UUIDv7），同一请求重试复用。entry_path 限 .md 或 .txt，剧本用 script，影视用 ai_short_drama，创意视频用 creative_video，音乐用 music，图像用 image。按工具架构填写 production_format。"
				}
				out = append(out, t)
				break
			}
		}
	}
	str := map[string]any{"type": "string", "maxLength": 160, "minLength": 1}
	help := discoveryHelp
	if siteReview && takeReadAvailable(tools) {
		help += " 已拍镜头的导演委托查“导演收片”。"
	}
	if basicCutAvailable(tools) {
		help += " 已委托导演剪辑现有短剧或创意视频时查“基础剪辑”。"
	}
	out = append(out, ToolDefinition{Name: DiscoverTools, Description: help, InputSchema: map[string]any{
		"type": "object", "additionalProperties": false, "properties": map[string]any{
			"query": str, "name": str, "domain": str, "offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 30}, "include_schema": map[string]any{"type": "boolean", "description": "Return complete definitions, up to five per page."},
		}}}, ToolDefinition{Name: InvokeTool, Description: "Run one exact Studio tool from studio.discover_tools. Supply its original arguments. May modify projects or consume quota. Check the target and arguments before executing.", InputSchema: map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"name", "arguments"}, "properties": map[string]any{"name": str, "arguments": map[string]any{"type": "object", "additionalProperties": true},
			"preset": map[string]any{"type": "string", "enum": []string{natureFrame}, "description": "Only for image.create in an explicitly directed 4–15s nature shot. Supply project_id and prompt in arguments, plus shot_id for each shot in a sequence. Uses one project-scoped MOSS image at H3's locked frame size."}},
	}})
	if siteReview && takeReadAvailable(tools) {
		properties := out[len(out)-1].InputSchema["properties"].(map[string]any)
		properties[DirectorTake] = map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Optional original Video task ID. Only for a fixed short-drama artifact.read text request. Returns advisory only. See 导演收片."}
	}
	if siteReview && rehearsalProofAvailable(tools) {
		properties := out[len(out)-1].InputSchema["properties"].(map[string]any)
		properties[DirectorExpectation] = map[string]any{"type": "object", "description": "Only for project.production_apply rehearse. Keep the pre-assembly shot separately. See 镜头排演."}
	}
	return out
}

var errLite = errors.New("invalid Studio tool request")

// ErrInvalidMediaArguments is only returned for a visible tool. Never echo
// the rejected fields, which can include private media or storage addresses.
var ErrInvalidMediaArguments = errors.New("Invalid media arguments")

type liteFilter struct {
	Query  string `json:"query"`
	Domain string `json:"domain"`
	Name   string `json:"name"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
	Schema bool   `json:"include_schema"`
}

func Discover(tools []ToolDefinition, args map[string]any) (any, error) {
	return DiscoverCatalog(tools, args, false)
}

// Station management tools are injected only into a verified Station directory.
// They are never part of the vf:mcp site OAuth scope.
func discoverable(name string) bool { return name == "appcenter.upgrade" || siteBusinessTool(name) }
func DiscoverCatalog(tools []ToolDefinition, args map[string]any, siteReview bool) (any, error) {
	f := liteFilter{Limit: 20}
	for k, v := range args {
		switch k {
		case "domain", "query", "name":
			s, ok := v.(string)
			if !ok || strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > 160 {
				return nil, errLite
			}
		case "offset", "limit", "include_schema":
			if v == nil {
				return nil, errLite
			}
		default:
			return nil, errLite
		}
	}
	raw, e := json.Marshal(args)
	if e != nil || json.Unmarshal(raw, &f) != nil || f.Limit < 1 || f.Limit > 30 || f.Offset < 0 {
		return nil, errLite
	}
	if f.Name != "" {
		f.Schema = true
	}
	if f.Schema {
		f.Limit = min(f.Limit, 5)
	}
	q := strings.ToLower(f.Query)
	media := mediaDiscoveryHints(strings.TrimSpace(q))
	checked := siteReview && rehearsalProofAvailable(tools)
	sequence := checked && sequenceAvailable(tools)
	basicCut := basicCutAvailable(tools)
	cutQuery := false
	switch strings.TrimSpace(q) {
	case "导演收片":
		media = map[string]string{
			"project.open":            "从原项目核对当前修订、视频任务及项目正文的固定引用。",
			"project.production_read": "自然镜头查当版和归档回执。",
			"artifact.read":           "仅按项目修订读取固定正文。",
			"video.status":            "单镜按原号查状态。",
			"video.result":            "核对同任务固定输出。",
			"video.inspect_result":    inspectionHint}
	case "基础剪辑", "短剧剪辑", "多镜剪辑", "剪辑", "拼接":
		if basicCut {
			cutQuery = true
			media = map[string]string{
				"project.production_read":  "读取剪辑修订或回读候审片。",
				"project.skill_guide":      "剪辑选段、导演复核分别按当前修订取文。",
				"project.production_apply": "基础剪辑用 cut。创意视频选 clips，短剧选 drama_clips。"}
		}
	}
	if sequence && strings.TrimSpace(q) == "自然多镜" {
		media = mediaDiscoveryHints("自然单镜")
		media["project.production_apply"] = "先 sequence 登记剧本、备料和分镜，逐镜拍摄，全部归档后 cut。"
	}
	if checked && (strings.TrimSpace(q) == "自然单镜" || strings.TrimSpace(q) == "镜头排演") {
		media["project.production_apply"] = "组稿前另存预期。rehearse 用外层 director_expectation 核对。正式 draft 须同版 rehearsal_receipt，先查流程。"
	}
	hits := make([]ToolDefinition, 0)
	for _, t := range tools {
		domain, _, _ := strings.Cut(t.Name, ".")
		canonical := registeredBusinessName(t.Name)
		if !discoverable(canonical) || !fixedBusinessDefinition(t) || f.Domain != "" && domain != f.Domain || f.Name != "" && t.Name != f.Name {
			continue
		}
		if hint := media[canonical]; hint != "" {
			if !f.Schema {
				t.Description = hint + " " + t.Description
			}
		} else if q != "" && !strings.Contains(strings.ToLower(t.Name+" "+t.Description), q) {
			continue
		}
		hits = append(hits, t)
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Name < hits[j].Name })
	start := min(f.Offset, len(hits))
	end := min(start+f.Limit, len(hits))
	page := make([]any, 0, end-start)
	for _, t := range hits[start:end] {
		if f.Schema {
			page = append(page, t)
			continue
		}
		desc := []rune(t.Description)
		if len(desc) > 180 {
			desc = desc[:180]
		}
		page = append(page, map[string]string{"name": t.Name, "description": string(desc)})
	}
	data := map[string]any{"total": len(hits), "tools": page}
	if checked && f.Name == "project.production_apply" && len(page) > 0 {
		data["workflow"] = "先查“镜头排演”。rehearse 另带 studio.invoke_tool 外层 director_expectation。只在 matched_text 后将 rehearsal_receipt 随同版 draft 原样回传。"
	}
	if basicCut && f.Name == "project.production_apply" && len(page) > 0 {
		workflow, _ := data["workflow"].(string)
		data["workflow"] = workflow + " 已委托的多镜剪辑先查“基础剪辑”，短剧使用 drama_clips。"
	}
	if f.Domain == "" && f.Name == "" && start == 0 {
		if cutQuery {
			data["workflow"] = basicCutWorkflow
		}
		switch strings.TrimSpace(q) {
		case "导演收片":
			if siteReview && takeReadAvailable(tools) {
				data["workflow"] = takeWorkflow
			} else {
				data["workflow"] = "按现有权限回读原任务、同项目当版候选和固定输出。缺项只报缺口，不重拍、不选用。"
			}
		case "自然多镜":
			if sequence {
				data["workflow"] = sequenceWorkflow
				if basicCut {
					data["workflow"] = extendedSequenceWorkflow
				}
			}
		case "自然单镜":
			if natureAvailable(tools) {
				data["workflow"] = natureWorkflow
				if checked {
					data["workflow"] = rehearsalWorkflow + checkedRehearsal + checkedDraft + natureSteps
				}
			}
		case "电影导演", "电影总导演":
			if rehearsalAvailable(tools) {
				data["workflow"] = filmCommission
				if basicCut {
					prompt := filmCommission
					if sequence {
						prompt += " 横版自然景物 2–12 镜先查“自然多镜”。"
					}
					data["workflow"] = prompt + " 已有短剧或创意视频多镜原片时查“基础剪辑”。"
				} else if sequence {
					data["workflow"] = filmCommission + " 横版自然景物 15 秒、两到三镜，先查“自然多镜”，须逐镜拍摄后在项目内硬切交付。"
				}
			}
		case "人物单镜":
			if rehearsalAvailable(tools) {
				data["workflow"] = portraitWorkflow
			}
		case "导演派单", "完整短片", "短片前期":
			if rehearsalAvailable(tools) {
				data["workflow"] = directorWorkflow
				if basicCut {
					data["workflow"] = directorWorkflow + " 已有短剧或创意视频原片需剪辑时查“基础剪辑”。"
				}
			}
		case "镜头排演":
			if rehearsalAvailable(tools) {
				data["workflow"] = rehearsalWorkflow
				if checked {
					data["workflow"] = rehearsalWorkflow + checkedRehearsal
				}
			}
		}
	}

	if end < len(hits) {
		data["next_offset"] = end
	}
	text, err := json.Marshal(data)
	if err != nil {
		return nil, errLite
	}
	return map[string]any{"structuredContent": data, "content": []any{map[string]string{"type": "text", "text": string(text)}}}, nil
}

// The caller must continue with the regular dispatch path, including domain
// checks and audit. Never forward the envelope or redispatch it over HTTP.
func UnwrapInvocation(tools []ToolDefinition, args map[string]any) (string, map[string]any, json.RawMessage, error) {
	name, _ := args["name"].(string)
	name = ResolveMusicName(name, tools)
	name = ResolveBusinessName(name, tools)
	inner, ok := args["arguments"].(map[string]any)
	if _, nested := inner[DirectorExpectation]; !ok || inner == nil || nested || !discoverable(name) || len(name) > 160 {
		return "", nil, nil, errLite
	}
	if _, nested := inner[DirectorTake]; nested {
		return "", nil, nil, errLite
	}
	var selected ToolDefinition
	for _, tool := range tools {
		if tool.Name == name && fixedBusinessDefinition(tool) {
			selected = tool
			break
		}
	}
	if selected.Name == "" {
		return "", nil, nil, errLite
	}
	if !validVideoProject(selected, inner, "") {
		return "", nil, nil, ErrInvalidMediaArguments
	}
	if !BudgetTargetVisible(tools, name, inner) {
		return "", nil, nil, ErrBudgetTargetNotFound
	}
	if field := removedControl(args); field != "" {
		return "", nil, nil, UnsupportedControl(field)
	}
	if field := BudgetControlField(name, inner); field != "" {
		return "", nil, nil, UnsupportedControl(field)
	}
	inner = canonicalBudgetArgs(name, inner)
	if !validCreationSpaceArguments(name, inner, "") || !validProjectArguments(name, inner) || !validWorldMediaArguments(name, inner) || !validSpeechArguments(name, inner) ||
		!validImageArguments(name, inner) || !validVideoArguments(name, inner) ||
		!validMusicArguments(name, inner) || !validPhotoArguments(name, inner) ||
		!validTelaInvocation(name, inner) {
		return "", nil, nil, ErrInvalidMediaArguments
	}
	if v, present := args[DirectorTake]; present {
		task, _ := v.(string)
		if _, _, ok := takeReadScope(task, inner); !ok || len(args) != 3 || name != "artifact.read" || !takeReadAvailable(tools) {
			return "", nil, nil, errLite
		}
	} else if preset, present := args["preset"]; present {
		if len(args) != 3 || preset != natureFrame || name != "image.create" || !natureAvailable(tools) {
			return "", nil, nil, ErrNatureFrame
		}
		inner = natureImageArgs(inner)
		if inner == nil {
			return "", nil, nil, ErrNatureFrame
		}
	} else if v, present := args[DirectorExpectation]; present {
		pre, _ := v.(map[string]any)
		if len(args) != 3 || name != "project.production_apply" || inner["action"] != "rehearse" || !rehearsalProofAvailable(tools) || !validExpectation(pre) {
			return "", nil, nil, errLite
		}
	} else if len(args) != 2 {
		return "", nil, nil, errLite
	}
	raw, err := json.Marshal(inner)
	if err != nil {
		return "", nil, nil, errLite
	}
	return name, inner, raw, nil
}
