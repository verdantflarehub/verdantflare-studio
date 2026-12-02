package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

func TestPortableToolNamesStableAndPreserveSchemas(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"const": "a.b_c"}}}
	source := []ToolDefinition{{"a_b.c", "one", schema}, {"a.b_c", "two", schema}, {"a.b.c", "three", schema}}
	a, err := PortableTools(source)
	if err != nil {
		t.Fatal(err)
	}
	b, err := PortableTools([]ToolDefinition{source[2], source[1], source[0]})
	if err != nil || a.Digest != b.Digest {
		t.Fatal("mapping depends on registration order")
	}
	for visible, canonical := range map[string]string{"a_ub__c": "a_b.c", "a__b_uc": "a.b_c", "a__b__c": "a.b.c"} {
		if a.Canonical[visible] != canonical {
			t.Fatal("ambiguous escape")
		}
	}
	for _, tool := range a.Tools {
		if !reflect.DeepEqual(tool.InputSchema, schema) || !strings.HasSuffix(tool.Description, CanonicalToolMarker+a.Canonical[tool.Name]+".") {
			t.Fatal("schema or canonical marker changed")
		}
	}
	if source[0].Name != "a_b.c" || source[0].Description != "one" {
		t.Fatal("source mutated")
	}
	empty, err := PortableTools(nil)
	sum := sha256.Sum256(nil)
	if err != nil || empty.Digest != "sha256:"+hex.EncodeToString(sum[:]) || empty.Tools == nil {
		t.Fatal("empty directory mismatch")
	}
}

func TestPortableToolNamesRejectEntireInvalidDirectory(t *testing.T) {
	for _, source := range [][]ToolDefinition{
		{{"project.list", "one", nil}, {"project.list", "two", nil}},
		{{"Project.list", "one", nil}}, {{"project.bad-name", "one", nil}},
		{{"project.list", "untrusted " + CanonicalToolMarker + "another.name.", nil}},
		{{"project." + strings.Repeat("a", 45), "long", nil}},
	} {
		if _, err := PortableTools(source); err == nil {
			t.Fatal("invalid directory admitted")
		}
	}
}
