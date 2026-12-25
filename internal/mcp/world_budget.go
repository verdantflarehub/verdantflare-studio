package mcp

import (
	"errors"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// World content owns the read-only quote. Its job and stage targets live
// on a second release-bound service. Never dispatch to that target here.
func worldBudgetProject(routes map[string]resolvedToolRoute, quote resolvedToolRoute, args map[string]any, header string) (string, int, error) {
	target, _ := args["tool"].(string)
	values, ok := args["arguments"].(map[string]any)
	if !ok || values == nil || len(args) != 2 {
		return "", 400, project.ErrInvalid
	}
	op, ok := routes[target]
	separate := strings.HasPrefix(target, "world.stage.") || target == "world.reconstruct" || target == "world.job_status" || target == "world.job_result" || target == "world.job_cancel" || target == "world.publish"
	if !ok || !strings.HasPrefix(target, "world.") || target == "world.budget" || quote.ownerKey != "world" ||
		separate && (!op.hasRelease || op.ownerKey != "world-mcp") ||
		!separate && (op.ownerKey != quote.ownerKey || op.service.Endpoint != quote.service.Endpoint) {
		return "", 404, errors.New("World budget target not registered")
	}
	for _, key := range []string{"projectId", "sourceProjectId", "organization_id", "organizationId", "user_id", "userId", "owner_id", "ownerId", "subjectId"} {
		if _, found := values[key]; found {
			return "", 400, project.ErrInvalid
		}
	}
	// A grant's subject and scope are business arguments, not the caller.
	if target != "world.grant" && target != "world.revoke" {
		for _, key := range []string{"subject_id", "scope"} {
			if _, found := values[key]; found {
				return "", 400, project.ErrInvalid
			}
		}
	}
	var projectValue any
	var required bool
	_, hasProject := values["project_id"]
	_, hasSource := values["source_project_id"]
	draft, hasDraft := values["source_draft_id"]
	if target != "world.register" && (hasSource || hasDraft) || !separate && hasProject {
		return "", 400, project.ErrInvalid
	}
	switch {
	case target == "world.register":
		if hasDraft {
			id, ok := draft.(string)
			if !ok || !project.ValidID(id) || hasSource {
				return "", 400, project.ErrInvalid
			}
		} else {
			projectValue, required = values["source_project_id"], true
		}
	case target == "world.draft" && values["mode"] == "resolve_reference":
		ref, _ := values["reference"].(map[string]any)
		if ref["kind"] == "project" {
			projectValue, required = ref["project_id"], true
		}
	case target == "world.reconstruct" || strings.HasPrefix(target, "world.stage."):
		projectValue = values["project_id"]
		required = hasProject || target == "world.reconstruct" || target == "world.stage.open" || target == "world.stage.transfer_director" || target == "world.stage.replay_render" || target == "world.stage.replay_status"
	case hasProject:
		return "", 400, project.ErrInvalid
	}
	if !required && header == "" {
		return "", 200, nil
	}
	pid, ok := projectValue.(string)
	if !ok || !project.ValidID(pid) || header != "" && pid != header {
		return "", 400, project.ErrInvalid
	}
	return pid, 200, nil
}
