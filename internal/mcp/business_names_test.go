package mcp

import "testing"

func TestBusinessDirectoryVersions(t *testing.T) {
	for _, values := range [][]string{{""}, {"3"}, {"1", "2"}, {"2", "2"}, {"1,2"}} {
		if _, ok := DirectoryVersion(values); ok {
			t.Fatal(values)
		}
	}
	for _, values := range [][]string{nil, {"1"}, {"2"}} {
		modern, ok := DirectoryVersion(values)
		if !ok || modern != (len(values) > 0 && values[0] == "2") {
			t.Fatal(values)
		}
	}
	if len(businessNames) != 24 {
		t.Fatal(len(businessNames))
	}
	for old, current := range businessNames {
		t.Run(current, func(t *testing.T) {
			src := []ToolDefinition{{Name: old, Description: "original"}, {Name: old}, {Name: current, Description: "collision"}}
			modern := BusinessDirectory(src, true)
			if old == "project.thumbnail" {
				if len(modern) != 0 || len(BusinessDirectory(src, false)) != 0 {
					t.Fatal("retired preview advertised")
				}
				return
			}
			if len(modern) != 1 || modern[0].Name != current || modern[0].Description != "original" || src[0].Name != old {
				t.Fatal(modern)
			}
			legacy := BusinessDirectory(src, false)
			if len(legacy) != 1 || legacy[0].Name != old {
				t.Fatal(legacy)
			}
			portable, err := PortableTools(modern)
			if err != nil || portable.Canonical[portable.Tools[0].Name] != current {
				t.Fatal(err)
			}
			for _, name := range []string{old, current} {
				args := map[string]any{"name": name, "arguments": map[string]any{"id": "original"}}
				op, data, _, err := UnwrapInvocation(src, args)
				if err != nil || op != old || data["id"] != "original" {
					t.Fatal(op, err)
				}
				if _, _, _, err = UnwrapInvocation(src[2:], args); err == nil {
					t.Fatal("unregistered operation")
				}
			}
		})
	}
}

func TestRestrictedBusinessDirectory(t *testing.T) {
	var tools []ToolDefinition
	for _, domain := range []string{"project", "world"} {
		for _, name := range desktopDomainNames[domain] {
			tools = append(tools, ToolDefinition{Name: name})
		}
	}
	if len(BusinessDirectory(tools, true)) != len(tools) {
		t.Fatal("scope changed")
	}
	for _, denied := range []string{"asset.permission.grant", "asset.permission.revoke", "project.workspace.delete", "project.workspace.restore"} {
		if ResolveBusinessName(denied, tools) != "" {
			t.Fatal(denied)
		}
	}
	for _, other := range []string{"asset.import", "asset.library.delete", "worldmirror.reconstruct"} {
		if IsBusinessAlias(other) {
			t.Fatal(other)
		}
	}
	page, err := Discover(BusinessDirectory(tools, true), map[string]any{"domain": "asset"})
	if err != nil || page.(map[string]any)["structuredContent"].(map[string]any)["total"] != 4 {
		t.Fatal(page, err)
	}
}
