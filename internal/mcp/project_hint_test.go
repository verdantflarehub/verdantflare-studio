package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestLiteNewProject(t *testing.T) {
	catalog := []ToolDefinition{{Name: "project.list"}, {Name: "project.create"}}
	tools := LiteTools(catalog)
	if !strings.Contains(tools[0].Description, "include_creation_groups=true") || !strings.Contains(tools[1].Description, "create_hint.commit_id") || !strings.Contains(tools[1].Description, "creative_video") || catalog[1].Description != "" {
		t.Fatal("missing lite-only project instructions")
	}
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	pid, rev := id(), id()
	original := json.RawMessage(`{"structuredContent":{"items":[],"can_create_personal":true,"creation_groups":[],"serial":9007199254740993},"isError":false,"content":[{"type":"text","text":"{}"},{"type":"text","text":"keep"}]}`)
	var d DirectorUsage
	list := func(string, map[string]any) (any, int, error) { return original, 200, nil }
	response, _, _ := d.DispatchProject("project.list", map[string]any{"include_creation_groups": true}, list)
	if _, raw := d.WithCreateHint(response, catalog[:1]).(json.RawMessage); !raw {
		t.Fatal("invisible create tool")
	}
	body := d.WithCreateHint(response, catalog).(map[string]any)
	data := body["structuredContent"].(map[string]any)
	hint := data["create_hint"].(map[string]any)
	commit, _ := hint["commit_id"].(string)
	content := body["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	if !project.ValidID(commit) || hint["entry_path"] != "README.md" || len(hint) != 2 || len(content) != 2 || !strings.Contains(text, commit) || !strings.Contains(text, "9007199254740993") {
		t.Fatal("incomplete hint or lost metadata")
	}
	if d.WithCreateHint(body, catalog).(map[string]any)["structuredContent"].(map[string]any)["create_hint"].(map[string]any)["commit_id"] != commit {
		t.Fatal("rewrote an existing hint")
	}
	next := d.WithCreateHint(response, catalog).(map[string]any)["structuredContent"].(map[string]any)["create_hint"].(map[string]any)["commit_id"]
	if commit == next {
		t.Fatal("reused ID on independent lookup")
	}
	creates := 0
	result, _, _ := d.DispatchProject("project.create", map[string]any{"vf_destination": "auto", "commit_id": commit, "entry_path": hint["entry_path"], "name": "tide", "category": "creative_video", "entry_text": "first"}, func(op string, a map[string]any) (any, int, error) {
		switch op {
		case "project.list":
			return original, 200, nil
		case "project.create":
			creates++
			if a["commit_id"] != commit || a["entry_path"] != "README.md" || a["group_id"] != nil || a["create_hint"] != nil || a["vf_destination"] != nil {
				t.Fatal(a)
			}
		case "project.open":
			if a["project_id"] != pid {
				t.Fatal(a)
			}
		default:
			t.Fatal(op)
		}
		return map[string]any{"structuredContent": map[string]any{"project_id": pid, "revision_id": rev, "can_write": true}}, 200, nil
	})
	if creates != 1 || result.(map[string]any)["structuredContent"].(map[string]any)["state"] != "ready" {
		t.Fatal(result)
	}
}

func TestLiteHintNotAnAuthorization(t *testing.T) {
	for _, tc := range []struct {
		requested bool
		data      string
		want      bool
	}{
		{false, `{"creation_groups":[],"can_create_personal":true}`, false},
		{true, `{"creation_groups":[],"can_create_personal":false}`, false},
		{true, `{"creation_groups":[]}`, false},
		{true, `{"creation_groups":[{"group_id":"invalid","name":"demo"}],"can_create_personal":true}`, false},
		{true, `{"creation_groups":[{"group_id":"0193321d-3352-7085-84fb-3e4ca6b20414","name":"demo"}],"can_create_personal":false}`, true},
	} {
		var d DirectorUsage
		reply := map[string]any{"structuredContent": json.RawMessage(tc.data)}
		raw, _ := json.Marshal(reply)
		response, _, _ := d.DispatchProject("project.list", map[string]any{"include_creation_groups": tc.requested}, func(string, map[string]any) (any, int, error) { return json.RawMessage(raw), 200, nil })
		out, _ := json.Marshal(d.WithCreateHint(response, []ToolDefinition{{Name: "project.create"}}))
		if strings.Contains(string(out), "create_hint") != tc.want || strings.Contains(string(out), "vf_destination") {
			t.Fatal(tc)
		}
	}
}

func TestLiteProjectRepairBeforeCreate(t *testing.T) {
	for _, tc := range []struct{ commit, path, field string }{
		{uuid.NewString(), "project.json", "commit_id"},
		{"01912345678912345678912345678", "README.md", "commit_id"},
		{uuid.Must(uuid.NewV7()).String(), "project.json", "entry_path"},
	} {
		var d DirectorUsage
		r, _, _ := d.DispatchProject("project.create", map[string]any{"vf_destination": "personal", "entry_path": tc.path, "commit_id": tc.commit}, func(string, map[string]any) (any, int, error) {
			t.Fatal("invalid request forwarded")
			return nil, 0, nil
		})
		data := r.(map[string]any)["structuredContent"].(map[string]any)
		if data["state"] != "invalid_request" || data["field"] != tc.field || data["hint"] == nil {
			t.Fatal(data)
		}
	}
}

func TestFilmCommissionSelectsBySubject(t *testing.T) {
	for _, cue := range []string{"本镜具体难点", "可见变化", "触发剪点", "人物戏", "缺少例证前提就拒用", "最多换问一次", "stage=plan 传用户原话", "连续自然单镜", "不能以连续动作代替"} {
		if !strings.Contains(filmCommission, cue) {
			t.Error(cue)
		}
	}
	if !strings.Contains(natureWorkflow, "UUIDv7 作 operation_id") || !strings.Contains(natureWorkflow, "不传 parent 和 shot") {
		t.Error("missing draft and approval parameter constraints")
	}
	if strings.Contains(filmCommission, "离场时应跟随谁") {
		t.Error("injected a character question")
	}
}
