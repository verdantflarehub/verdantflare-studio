package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

func TestBlenderBridgeSharedClosedSchemas(t *testing.T) {
	_, digest := desktopBlenderFixtureTools(t)
	d, err := NewDesktopBlender(&Gateway{httpClient: &http.Client{}}, &desktopconnection.CredentialConsumer{}, DesktopBlenderPolicy{"https://blender.test", "0.1.20", digest})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range BlenderBridgeTools() {
		found := false
		for _, old := range d.Tools() {
			if old.Name == tool.Name {
				a, _ := json.Marshal(tool)
				b, _ := json.Marshal(old)
				if string(a) != string(b) {
					t.Fatal("schema differs between Station and desktop", tool.Name)
				}
				found = true
			}
		}
		if !found {
			t.Fatal(tool.Name)
		}
	}
	for _, raw := range []string{
		`null`, `{}`, `{"instance_alias":"blenderA/../../other"}`, `{"instance_alias":"blenderA","origin":"https://other.invalid"}`,
		`{"instance_alias":"blenderA","instance_alias":"blenderB"}`, `{"instance_alias":"blenderA","arguments":{}}`,
	} {
		if _, err := BlenderBridgeArguments("blender.tools", []byte(raw)); err == nil {
			t.Fatal("invalid wrapper accepted", raw)
		}
	}
	for _, name := range []string{"instance.destroy", "instance.start", "python.execute", "unknown"} {
		if _, err := BlenderBridgeArguments("blender.call", []byte(`{"instance_alias":"blenderA","tool_name":"`+name+`","arguments":{}}`)); err == nil {
			t.Fatal("unapproved original tool accepted", name)
		}
	}
	if _, err := BlenderBridgeArguments("blender.instances", []byte(`{"project_id":"caller-override"}`)); err == nil {
		t.Fatal("instance listing accepts caller scope")
	}
	if _, err := BlenderBridgeArguments("blender.tools", []byte(strings.Repeat(" ", 1<<20)+`{}`)); err == nil {
		t.Fatal("unbounded parameters accepted")
	}
	tools := BlenderBridgeTools()
	tools[2].InputSchema["properties"].(map[string]any)["tool_name"].(map[string]any)["enum"].([]string)[0] = "instance.destroy"
	if _, err := BlenderBridgeArguments("blender.call", []byte(`{"instance_alias":"blenderA","tool_name":"asset.export","arguments":{}}`)); err != nil {
		t.Fatal("caller modified shared allowlist", err)
	}
}

func TestBlenderBridgeLiveSchemaAndJSONValues(t *testing.T) {
	tools, _ := desktopBlenderFixtureTools(t)
	for i := range tools {
		if tools[i].Name == "scene.get" {
			tools[i].InputSchema = map[string]any{"type": "object", "properties": map[string]any{
				"number": map[string]any{"type": "integer"}, "optional": map[string]any{"type": []string{"string", "null"}},
			}, "required": []string{"number", "optional"}, "additionalProperties": false}
		}
	}
	raw, _ := json.Marshal(map[string]any{"tools": tools})
	directory, err := BlenderBridgeDirectory(raw, "0.1.21")
	if err != nil {
		t.Fatal(err)
	}
	args, err := BlenderBridgeArguments("blender.call", []byte(`{"instance_alias":"blenderA","tool_name":"scene.get","arguments":{"number":9007199254740993,"optional":null}}`))
	if err != nil {
		t.Fatal(err)
	}
	original, _ := json.Marshal(args["arguments"])
	if !strings.Contains(string(original), "9007199254740993") || !strings.Contains(string(original), `"optional":null`) || BlenderBridgeOriginalArguments(directory, "scene.get", original) != nil {
		t.Fatal("opaque JSON values changed", string(original))
	}
	if BlenderBridgeOriginalArguments(directory, "scene.get", []byte(`{"number":1,"optional":null,"extra":true}`)) == nil {
		t.Fatal("original schema not enforced")
	}
	if _, err := BlenderBridgeDirectory(raw, "not-a-version"); err == nil {
		t.Fatal("invalid instance version")
	}
	broken := append(append([]ToolDefinition(nil), tools...), tools[0])
	b, _ := json.Marshal(map[string]any{"tools": broken})
	if _, err := BlenderBridgeDirectory(b, "0.1.21"); err == nil {
		t.Fatal("duplicate/expanded directory accepted")
	}
	tools[0].InputSchema = map[string]any{"$ref": "https://unapproved.invalid/schema"}
	b, _ = json.Marshal(map[string]any{"tools": tools})
	if _, err := BlenderBridgeDirectory(b, "0.1.21"); err == nil {
		t.Fatal("external schema loader accepted")
	}
}

func TestBlenderCatalogWithAndWithoutLegacyBudget(t *testing.T) {
	for _, extra := range []bool{false, true} {
		for _, legacy := range []bool{false, true} {
			tools, _ := desktopBlenderFixtureTools(t)
			add := func(name string) {
				tools = append(tools, ToolDefinition{Name: name, Description: "Instance operation", InputSchema: map[string]any{"type": "object"}})
			}
			if extra {
				add("scene.export_camera_depth_priors")
				add("scene.analyze_blindspots")
			}
			want := len(tools)
			if legacy {
				add(blenderBudget)
			}
			raw, _ := json.Marshal(map[string]any{"tools": tools})
			out, err := BlenderBridgeDirectory(raw, "0.1.28")
			if err != nil || len(out) != want {
				t.Fatalf("extra=%v legacy=%v count=%d err=%v", extra, legacy, len(out), err)
			}
			for _, tool := range out {
				if tool.Name == blenderBudget {
					t.Fatal("legacy quote in instance discovery")
				}
			}
		}
	}
}
