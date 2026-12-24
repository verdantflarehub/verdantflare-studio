package mcp

import (
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"maps"
	"strings"
)

// Only these aggregates reach the operator log. A count of -1 means unknown.
type projectTrace struct {
	stage                      string
	groups                     int
	requested, group, personal bool
	list, create, open         int
}

type directorCall func(string, map[string]any) (any, int, error)
type location struct {
	ID   string `json:"group_id"`
	Name string `json:"name"`
}
type locations struct {
	Groups   []location `json:"creation_groups"`
	Personal *bool      `json:"can_create_personal"`
}
type receipt struct {
	Project  string `json:"project_id"`
	Revision string `json:"revision_id"`
	Write    bool   `json:"can_write"`
}

func payload(value any, dst any) bool {
	b, e := json.Marshal(value)
	var v struct {
		Data   json.RawMessage `json:"structuredContent"`
		Failed bool            `json:"isError"`
	}
	return e == nil && json.Unmarshal(b, &v) == nil && !v.Failed && json.Unmarshal(v.Data, dst) == nil
}
func (t *projectTrace) readGroups(value any) (locations, bool) {
	var v locations
	if !payload(value, &v) || v.Groups == nil || v.Personal == nil {
		return locations{}, false
	}
	seen := map[string]bool{}
	for _, g := range v.Groups {
		if !project.ValidID(g.ID) || strings.TrimSpace(g.Name) == "" || seen[g.ID] {
			return locations{}, false
		}
		seen[g.ID] = true
	}
	t.groups = len(v.Groups)
	t.personal = *v.Personal
	return v, true
}

// DispatchProject preserves the original service schemas and authentication
// paths. Every subcall goes through the same verified transport as a manual call.
func (d *DirectorUsage) DispatchProject(name string, args map[string]any, call directorCall) (any, int, error) {
	if name != "project.list" && name != "project.create" {
		return call(name, args)
	}
	t := &projectTrace{groups: -1}
	d.trace = t
	if name == "project.list" {
		t.requested, _ = args["include_creation_groups"].(bool)
		v, status, e := call(name, args)
		t.list = status
		t.stage = "list_failed"
		if e == nil && status == 200 {
			t.stage = "groups_not_requested"
			if t.requested {
				t.stage = "invalid_locations"
				if _, ok := t.readGroups(v); ok {
					t.stage = "listed"
				}
			}
		}
		return v, status, e
	}
	_, t.group = args["group_id"]
	mode, auto := args["vf_destination"]
	if !auto {
		v, status, e := call(name, args)
		t.create = status
		t.stage = "create_failed"
		var r receipt
		if e == nil && status == 200 && payload(v, &r) && project.ValidID(r.Project) {
			t.stage = "created"
		}
		return v, status, e
	}
	reply := func(state string, fields map[string]any) (any, int, error) {
		t.stage = state
		if fields == nil {
			fields = map[string]any{}
		}
		fields["state"] = state
		b, _ := json.Marshal(fields)
		return map[string]any{"content": []map[string]string{{"type": "text", "text": string(b)}}, "structuredContent": fields, "isError": state != "ready"}, 200, nil
	}
	id, _ := args["group_id"].(string)
	commit, _ := args["commit_id"].(string)
	if !project.ValidID(commit) {
		return reply("invalid_request", map[string]any{"field": "commit_id", "hint": "需要小写 UUIDv7。新建可从 project.list(include_creation_groups=true) 取 create_hint.commit_id。已投送的请求保持原号。"})
	}
	if path, present := args["entry_path"]; present {
		entry, _ := path.(string)
		lower := strings.ToLower(entry)
		if !strings.HasSuffix(lower, ".md") && !strings.HasSuffix(lower, ".txt") {
			return reply("invalid_request", map[string]any{"field": "entry_path", "hint": "入口文件限 .md 或 .txt，例如 README.md。保持同一 commit_id。"})
		}
	}
	if (mode != "auto" && mode != "group" && mode != "personal") || (mode == "group") != t.group || t.group && !project.ValidID(id) {
		return reply("invalid_request", nil)
	}
	t.requested = true
	v, status, e := call("project.list", map[string]any{"include_creation_groups": true, "limit": 1})
	t.list = status
	if e != nil || status != 200 {
		t.stage = "list_failed"
		return v, status, e
	}
	choices, ok := t.readGroups(v)
	if !ok {
		return reply("invalid_locations", nil)
	}
	if t.groups == 0 && !t.personal {
		return reply("no_destination", nil)
	}
	request := maps.Clone(args)
	delete(request, "vf_destination")
	switch mode {
	case "auto":
		if t.groups > 1 || t.groups == 1 && t.personal {
			return reply("choose_destination", map[string]any{"creation_groups": choices.Groups, "can_create_personal": t.personal})
		}
		if t.groups == 1 {
			request["group_id"] = choices.Groups[0].ID
			t.group = true
		}
	case "group":
		allowed := false
		for _, g := range choices.Groups {
			if g.ID == id {
				allowed = true
			}
		}
		if !allowed {
			return reply("destination_denied", nil)
		}
	case "personal":
		if !t.personal {
			return reply("destination_denied", nil)
		}
	}
	v, status, e = call(name, request)
	t.create = status
	if e != nil || status != 200 {
		t.stage = "create_failed"
		if status >= 500 || status == 0 {
			t.stage = "create_unknown"
		}
		return v, status, e
	}
	var created receipt
	if !payload(v, &created) || !project.ValidID(created.Project) || !project.ValidID(created.Revision) {
		return reply("create_unknown", nil)
	}
	// Never represent a read failure as a failed write or issue a second create.
	v, status, e = call("project.open", map[string]any{"project_id": created.Project, "require_write": true})
	t.open = status
	if e != nil || status != 200 {
		t.stage = "readback_failed"
		return v, status, e
	}
	var opened receipt
	fields := map[string]any{"project_id": created.Project, "created_revision_id": created.Revision, "commit_id": commit}
	if !payload(v, &opened) || !opened.Write || opened.Project != created.Project || !project.ValidID(opened.Revision) {
		return reply("readback_failed", fields)
	}
	fields["revision_id"] = opened.Revision
	fields["can_write"] = true
	if t.group {
		fields["group_id"] = request["group_id"]
	}
	return reply("ready", fields)
}
