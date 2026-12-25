package mcp

import (
	"errors"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func speechBudgetProject(args map[string]any, header string) (string, error) {
	tool, _ := args["tool"].(string)
	values, ok := args["arguments"].(map[string]any)
	if len(args) != 2 || !ok || values == nil {
		return "", errors.New("invalid budget arguments")
	}
	id, present := values["project_id"]
	switch tool {
	case "speech.list", "speech.rate_content":
		if !present && header == "" {
			return "", nil
		}
	case "speech.capabilities":
		if !present && header == "" {
			return "", nil
		}
		return "", errors.New("unexpected project scope")
	case "speech.create", "speech.status", "speech.result", "speech.voices":
	default:
		return "", errors.New("invalid budget target")
	}
	pid, ok := id.(string)
	if !ok || !project.ValidID(pid) || (header != "" && header != pid) {
		return "", errors.New("project scope mismatch")
	}
	return pid, nil
}
