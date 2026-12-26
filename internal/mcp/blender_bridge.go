package mcp

import (
	"bytes"
	"encoding/json"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// BlenderBridgeTools is shared by the existing desktop credential route and
// the first-release Station Token route. It grants no instance or project ACL.
func BlenderBridgeTools() []ToolDefinition {
	alias := map[string]any{"type": "string", "pattern": desktopBlenderAlias.String()}
	base := []ToolDefinition{
		{Name: "blender.instances", Description: "List Blender instances currently authorized for you. Use the instance explicitly requested by the user; never switch instances on failure.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
		{Name: "blender.tools", Description: "Discover the original tools for a specified authorized Blender instance before calling them.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"instance_alias": alias}, "required": []string{"instance_alias"}, "additionalProperties": false}},
		{Name: "blender.call", Description: "Call an original tool on the specified Blender instance. Use tool_name and unchanged arguments from blender.tools, preserving session and idempotency keys. Recover unknown operations instead of repeating writes.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"instance_alias": alias, "tool_name": map[string]any{"type": "string", "enum": append([]string(nil), desktopBlenderNames...)}, "arguments": map[string]any{"type": "object"}}, "required": []string{"instance_alias", "tool_name", "arguments"}, "additionalProperties": false}},
	}
	return append(base, blenderBudgetDefinition(base))
}

func BlenderBridgeTool(name string) bool { return blenderToolAllowed(name) }

func BlenderBridgeArguments(name string, raw []byte) (map[string]any, error) {
	if len(raw) > 1<<20 {
		return nil, project.ErrInvalid
	}
	for _, tool := range BlenderBridgeTools() {
		if tool.Name == name {
			return blenderBridgeValidate(tool, raw)
		}
	}
	return nil, project.ErrForbidden
}

func blenderBridgeValidate(tool ToolDefinition, raw []byte) (map[string]any, error) {
	// Normalize the constructed enum/required slices to the same JSON value
	// shapes consumed by the original desktop schema compiler.
	b, err := json.Marshal(tool)
	if err != nil || json.Unmarshal(b, &tool) != nil {
		return nil, project.ErrDependency
	}
	compiler := desktopSchemaCompiler()
	id := "vf://blender-bridge/" + tool.Name
	if compiler.AddResource(id, tool.InputSchema) != nil {
		return nil, project.ErrDependency
	}
	validator, err := compiler.Compile(id)
	if err != nil {
		return nil, project.ErrDependency
	}
	return desktopMediaArguments(map[string]ToolDefinition{tool.Name: tool}, map[string]*jsonschema.Schema{tool.Name: validator}, tool.Name, raw)
}

// BlenderBridgeDirectory validates a live, authenticated instance directory.
// The caller obtains version from initialize on that same configured instance.
func BlenderBridgeDirectory(raw []byte, version string) ([]ToolDefinition, error) {
	b, err := strictjson.ReadValue(bytes.NewReader(raw), 4<<20)
	if err != nil {
		return nil, project.ErrDependency
	}
	var directory struct {
		Tools []ToolDefinition `json:"tools"`
	}
	if json.Unmarshal(b, &directory) != nil || blenderCatalogNames(len(directory.Tools)) == nil {
		return nil, project.ErrDependency
	}
	tools, _, err := desktopNamedDefinitions(ServiceRegistration{Domain: "blender", Version: version, Tools: directory.Tools}, "blender", blenderCatalogNames(len(directory.Tools)))
	if err != nil {
		return nil, err
	}
	for _, tool := range tools {
		compiler := desktopSchemaCompiler()
		id := "vf://blender-bridge/" + tool.Name
		if compiler.AddResource(id, tool.InputSchema) != nil {
			return nil, project.ErrDependency
		}
		if _, err := compiler.Compile(id); err != nil {
			return nil, project.ErrDependency
		}
	}
	return tools, nil
}

func BlenderBridgeOriginalArguments(tools []ToolDefinition, name string, raw []byte) error {
	if len(raw) > 1<<20 {
		return project.ErrInvalid
	}
	for _, tool := range tools {
		if tool.Name == name {
			_, err := blenderBridgeValidate(tool, raw)
			return err
		}
	}
	return project.ErrForbidden
}
