package mcp

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestGatewayComposedSchemaDefault(t *testing.T) {
	for _, keyword := range []string{"oneOf", "anyOf", "allOf"} {
		t.Run(keyword, func(t *testing.T) {
			var schema map[string]any
			if err := json.Unmarshal([]byte(`{"type":"object","$schema":"https://json-schema.org/draft/2020-12/schema","`+keyword+`":[{"type":"object","required":["mode","text"],"properties":{"mode":{"const":"text"},"text":{"type":"string"}},"additionalProperties":false}]}`), &schema); err != nil {
				t.Fatal(err)
			}
			before, _ := json.Marshal(schema)
			gw := NewGatewayWithClient(nil)
			gw.services["artifact"] = ServiceRegistration{Domain: "artifact", Tools: []ToolDefinition{{Name: "artifact.write", Description: "Write", InputSchema: schema}}}
			first := gw.ListTools()
			second := gw.ListTools()
			if len(first) != 1 || !reflect.DeepEqual(first, second) || first[0].Name != "artifact.write" || first[0].Description != "Write\n\n"+projectArchiveToolHint || first[0].InputSchema["additionalProperties"] != true {
				t.Fatal("catalog identity or explicit default changed")
			}
			projected := first[0].InputSchema
			delete(projected, "additionalProperties")
			if !reflect.DeepEqual(projected, schema) {
				t.Fatal("projection changed branch constraints or schema fields")
			}
			projected["type"] = "modified returned root"
			after, _ := json.Marshal(gw.services["artifact"].Tools[0].InputSchema)
			if string(before) != string(after) {
				t.Fatal("listing or returned root mutation changed registered schema")
			}
		})
	}
}

func TestGatewayComposedSchemaExplicitRestrictions(t *testing.T) {
	for _, raw := range []string{
		`null`,
		`{"type":"string","oneOf":[{"const":"x"}]}`,
		`{"type":"object","properties":{"text":{"type":"string"}}}`,
		`{"type":"object","oneOf":[]}`,
		`{"type":"object","oneOf":[{}],"additionalProperties":false}`,
		`{"type":"object","oneOf":[{}],"additionalProperties":true}`,
		`{"type":"object","oneOf":[{}],"additionalProperties":{"type":"string"}}`,
		`{"type":"object","allOf":[{"properties":{"text":{"type":"string"}}}],"unevaluatedProperties":false}`,
		`{"type":"object","anyOf":[{}],"unevaluatedProperties":{"type":"string"}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var schema map[string]any
			if err := json.Unmarshal([]byte(raw), &schema); err != nil {
				t.Fatal(err)
			}
			if got := explicitComposedObjectDefault(schema); !reflect.DeepEqual(got, schema) {
				t.Fatalf("explicit restriction or unrelated schema changed: %s", raw)
			}
		})
	}
}

func TestGatewayComposedSchemaArtifactModes(t *testing.T) {
	data, err := os.ReadFile("testdata/desktop-artifact-tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var tools []ToolDefinition
	if err := json.Unmarshal(data, &tools); err != nil {
		t.Fatal(err)
	}
	var original map[string]any
	for _, tool := range tools {
		if tool.Name == "artifact.write" {
			original = tool.InputSchema
		}
	}
	if original == nil {
		t.Fatal("missing fixed Artifact write fixture")
	}
	compile := func(id string, schema map[string]any) *jsonschema.Schema {
		t.Helper()
		compiler := jsonschema.NewCompiler()
		if err := compiler.AddResource(id, schema); err != nil {
			t.Fatal(err)
		}
		out, err := compiler.Compile(id)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := compile("vf://artifact/original", original)
	after := compile("vf://artifact/projected", explicitComposedObjectDefault(original))
	for _, raw := range []string{
		`{"mode":"text","write_id":"01a22bbe-30cf-79b4-b42b-f55441803101","source":{"kind":"user_edit","project_id":"01a22b1a-38e4-714d-89ed-7f5c345bf043"},"mime":"application/json","text":"{}"}`,
		`{"mode":"prepare","write_id":"01a22bbe-30cf-79b4-b42b-f55441803101","source":{"kind":"user_import","project_id":"01a22b1a-38e4-714d-89ed-7f5c345bf043"},"mime":"application/json","size":2,"sha256":"44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a"}`,
		`{"mode":"commit","upload_id":"01a22bbe-30cf-79b4-b42b-f55441803101"}`,
		`{"mode":"status","upload_id":"01a22bbe-30cf-79b4-b42b-f55441803101"}`,
	} {
		var valid map[string]any
		if err := json.Unmarshal([]byte(raw), &valid); err != nil {
			t.Fatal(err)
		}
		t.Run(valid["mode"].(string), func(t *testing.T) {
			for _, schema := range []*jsonschema.Schema{before, after} {
				if err := schema.Validate(valid); err != nil {
					t.Fatalf("valid mode rejected: %v", err)
				}
				for _, invalid := range []map[string]any{
					{"extra": true}, {"mode": "unknown"}, {"mode": nil},
					{"source": map[string]any{"kind": "task_output"}},
					{"write_id": "invalid"}, {"upload_id": "invalid"},
				} {
					candidate := make(map[string]any, len(valid)+1)
					for key, value := range valid {
						candidate[key] = value
					}
					for key, value := range invalid {
						candidate[key] = value
					}
					if err := schema.Validate(candidate); err == nil {
						t.Fatalf("invalid mode change accepted: %v", invalid)
					}
				}
			}
		})
	}
}
