package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMusicReadProjection(t *testing.T) {
	fixed := "vfa1_" + desktopArtifactID()
	row := `{"project_id":"p","task_id":"one","status":"completed","delivery_status":"completed","operation":"music.generate","title":"song","hidden":"private","content_rating":{"rating":"unrated","reasons":["ok"],"opaque":"private"},"artifacts":[{"artifact_id":"` + fixed + `","size":100,"media_type":"audio/wav","extra":"private"}]}`
	for _, tc := range []struct {
		name, args, body, keep string
	}{
		{"music.list", `{"project_id":"p"}`, `{"tasks":[` + row + `],"total":1,"cursor":"private"}`, "unrated"},
		{"music.result", `{"task_id":"one"}`, row, fixed},
		{"music.status", `{"task_id":"one"}`, strings.Replace(row, "delivery_status\":\"completed", "delivery_status\":\"archiving", 1), "archiving"},
		{"music.status", `{"project_id":"p","request_id":"r"}`, `{"request_id":"r","project_id":"p","task_id":"one","operation":"music.generate","private":"private"}`, "request_id"},
		{"music.status", `{"creation_spec":true}`, `{"engine":"music3","operation":"music.generate","bounds":{"seed":{"minimum":0,"maximum":12,"unknown":"private"}},"text_limits":{"lyrics":5000}}`, "maximum"},
	} {
		var args map[string]any
		if err := json.Unmarshal([]byte(tc.args), &args); err != nil {
			t.Fatal(err)
		}
		reply, ok := businessMediaReply([]byte(`{"structuredContent":`+tc.body+`,"content":[{"text":"private"}]}`), tc.name, args)
		raw, _ := json.Marshal(reply)
		if !ok || !musicReadMatches(tc.name, reply, args, "") || strings.Contains(string(raw), "private") || strings.Count(string(raw), tc.keep) != 2 {
			t.Fatalf("%s: %s", tc.name, raw)
		}
		if tc.keep == "archiving" && strings.Contains(string(raw), fixed) {
			t.Fatal("pending output exposed")
		}
		if args["creation_spec"] == true {
			continue
		}
		if musicReadMatches(tc.name, reply, args, "other") {
			t.Fatal("wrong project", tc.name)
		}
		if tc.name != "music.list" {
			args["task_id"] = "other"
			if args["request_id"] != nil {
				args["request_id"] = "other"
			}
			if musicReadMatches(tc.name, reply, args, "") {
				t.Fatal("wrong locator", tc.name)
			}
		}
	}
}
