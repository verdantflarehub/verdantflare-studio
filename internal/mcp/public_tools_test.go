package mcp

import "testing"

func TestFivePublicBudgets(t *testing.T) {
	wants := []string{"video.budget", "image.budget", "music.budget", "world.budget", "speech.budget", "project.list", "videoh3.generate", "resources.repair_app_database"}
	var input []ToolDefinition
	for _, n := range append(wants, "budget", "project.budget", "artifact.budget", "blender.budget", "resources.budget", "comfyui.budget", "acestep.budget", "new.budget") {
		input = append(input, ToolDefinition{Name: n})
	}
	got := PublicTools(input)
	if len(got) != len(wants) {
		t.Fatal(got)
	}
	for i, w := range wants {
		if got[i].Name != w {
			t.Fatal(got)
		}
	}
}
