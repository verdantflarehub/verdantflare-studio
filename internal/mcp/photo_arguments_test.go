package mcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func photoToolFixture(name string) ToolDefinition {
	fixed := fixedMusicBindingFixture().InputSchema["properties"].(map[string]any)["artifact_id"]
	props := map[string]any{"project_id": map[string]any{"type": "string"}}
	required := []any{"project_id"}
	if name == "tryon.create" {
		props["person"] = map[string]any{"oneOf": []any{map[string]any{
			"properties": map[string]any{"artifact_id": fixed, "consent": map[string]any{"const": true}},
			"required":   []any{"artifact_id", "consent"},
		}}}
		required = append(required, "person")
	} else {
		props["source_artifact_id"] = fixed
		required = append(required, "source_artifact_id")
		if name == "photocraft.composite_patch" {
			props["patch_artifact_id"], props["mask_artifact_id"] = fixed, fixed
			required = append(required, "patch_artifact_id")
		}
	}
	return ToolDefinition{Name: name, InputSchema: map[string]any{"properties": props, "required": required}}
}

func TestPhotoMediaAdmission(t *testing.T) {
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer peer.Close()
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	fixed := "vfa1_" + desktopArtifactID()
	for _, tc := range []struct {
		name      string
		good, bad map[string]any
	}{
		{"tryon.create", map[string]any{"person": map[string]any{"artifact_id": fixed, "consent": true}}, map[string]any{"person": map[string]any{"upload": map[string]any{}, "consent": true}}},
		{"tryon.create", map[string]any{"person": map[string]any{"asset_id": desktopArtifactID(), "asset_version_id": desktopArtifactID()}}, map[string]any{"person": map[string]any{"artifact_id": fixed, "consent": false}}},
		{"photocraft.color_grade", map[string]any{"source_artifact_id": fixed, "lut_file": "film.cube"}, map[string]any{"source_artifact_id": fixed, "source_file_id": "old"}},
		{"photocraft.composite_patch", map[string]any{"source_artifact_id": fixed, "patch_artifact_id": fixed}, map[string]any{"source_artifact_id": fixed, "patch_artifact_id": "old"}},
	} {
		domain, _, _ := strings.Cut(tc.name, ".")
		quote := domain + ".budget"
		g := NewGatewayWithClient(nil)
		tools := []ToolDefinition{photoToolFixture(tc.name), budgetFixture(domain)}
		g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: peer.URL, Tools: tools}
		if len(g.ListTools()) != 2 {
			t.Fatal(tc.name)
		}
		for _, name := range []string{tc.name, quote} {
			for i, a := range []map[string]any{tc.good, tc.bad, {"input": []any{map[string]any{"audio_base64": "x"}}}, {"input": []any{map[string]any{"sourceFileId": "old"}}}} {
				if i > 1 {
					for key, value := range tc.good {
						a[key] = value
					}
				}
				if name == quote {
					a = map[string]any{"tool": tc.name, "arguments": a}
				}
				_, _, _, err := UnwrapInvocation(tools, map[string]any{"name": name, "arguments": a})
				if (err == nil) != (i == 0) {
					t.Fatal(name, i, err)
				}
				if i == 0 {
					continue
				}
				if _, status, _ := g.CallVerified(t.Context(), name, a, p, ""); status != 400 {
					t.Fatal(name, status)
				}
				if _, status, _ := g.call(t.Context(), name, a, nil); status != 400 {
					t.Fatal(name, status)
				}
			}
		}
		tools[0].InputSchema = nil
		if len(g.ListTools()) != 1 {
			t.Fatal("legacy definition", tc.name)
		}
		if _, _, _, err := UnwrapInvocation(tools, map[string]any{"name": quote, "arguments": map[string]any{"tool": tc.name, "arguments": tc.good}}); err == nil {
			t.Fatal("legacy quote")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("photo upstream contacted")
	}
}
