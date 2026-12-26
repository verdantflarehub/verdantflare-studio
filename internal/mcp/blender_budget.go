package mcp

import (
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"sort"
	"time"
)

const blenderBudget = "blender.budget"

// Accept only complete published catalogs. A desktop policy still pins the
// digest over the entire directory, including any newly advertised tools.
func blenderCatalogNames(size int) []string {
	names := append([]string(nil), desktopBlenderNames...)
	switch size - len(names) {
	case 0:
		return names
	case 1:
	case 3:
		names = append(names, "scene.export_camera_depth_priors", "scene.analyze_blindspots")
	default:
		return nil
	}
	names = append(names, blenderBudget)
	sort.Strings(names)
	return names
}

func blenderBudgetDefinition(base []ToolDefinition) ToolDefinition {
	var variants []any
	for _, op := range base {
		schema := op.InputSchema
		if op.Name == "blender.call" {
			raw, _ := json.Marshal(schema)
			var copy map[string]any
			_ = json.Unmarshal(raw, &copy)
			props := copy["properties"].(map[string]any)
			props["tool_name"] = map[string]any{"type": "string", "enum": append(append([]string{}, desktopBlenderNames...), "scene.export_camera_depth_priors", "scene.analyze_blindspots")}
			schema = copy
		}
		variants = append(variants, map[string]any{"type": "object", "properties": map[string]any{"tool": map[string]any{"const": op.Name}, "arguments": schema}, "additionalProperties": false, "required": []string{"tool", "arguments"}})
	}
	return ToolDefinition{Name: blenderBudget, Description: "Estimate a Blender bridge operation on its authorized instance without running it.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"tool": map[string]any{"type": "string"}, "arguments": map[string]any{"type": "object"}}, "additionalProperties": false, "required": []string{"tool", "arguments"}, "oneOf": variants}}
}

func BlenderDiscoveryQuote(target, alias string) map[string]any {
	basis := map[string]any{"count": 1, "operation": target}
	if alias != "" {
		basis["instance_alias"] = alias
	}
	return map[string]any{"tool": target, "basis": basis, "estimated_at": time.Now().UTC().Format(time.RFC3339Nano), "status": "free", "items": []any{}, "points": nil, "reason": nil}
}

// The instance sees only its native name. The outer response uses the
// bridge operation requested by the caller.
func BlenderQuoteResult(raw json.RawMessage, target, alias string) (json.RawMessage, error) {
	var v struct {
		IsError *bool          `json:"isError"`
		Data    map[string]any `json:"structuredContent"`
	}
	result := budgetObject(raw)
	if !publicBudgetFields(result, true) || !budgetResultFor(result, target) || json.Unmarshal(raw, &v) != nil || v.IsError == nil {
		return nil, project.ErrDependency
	}
	if *v.IsError {
		return raw, nil
	}
	q := v.Data
	basis, _ := q["basis"].(map[string]any)
	if q["tool"] != target || basis["instance_alias"] != alias || basis["operation"] != target || len(q) != 7 {
		return nil, project.ErrDependency
	}
	for _, k := range []string{"status", "estimated_at", "items", "points", "reason"} {
		if _, ok := q[k]; !ok {
			return nil, project.ErrDependency
		}
	}
	q["tool"] = "blender.call"
	b, _ := json.Marshal(q)
	return json.Marshal(map[string]any{"isError": false, "structuredContent": q, "content": []map[string]string{{"type": "text", "text": string(b)}}})
}
