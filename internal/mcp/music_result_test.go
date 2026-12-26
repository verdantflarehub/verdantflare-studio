package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMusicBindingProjection(t *testing.T) {
	id, digest := "vfa1_"+desktopArtifactID(), strings.Repeat("a", 64)
	for _, src := range []map[string]any{
		{"kind": "project_file", "revision_id": "rev"},
		{"kind": "project_file", "revision_id": "rev", "file_id": "file"},
		{"kind": "speech_output", "task_id": "speech", "output_name": "voice.wav"},
	} {
		args := map[string]any{"artifact_id": id, "project_id": "p", "expected_sha256": strings.ToUpper(digest), "filename": "renamed.wav", "source": src}
		source := map[string]any{"private": "private"}
		for k, v := range src {
			source[k] = v
		}
		if src["kind"] == "speech_output" {
			source["speech_review_at_import"] = map[string]any{"candidate_state": nil, "listening_review": "review", "extra": "private"}
		}
		track := map[string]any{"artifact_id": id, "sha256": digest, "size": 44, "media_type": "audio/wav", "filename": "original.wav", "extra": "private"}
		obj := map[string]any{"artifact_id": id, "project_id": "p", "source": source, "artifacts": []any{track}, "status": "completed", "operation": "music.audio.bind", "extra": "private"}
		check := func(valid, failed bool) {
			t.Helper()
			raw, _ := json.Marshal(map[string]any{"structuredContent": obj, "isError": failed})
			out, ok := businessMediaReply(raw, "music.audio.bind", args)
			b, _ := json.Marshal(out)
			if ok != valid || strings.Contains(string(b), "private") || failed && strings.Contains(string(b), id) ||
				ok && !failed && src["kind"] == "speech_output" && !strings.Contains(string(b), "listening_review") {
				t.Fatalf("invalid projection %s", b)
			}
		}
		check(true, false)
		check(true, true)
		change := func(row map[string]any, k string, v any) {
			t.Helper()
			old := row[k]
			row[k] = v
			check(false, false)
			row[k] = old
		}
		for _, row := range []map[string]any{obj, track} {
			change(row, "artifact_id", "vfa1_"+desktopArtifactID())
		}
		change(obj, "project_id", "other")
		change(obj, "artifacts", []any{track, track})
		change(obj, "status", "pending")
		change(track, "sha256", strings.Repeat("b", 64))
		change(track, "filename", "../voice.wav")
		change(track, "media_type", "audio/mpeg")
		change(track, "size", 0)
		for key := range src {
			change(source, key, "different")
		}
	}
}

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
