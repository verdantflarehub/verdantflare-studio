package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// A registration alone cannot expand an existing desktop pin.
func pinnedMediaDefinitions(r ServiceRegistration, pin string, base func(ServiceRegistration) ([]ToolDefinition, string, error)) ([]ToolDefinition, string, error) {
	tools, digest, err := base(r)
	if err != nil || digest == pin {
		return tools, digest, err
	}
	return withBudgetDefinition(r, tools)
}

func withBudgetDefinition(r ServiceRegistration, tools []ToolDefinition) ([]ToolDefinition, string, error) {
	for _, t := range r.Tools {
		if t.Name != r.Domain+".budget" {
			continue
		}
		if t.Description == "" || t.InputSchema == nil {
			break
		}
		raw, err := json.Marshal(t)
		var clone ToolDefinition
		if err != nil || json.Unmarshal(raw, &clone) != nil {
			break
		}
		expanded := append(append([]ToolDefinition{}, tools...), clone)
		sort.Slice(expanded, func(i, j int) bool { return expanded[i].Name < expanded[j].Name })
		data, err := json.Marshal(expanded)
		if err != nil {
			break
		}
		sum := sha256.Sum256(data)
		return expanded, hex.EncodeToString(sum[:]), nil
	}
	return nil, "", project.ErrDependency
}

func pinnedMediaNames(definitions map[string]ToolDefinition) []string {
	names := make([]string, 0, len(definitions))
	for name := range definitions {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func pinnedBudgetTarget(definitions map[string]ToolDefinition, name string, args map[string]any) bool {
	if !strings.HasSuffix(name, ".budget") {
		return true
	}
	target, _ := args["tool"].(string)
	if name == "music.budget" {
		if current, ok := musicRenames[target]; ok {
			target = current
		}
	}
	if name == "project.budget" {
		target = registeredBusinessName(target)
	}
	definition, ok := definitions[target]
	if photoCraftImageTarget(name, target) {
		return ok && definition.Name == target && fixedBusinessDefinition(definition)
	}
	return ok && !strings.HasSuffix(target, ".budget") && (strings.HasPrefix(target, strings.TrimSuffix(name, "budget")) || tryonImageTarget(name, target))
}
