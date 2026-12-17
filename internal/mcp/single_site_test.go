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
