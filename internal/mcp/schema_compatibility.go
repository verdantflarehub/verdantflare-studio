package mcp

// explicitComposedObjectDefault preserves JSON Schema's implicit root default.
// WorkBuddy 5.11.3 otherwise imports a composed object without root properties as
// an empty closed object, rejecting valid oneOf branches before dispatch. The
// branches and any explicit root restriction remain unchanged. Never mutate the
// discovery snapshot or flatten branch constraints into root properties.
func explicitComposedObjectDefault(schema map[string]any) map[string]any {
	if schema["type"] != "object" {
		return schema
	}
	if _, explicit := schema["additionalProperties"]; explicit {
		return schema
	}
	// An explicit true produces evaluated-property annotations. Do not add it
	// when an unevaluatedProperties restriction might consume those annotations.
	if _, unevaluated := schema["unevaluatedProperties"]; unevaluated {
		return schema
	}
	composed := false
	for _, keyword := range []string{"oneOf", "anyOf", "allOf"} {
		if branches, ok := schema[keyword].([]any); ok && len(branches) > 0 {
			composed = true
			break
		}
	}
	if !composed {
		return schema
	}
	out := make(map[string]any, len(schema)+1)
	for name, value := range schema {
		out[name] = value
	}
	out["additionalProperties"] = true
	return out
}
