package mcp

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestLiteDirectory(t *testing.T) {
	var tools []ToolDefinition
	for _, name := range append(append([]string{}, liteCore...), "admin.add", "studio.invoke_tool", "blender.query") {
		tools = append(tools, ToolDefinition{Name: name, InputSchema: map[string]any{"type": "object"}})
	}
	for i := 0; i < 164; i++ {
		tools = append(tools, ToolDefinition{Name: fmt.Sprintf("image.op%03d", i)})
	}
	got := LiteTools(tools)
	if len(got) != 14 || got[12].Name != DiscoverTools || got[13].Name != InvokeTool {
		t.Fatal(len(got))
	}
	for _, args := range []map[string]any{{"limit": 31}, {"limit": -1}, {"offset": -1}, {"domain": nil}, {"include_schema": "false"}, {"session": "x"}} {
		if _, e := Discover(tools, args); e == nil {
			t.Fatal(args)
		}
	}
	result, e := Discover(tools, map[string]any{"domain": "image", "query": "OP", "offset": 160, "limit": 5})
	if e != nil {
		t.Fatal(e)
	}
	page := result.(map[string]any)["structuredContent"].(map[string]any)
	if page["total"] != 164 || len(page["tools"].([]any)) != 4 || page["next_offset"] != nil {
		t.Fatal(page)
	}
	result, e = Discover(tools, map[string]any{"name": "blender.query"})
	if e != nil || result.(map[string]any)["structuredContent"].(map[string]any)["tools"].([]any)[0].(ToolDefinition).InputSchema["type"] != "object" {
		t.Fatal("exact schema missing")
	}
	for _, name := range []string{DiscoverTools, InvokeTool, "admin.add", "image.missing", "project.list "} {
		if _, _, _, e := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": map[string]any{}}); e == nil {
			t.Fatal(name)
		}
	}
	args := map[string]any{"name": "blender.query", "arguments": map[string]any{"id": json.Number("9007199254740993")}}
	name, _, raw, err := UnwrapInvocation(tools, args)
	if err != nil || name != "blender.query" || string(raw) != `{"id":9007199254740993}` {
		t.Fatal("payload changed")
	}
	args["headers"] = "override"
	if _, _, _, e := UnwrapInvocation(tools, args); e == nil {
		t.Fatal("extra envelope fields accepted")
	}
}
