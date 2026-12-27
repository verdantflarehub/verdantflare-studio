package mcp

import "log/slog"

const DirectoryHeader = "X-VF-MCP-Directory-Version"

func DirectoryVersion(values []string) (modern, valid bool) {
	if len(values) == 0 {
		return false, true
	}
	return values[0] == "2", len(values) == 1 && (values[0] == "1" || values[0] == "2")
}

// The registered names remain the sole dispatch and idempotency keys.
var businessNames = map[string]string{
	"project.list":               "project.workspace.list",
	"project.create":             "project.workspace.create",
	"project.open":               "project.workspace.open",
	"project.delete":             "project.workspace.delete",
	"project.restore":            "project.workspace.restore",
	"project.lifecycle_status":   "project.workspace.status",
	"project.thumbnail":          "project.thumbnail.get",
	"project.character_import":   "project.character.import",
	"project.use_asset":          "project.asset.use",
	"project.commit":             "project.revision.commit",
	"project.commit_status":      "project.revision.status",
	"project.review_open":        "project.review.open",
	"project.review_append":      "project.review.append",
	"project.review_status":      "project.review.status",
	"project.crew_task":          "project.task.manage",
	"project.crew_task_list":     "project.task.list",
	"project.crew_task_opinions": "project.task.list_opinions",
	"project.drama_rewrite":      "project.drama.rewrite",
	"world.list":                 "asset.library.list",
	"world.get":                  "asset.library.get",
	"world.register":             "asset.library.register",
	"world.commit_status":        "asset.library.status",
	"world.grant":                "asset.permission.grant",
	"world.revoke":               "asset.permission.revoke",
}

func registeredBusinessName(name string) string {
	for registered, public := range businessNames {
		if public == name {
			return registered
		}
	}
	return name
}

// Start only from the caller's existing directory. An independently
// registered public spelling must never supply a different handler/schema.
func BusinessDirectory(tools []ToolDefinition, modern bool) []ToolDefinition {
	out := make([]ToolDefinition, 0, len(tools))
	seen := make(map[string]bool)
	for _, t := range tools {
		if projectPreviewTool(t.Name) || registeredBusinessName(t.Name) != t.Name {
			continue
		}
		if public, ok := businessNames[t.Name]; ok {
			if seen[t.Name] {
				continue
			}
			seen[t.Name] = true
			if modern {
				t.Name = public
			}
		}
		out = append(out, t)
	}
	return out
}

func IsBusinessAlias(name string) bool { return registeredBusinessName(name) != name }

func ResolveBusinessName(name string, tools []ToolDefinition) string {
	registered := registeredBusinessName(name)
	if _, mapped := businessNames[registered]; !mapped {
		return name
	}
	for _, t := range tools {
		if t.Name == registered {
			slog.Info("business_tool", "requested", name, "registered", registered)
			return registered
		}
	}
	return ""
}
