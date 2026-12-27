package mcp

import "strings"

// PublicTool applies after resolving aliases and checking registration pins.
// Internal pricing and project access checks are not user-facing tools.
func PublicTool(name string) bool {
	switch name {
	case "video.budget", "image.budget", "music.budget", "world.budget", "speech.budget":
		return true
	}
	return name != "budget" && !strings.HasSuffix(name, ".budget")
}

func PublicTools(tools []ToolDefinition) []ToolDefinition {
	out := make([]ToolDefinition, 0, len(tools))
	for _, t := range tools {
		if PublicTool(t.Name) {
			out = append(out, t)
		}
	}
	return out
}
