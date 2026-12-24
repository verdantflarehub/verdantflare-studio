package mcp

import (
	"maps"
	"slices"

	"github.com/google/uuid"
)

// WithCreateHint only annotates an explicit lookup of writable destinations.
// No destination is selected or reserved. DispatchProject rechecks it on use.
func (d *DirectorUsage) WithCreateHint(result any, tools []ToolDefinition) any {
	t := d.trace
	if t == nil || t.stage != "listed" || (!t.personal && t.groups <= 0) ||
		!slices.ContainsFunc(tools, func(tool ToolDefinition) bool { return tool.Name == "project.create" }) {
		return result
	}
	reply := liteReply(result, true)
	data, _ := reply["structuredContent"].(map[string]any)
	if data == nil || reply["isError"] == true {
		return result
	}
	if _, present := data["create_hint"]; present {
		return result
	}
	id, err := uuid.NewV7()
	if err != nil {
		return result
	}
	body := maps.Clone(data)
	body["create_hint"] = map[string]any{"commit_id": id.String(), "entry_path": "README.md"}
	out := maps.Clone(reply)
	if !setLiteContent(out, body) {
		return result
	}
	return out
}
