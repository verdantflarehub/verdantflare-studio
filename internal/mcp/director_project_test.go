package mcp

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestDirectorAutoProject(t *testing.T) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	group, other, pid, rev, commit := id(), id(), id(), id(), id()
	principal := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	for _, tc := range []struct {
		route, stage string
		calls        int
	}{
		{"auto", "ready", 3}, {"group", "ready", 3}, {"personal", "ready", 3}, {"multi", "choose_destination", 1}, {"none", "no_destination", 1},
		{"missing", "invalid_locations", 1}, {"bad_group", "destination_denied", 1}, {"no_personal", "destination_denied", 1}, {"invalid", "invalid_request", 0},
		{"list_error", "list_failed", 1}, {"create_error", "create_failed", 2}, {"lost", "create_unknown", 2}, {"wrong", "readback_failed", 3}, {"readonly", "readback_failed", 3}, {"open_error", "readback_failed", 3},
	} {
		t.Run(tc.route, func(t *testing.T) {
			buf.Reset()
			args := map[string]any{"commit_id": commit, "vf_destination": "auto", "entry_text": "secret brief"}
			switch tc.route {
			case "group", "bad_group":
				args["vf_destination"] = "group"
				args["group_id"] = group
				if tc.route == "bad_group" {
					args["group_id"] = other
				}
			case "personal", "no_personal":
				args["vf_destination"] = "personal"
			case "invalid":
				args["group_id"] = group
			}
			d := DirectorUsage{}
			count := 0
			wrap := func(data any) (any, int, error) {
				b, _ := json.Marshal(map[string]any{"structuredContent": data, "isError": false})
				return json.RawMessage(b), 200, nil
			}
			result, status, _ := d.DispatchProject("project.create", args, func(op string, a map[string]any) (any, int, error) {
				count++
				if op != []string{"project.list", "project.create", "project.open"}[count-1] || a["vf_destination"] != nil {
					t.Fatal(op)
				}
				switch op {
				case "project.list":
					if a["include_creation_groups"] != true || a["limit"] != 1 {
						t.Fatal(a)
					}
					if tc.route == "list_error" {
						return nil, 502, project.ErrDependency
					}
					if tc.route == "missing" {
						return wrap(map[string]any{})
					}
					groups := []location{{group, "private team"}}
					if tc.route == "none" {
						groups = []location{}
					}
					return wrap(map[string]any{"creation_groups": groups, "can_create_personal": tc.route == "personal" || tc.route == "multi"})
				case "project.create":
					if a["commit_id"] != commit || (tc.route != "personal" && a["group_id"] != group) || (tc.route == "personal" && a["group_id"] != nil) {
						t.Fatal("wrong destination")
					}
					if tc.route == "create_error" {
						return nil, 403, project.ErrForbidden
					}
					if tc.route == "lost" {
						return nil, 502, project.ErrDependency
					}
					return wrap(receipt{Project: pid, Revision: rev})
				default:
					if a["project_id"] != pid || a["require_write"] != true {
						t.Fatal("wrong open")
					}
					if tc.route == "open_error" {
						return nil, 403, project.ErrForbidden
					}
					r := receipt{Project: pid, Revision: rev, Write: tc.route != "readonly"}
					if tc.route == "wrong" {
						r.Project = other
					}
					return wrap(r)
				}
			})
			if count != tc.calls || d.trace.stage != tc.stage {
				t.Fatalf("%d %+v", count, d.trace)
			}
			if tc.stage == "ready" {
				var data map[string]any
				if !payload(result, &data) || data["project_id"] != pid || data["commit_id"] != commit || data["can_write"] != true {
					t.Fatal("receipt")
				}
			}
			d.Record(t.Context(), principal, "project.create", status)
			if !strings.Contains(buf.String(), tc.stage) {
				t.Fatal("no trace")
			}
			for _, secret := range []string{group, pid, other, principal.SubjectID, "secret brief", "private team"} {
				if strings.Contains(buf.String(), secret) {
					t.Fatal("sensitive log")
				}
			}
		})
	}
}
func TestDirectorUnmarkedList(t *testing.T) {
	d := DirectorUsage{}
	d.DispatchProject("project.list", map[string]any{}, func(op string, a map[string]any) (any, int, error) {
		if len(a) != 0 {
			t.Fatal("legacy changed")
		}
		return map[string]any{}, 200, nil
	})
	if d.trace.stage != "groups_not_requested" || d.trace.groups != -1 {
		t.Fatal(d.trace)
	}
}
