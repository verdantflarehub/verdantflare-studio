package mcp

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"
)

const DiscoverTools = "studio.discover_tools"
const InvokeTool = "studio.invoke_tool"

var liteCore = []string{"project.list", "project.open", "project.create", "project.commit", "project.commit_status", "artifact.read", "image.capabilities", "image.status", "image.result", "music.list", "speech.list", "video.status"}

func LiteTools(tools []ToolDefinition) []ToolDefinition {
	out := make([]ToolDefinition, 0, len(liteCore)+2)
	for _, name := range liteCore {
		for _, t := range tools {
			if name == t.Name && siteBusinessTool(name) {
				out = append(out, t)
				break
			}
		}
	}
	str := map[string]any{"type": "string", "maxLength": 160, "minLength": 1}
	return append(out, ToolDefinition{Name: DiscoverTools, Description: "Before creating a landscape photo for a 4–15s nature video, query 自然单镜 first (one frame, locked H3, automatic collection). For planning without media, query 镜头排演. Other searches: 出图, 出视频, 图生视频, 找回作品. Use an exact name for the full inputSchema. Page with next_offset.", InputSchema: map[string]any{
		"type": "object", "additionalProperties": false, "properties": map[string]any{
			"query": str, "name": str, "domain": str, "offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 30}, "include_schema": map[string]any{"type": "boolean", "description": "Return complete definitions, up to five per page."},
		}}}, ToolDefinition{Name: InvokeTool, Description: "Run one exact Studio tool from studio.discover_tools. Supply its original arguments. May modify projects or consume quota. Check the target and arguments before executing.", InputSchema: map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"name", "arguments"}, "properties": map[string]any{"name": str, "arguments": map[string]any{"type": "object", "additionalProperties": true},
			"preset": map[string]any{"type": "string", "enum": []string{natureFrame}, "description": "Only for image.create for a new 4–15s nature shot. Supply only project_id and prompt in arguments. Uses one project-scoped MOSS image at H3's locked frame size."}},
	}})
}

var errLite = errors.New("invalid Studio tool request")

type liteFilter struct {
	Query  string `json:"query"`
	Domain string `json:"domain"`
	Name   string `json:"name"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
	Schema bool   `json:"include_schema"`
}

func Discover(tools []ToolDefinition, args map[string]any) (any, error) {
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
	hits := make([]ToolDefinition, 0)
	for _, t := range tools {
		domain, _, _ := strings.Cut(t.Name, ".")
		canonical := registeredBusinessName(t.Name)
		if !siteBusinessTool(canonical) || f.Domain != "" && domain != f.Domain || f.Name != "" && t.Name != f.Name {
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
	if strings.TrimSpace(q) == "自然单镜" && f.Domain == "" && f.Name == "" && start == 0 && natureAvailable(tools) {
		data["workflow"] = natureWorkflow
	} else if (strings.TrimSpace(q) == "镜头排演" || strings.TrimSpace(q) == "导演派单") && f.Domain == "" && f.Name == "" && start == 0 && rehearsalAvailable(tools) {
		data["workflow"] = rehearsalWorkflow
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
	if !ok || inner == nil || !siteBusinessTool(name) || len(name) > 160 {
		return "", nil, nil, errLite
	}
	if preset, present := args["preset"]; present {
		if len(args) != 3 || preset != natureFrame || name != "image.create" || !natureAvailable(tools) {
			return "", nil, nil, ErrNatureFrame
		}
		inner = natureImageArgs(inner)
		if inner == nil {
			return "", nil, nil, ErrNatureFrame
		}
	} else if len(args) != 2 {
		return "", nil, nil, errLite
	}
	for _, t := range tools {
		if t.Name == name {
			raw, err := json.Marshal(inner)
			if err != nil {
				return "", nil, nil, errLite
			}
			return name, inner, raw, nil
		}
	}
	return "", nil, nil, errLite
}
