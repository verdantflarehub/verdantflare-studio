package mcp

import (
	"reflect"
	"strings"
	"testing"
)

func TestMediaDiscovery(t *testing.T) {
	var tools []ToolDefinition
	for _, name := range []string{
		"image.create", "image.status", "image.result", "image.archive_for_video", "image.capabilities",
		"video.create", "video.capabilities", "artifact.lookup",
		"video.preflight", "video.production_shoot", "video.status", "project.production_read",
		"project.list", "project.skill_guide", "project.production_apply", "project.open",
		"admin.hidden", "image.custom",
	} {
		tools = append(tools, ToolDefinition{Name: name, Description: "original", InputSchema: map[string]any{"type": "object"}})
	}
	tools[len(tools)-1].Description = "自定义出图"
	tools[len(tools)-2].Description = "出图"
	search := func(args map[string]any) map[string]any {
		t.Helper()
		r, err := Discover(tools, args)
		if err != nil {
			t.Fatal(err)
		}
		return r.(map[string]any)["structuredContent"].(map[string]any)
	}
	for query, want := range map[string]string{
		"出图": "image.create", "生成图片": "image.create", "图生视频": "image.result",
		"出视频": "video.create", "生成视频": "video.create", "制作视频": "video.create",
		"自然单镜": "project.production_apply", "找回作品": "project.production_read", "播放链接": "project.production_read", "拍摄页": "project.production_read",
	} {
		page := search(map[string]any{"query": query})
		found := false
		for _, row := range page["tools"].([]any) {
			x := row.(map[string]string)
			switch x["name"] {
			case want:
				found = strings.HasSuffix(x["description"], " original")
			case "admin.hidden", "project.creation_space", "video.generate":
				t.Fatalf("%s leaked %s", query, x["name"])
			}
		}
		if !found {
			t.Fatalf("missing %s for %s", want, query)
		}
	}
	page := search(map[string]any{"domain": "image", "query": "出图", "limit": 2, "offset": 1})
	if page["total"] != 5 || page["next_offset"] != 3 || page["tools"].([]any)[1].(map[string]string)["name"] != "image.custom" {
		t.Fatalf("paging or literal match: %v", page)
	}
	for _, args := range []map[string]any{
		{"query": "出图", "name": "image.create"},
		{"query": "出图", "include_schema": true, "offset": 1},
		{"name": "image.create"},
	} {
		first := search(args)["tools"].([]any)[0].(ToolDefinition)
		if first.Name != "image.create" || first.Description != "original" || !reflect.DeepEqual(first, tools[0]) {
			t.Fatal(first)
		}
	}
	if search(map[string]any{"domain": "video", "query": "生成图片"})["total"] != 0 || search(map[string]any{"query": "不要生成视频"})["total"] != 0 {
		t.Fatal("expanded unrelated search")
	}
	if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": "图生视频", "arguments": map[string]any{}}); err == nil {
		t.Fatal("keyword is not callable")
	}
	tools = BusinessDirectory(append(tools, ToolDefinition{Name: "project.creation_space"}), true)
	if search(map[string]any{"query": "找回作品", "name": "project.workspace.open"})["total"] != 1 || search(map[string]any{"query": "出图", "name": "project.creation_space"})["total"] != 1 {
		t.Fatal("missing registered member tools")
	}
}

func TestGeneratedMediaHandoffGuidance(t *testing.T) {
	for _, rule := range []string{
		"Studio preview links by default", "fixed references", "resume server-side only",
		"do not download, relay or re-upload", "explicitly requests a download or export",
		"authorized tools", "only the requested files",
	} {
		if !strings.Contains(ProjectArchiveInstructions, rule) {
			t.Fatalf("missing initialization rule %q", rule)
		}
	}
	g := NewGatewayWithClient(nil)
	schema := map[string]any{"type": "object"}
	cases := []struct{ domain, name, query, original, exact, short string }{
		{"video", "video.production_shoot", "自然单镜", "Reviewed shot.", "quote action=submit", "预检免费不代表拍摄免费"},
		{"video", "video.create", "出视频", "Create one video.", "Quote the generation separately", "video.budget"},
		{"image", "image.result", "出图", "Returns a download path.", "on explicit user request only", "用户明确要求下载或导出"},
		{"video", "video.result", "", "Returns download URLs.", "on explicit user request only", "never for handoff or recovery"},
		{"video", "video.preflight", "图生视频", "Check inputs.", "first frame alone", "只传首帧"},
		{"artifact", "artifact.lookup", "图生视频", "Check version.", "fixed version", "同项目固定版本"},
	}
	for _, c := range cases {
		s := g.services[c.domain]
		s.Domain = c.domain
		s.Tools = append(s.Tools, ToolDefinition{Name: c.name, Description: c.original, InputSchema: schema})
		g.services[c.domain] = s
	}
	tools := g.ListTools()
	if !reflect.DeepEqual(tools, g.ListTools()) {
		t.Fatal("repeated reads changed the catalog")
	}
	for _, c := range cases {
		r, err := Discover(tools, map[string]any{"name": c.name})
		if err != nil {
			t.Fatal(err)
		}
		exact := r.(map[string]any)["structuredContent"].(map[string]any)["tools"].([]any)[0].(ToolDefinition)
		if !strings.Contains(exact.Description, c.exact) || strings.Index(exact.Description, c.original) < strings.Index(exact.Description, c.exact) || !reflect.DeepEqual(exact.InputSchema, schema) {
			t.Fatalf("bad exact definition for %s", c.name)
		}
		filter := map[string]any{}
		if c.query != "" {
			filter["query"] = c.query
		}
		r, err = Discover(tools, filter)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range r.(map[string]any)["structuredContent"].(map[string]any)["tools"].([]any) {
			entry := row.(map[string]string)
			if entry["name"] == c.name {
				found = strings.Contains(entry["description"], c.short)
			}
		}
		if !found {
			t.Fatalf("handoff guidance missing from %s summary", c.name)
		}
	}
}

func TestProjectProductionDiscovery(t *testing.T) {
	for _, test := range []struct{ query, tool string }{
		{"剧本改写", "project.drama_rewrite"}, {"首帧适配", "video.prepare_first_frame"},
		{"回片检查", "video.inspect_result"}, {"导演收片", "video.inspect_result"},
	} {
		for _, modern := range []bool{false, true} {
			only := ToolDefinition{Name: test.tool, Description: "original", InputSchema: map[string]any{"type": "object"}}
			tools := BusinessDirectory([]ToolDefinition{only}, modern)
			for _, visible := range []bool{false, true} {
				var list []ToolDefinition
				if visible {
					list = tools
				}
				value, err := DiscoverCatalog(list, map[string]any{"query": test.query}, true)
				if err != nil {
					t.Fatal(err)
				}
				rows := value.(map[string]any)["structuredContent"].(map[string]any)["tools"].([]any)
				if len(rows) != len(list) || visible && rows[0].(map[string]string)["name"] != tools[0].Name {
					t.Errorf("%s visible=%t modern=%t: %v", test.query, visible, modern, rows)
				}
			}
		}
	}
}
