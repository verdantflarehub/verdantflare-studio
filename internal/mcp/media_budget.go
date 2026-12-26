package mcp

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func operatorBudgetTool(name string) bool {
	switch name {
	case "imagesr.budget", "imagemoss.budget", "facefusion.budget",
		"videoh3.budget", "videolipsync.budget", "h3charswap.budget", "h3motion.budget", "tela.budget",
		"music3.budget", "acestep.budget", "yue2.budget", "uvr5.budget", "rvc.budget",
		"indextts2.budget", "cosyvoice3.budget",
		"world3dgs.budget", "worldcapture.budget", "worldmirror.budget", "worlddlss5.budget":
		return true
	}
	return false
}

func mediaBudgetTool(name string) bool {
	if operatorBudgetTool(name) {
		return true
	}
	return name == "image.budget" || name == "video.budget" || name == "music.budget" || name == "tryon.budget" || name == "photocraft.budget" || name == "project.budget"
}

// Resolve the quoted operation only for scope validation. The outbound RPC
// still carries the budget name and the original nested arguments.
func mediaBudgetProject(routes map[string]resolvedToolRoute, quote resolvedToolRoute, name string, args map[string]any, header string) (string, int, error) {
	target, _ := args["tool"].(string)
	values, ok := args["arguments"].(map[string]any)
	if !ok || values == nil || len(args) != 2 {
		return "", 400, errors.New("invalid budget arguments")
	}
	if name == "music.budget" {
		if current, found := musicRenames[target]; found {
			target = current
		}
	}
	if name == "tela.budget" && (!publicTelaTool(target) || !validTelaArguments(target, values)) {
		return "", 400, project.ErrInvalid
	}
	op, exists := routes[target]
	if !exists || !strings.HasPrefix(target, strings.TrimSuffix(name, "budget")) || strings.HasSuffix(target, ".budget") || op.ownerKey != quote.ownerKey || op.service.Endpoint != quote.service.Endpoint {
		return "", 404, errors.New("budget target not registered")
	}
	if name == "project.budget" && (target == "project.review_open" || target == "project.review_append") {
		locator, _ := values["target_locator"].(map[string]any)
		pid, _ := locator["project_id"].(string)
		_, top := values["project_id"]
		if top || locator["kind"] != "project" || !project.ValidID(pid) || header != "" && header != pid {
			return "", 400, project.ErrInvalid
		}
		return pid, 200, nil
	}
	for _, key := range []string{"projectId", "organization_id", "organizationId", "user_id", "userId", "subject_id", "subjectId", "owner_id", "ownerId", "scope"} {
		if _, present := values[key]; present {
			return "", 400, errors.New("invalid budget scope")
		}
	}
	var schema struct {
		Properties map[string]json.RawMessage
		Required   []string
	}
	raw, err := json.Marshal(op.tool.InputSchema)
	if err != nil || json.Unmarshal(raw, &schema) != nil || schema.Properties == nil {
		return "", 503, project.ErrDependency
	}
	id, present := values["project_id"]
	if !present && header == "" {
		for _, key := range schema.Required {
			if key == "project_id" {
				return "", 400, project.ErrInvalid
			}
		}
		return "", 200, nil
	}
	pid, ok := id.(string)
	if _, allowed := schema.Properties["project_id"]; !allowed || !ok || !project.ValidID(pid) || (header != "" && header != pid) {
		return "", 400, errors.New("project scope mismatch")
	}
	return pid, 200, nil
}
