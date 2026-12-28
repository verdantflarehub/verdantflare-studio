package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func removedControl(args map[string]any) string {
	for _, key := range []string{"budget_limit", "budget_unit", "price_ceiling", "budget_per_call", "total_budget", "points", "platform_points", "budget", "quote_id", "approval", "approved", "approval_id", "budget_approved"} {
		if _, ok := args[key]; ok {
			return key
		}
	}
	return ""
}

// UnsupportedControl names a retired request field without echoing its value.
type UnsupportedControl string

func (e UnsupportedControl) Error() string {
	return "unsupported_parameter: " + string(e) + ". Update the client and query the budget separately."
}

func workflowControlField(name string, args map[string]any) string {
	switch name {
	case "image.create", "image.generate", "image.edit", "image.inpaint",
		"video.create", "video.generate", "video.preflight":
		options, _ := args["workflow_params"].(map[string]any)
		if field := removedControl(options); field != "" {
			return "workflow_params." + field
		}
	}
	return ""
}

// BudgetControlField checks the wrapper and its immediate execution parameters.
// Approval inside a production record is business data.
func BudgetControlField(name string, args map[string]any) string {
	if field := removedControl(args); field != "" {
		return field
	}
	if name == "blender.call" || strings.HasSuffix(name, ".budget") {
		inner, _ := args["arguments"].(map[string]any)
		field := removedControl(inner)
		if field == "" && (name == "image.budget" || name == "video.budget") {
			target, _ := args["tool"].(string)
			if strings.HasPrefix(target, strings.TrimSuffix(name, "budget")) {
				field = workflowControlField(target, inner)
			}
		}
		if name == "blender.call" && field == "" {
			field = InstanceControlField(inner)
		}
		if field != "" {
			return "arguments." + field
		}
	}
	return workflowControlField(name, args)
}

// InstanceControlField matches the Blender and ComfyUI execution aliases.
// Workflow nodes and script data are not execution controls.
func InstanceControlField[T any](args map[string]T) string {
	for key := range args {
		switch strings.ToLower(strings.ReplaceAll(key, "_", "")) {
		case "budget", "budgetlimit", "budgetunit", "budgetpercall", "totalbudget", "priceceiling",
			"maxcost", "costlimit", "maxprice", "points", "platformpoints", "quoteid",
			"approval", "approved", "approvalid", "budgetapproved":
			if len(key) > 64 {
				return "control"
			}
			return key
		}
	}
	return ""
}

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

// PhotoCraft operations are registered separately. Never admit a whole domain.
func photoCraftImageTarget(name, target string) bool {
	if name != "image.budget" {
		return false
	}
	switch target {
	case "photocraft.document.inspect", "photocraft.operation.get", "photocraft.portrait_retouch", "photocraft.color_grade", "photocraft.apply_sfx_makeup", "photocraft.add_atmosphere", "photocraft.composite_patch", "photocraft.export_review":
		return true
	}
	return false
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
	if photoCraftImageTarget(name, target) {
		if !exists || quote.service.Domain != "image" || quote.service.Version == "" || op.service.Domain != "photocraft" || op.service.Version == "" || !endpointValid(op.service.Endpoint) || !fixedBusinessDefinition(op.tool) {
			return "", 404, project.ErrNotFound
		}
		if !validPhotoArguments(target, values) {
			return "", 400, project.ErrInvalid
		}
	} else if !exists || !strings.HasPrefix(target, strings.TrimSuffix(name, "budget")) || strings.HasSuffix(target, ".budget") || op.ownerKey != quote.ownerKey || op.service.Endpoint != quote.service.Endpoint {
		return "", 404, errors.New("budget target not registered")
	}
	for _, key := range []string{"projectId", "organization_id", "organizationId", "user_id", "userId", "subject_id", "subjectId", "owner_id", "ownerId", "scope"} {
		// Review scope describes the record, never the caller.
		if key == "scope" && target == "project.review_append" {
			continue
		}
		if _, present := values[key]; present {
			return "", 400, errors.New("invalid budget scope")
		}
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

const projectBudgetAccessPath = "/internal/v1/project/budget_access"

// The execution path still checks a full snapshot. A quote only needs proof
// that the caller may write to the current project, never its manifest.
func (g *Gateway) budgetWriteAccess(ctx context.Context, p project.Principal, id string) (int, error) {
	var result struct {
		Tool, Status string
		At           time.Time `json:"estimated_at"`
		Basis        struct {
			Count        int
			Operation    string
			RequireWrite bool `json:"require_write"`
		}
		Items          []json.RawMessage
		Points, Reason json.RawMessage
	}
	err := g.scopedJSON(ctx, p, "project", "POST", projectBudgetAccessPath, id, "", map[string]any{"project_id": id, "require_write": true}, &result)
	switch {
	case errors.Is(err, project.ErrForbidden), errors.Is(err, project.ErrNotFound):
		return 403, project.ErrForbidden
	case errors.Is(err, project.ErrNotReady):
		return 409, err
	case err != nil:
		return 503, project.ErrDependency
	}
	if result.Tool != "project.open" || result.Status != "free" || result.At.IsZero() ||
		result.Basis.Operation != "open" || result.Basis.Count != 1 || !result.Basis.RequireWrite ||
		result.Items == nil || len(result.Items) != 0 || string(result.Points) != "null" || string(result.Reason) != "null" {
		return 503, project.ErrDependency
	}
	return 200, nil
}

// Resolve the same target spelling for visibility, argument checks and
// downstream dispatch. Never rewrite or discard other caller fields.
func canonicalBudgetArgs(name string, args map[string]any) map[string]any {
	target, _ := args["tool"].(string)
	var registered string
	switch name {
	case "world.budget", "project.budget":
		registered = registeredBusinessName(target)
	case "music.budget":
		registered = musicRenames[target]
	}
	if registered == "" || registered == target {
		return args
	}
	out := maps.Clone(args)
	out["tool"] = registered
	return out
}

var ErrBudgetTargetNotFound = errors.New("tool_not_found")

// BudgetTargetVisible checks the caller's directory before resolving a route.
// The gateway still checks owner, release binding and project permissions.
func BudgetTargetVisible(tools []ToolDefinition, name string, args map[string]any) bool {
	if !strings.HasSuffix(name, ".budget") {
		return true
	}
	target, _ := canonicalBudgetArgs(name, args)["tool"].(string)
	if strings.HasSuffix(target, ".budget") || !(strings.HasPrefix(target, strings.TrimSuffix(name, "budget")) || tryonImageTarget(name, target) || photoCraftImageTarget(name, target)) || !siteBusinessTool(target) {
		return false
	}
	for _, tool := range tools {
		if tool.Name == target && fixedBusinessDefinition(tool) {
			return true
		}
	}
	return false
}
