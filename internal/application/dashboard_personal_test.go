package application

import (
	"context"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestPersonalHistoryLookup(t *testing.T) {
	const id = "01900000-0000-7000-8000-000000000001"
	p := project.Principal{SubjectID: id, OrganizationID: "01900000-0000-7000-8000-000000000002", RequestID: id}
	for _, tc := range []struct{ state, project, expected string }{
		{"ready", id, id}, {"absent", "", "none"}, {"preparing", "", "none"},
		{"ready", "bad", ""}, {"absent", id, ""}, {"error", "", ""},
	} {
		g := &runTestGateway{call: func(name string, args map[string]any, principal project.Principal, scope string) any {
			if name != "project.creation_space" || principal != p || args["action"] != "lookup" || len(args) != 1 || scope != "" {
				t.Fatal("lookup must use authenticated caller only")
			}
			return map[string]any{"state": tc.state, "project_id": tc.project}
		}}
		got, err := personalProject(context.Background(), g, p)
		if got != tc.expected || (err != nil) != (tc.expected == "") {
			t.Fatalf("%s: %q %v", tc.state, got, err)
		}
	}
	if !personalHistory("music-mcp", "/music/api/dashboard") || !personalHistory("video-mcp", "/api/tasks/query") ||
		!personalHistory("image-mcp", "/api/tasks/stats") || personalHistory("image-mcp", "/api/tasks/not-a-list") ||
		personalHistory("unrelated", "/api/tasks") {
		t.Fatal("wrong dashboard scope")
	}
}
