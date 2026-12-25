package mcp

import "testing"

func TestSiteToolScope(t *testing.T) {
	for _, name := range []string{"project.list", "project.create", "project.future_operation", "image.generate", "speech.list", "music.generate", "world.register", "artifact.write"} {
		if !siteBusinessTool(name) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"identity.issue", "operations.read", "admin.add", "organization.manage", "channel.edit", "payment.create", "key.create", "newdomain.write", "project."} {
		if siteBusinessTool(name) {
			t.Fatal(name)
		}
	}
}

func TestSiteOAuthMusicCatalogParity(t *testing.T) {
	var catalog []ToolDefinition
	for _, name := range desktopMusicNames {
		catalog = append(catalog, ToolDefinition{Name: name})
	}
	for _, name := range []string{"asset.admin", "workflow.manage", "voice.issue_key", "operations.read"} {
		catalog = append(catalog, ToolDefinition{Name: name})
	}
	visible := SiteTools(catalog)
	expected := desktopMusicNames[1:] // the legacy snapshot begins with asset.import
	if desktopMusicNames[0] != "asset.import" || len(visible) != len(expected) {
		t.Fatalf("expected %d music operations, got %d", len(expected), len(visible))
	}
	for i, name := range expected {
		if visible[i].Name != name {
			t.Fatalf("expected %q, got %q", name, visible[i].Name)
		}
	}
}
