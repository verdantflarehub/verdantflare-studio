package mcp

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMediaModesDiscovery(t *testing.T) {
	tools := append(shotTools(), ToolDefinition{Name: "music.generate"}, speechRegistrationTool("speech.create"), ToolDefinition{Name: "video.create"})
	search := func(catalog []ToolDefinition, args map[string]any) map[string]any {
		t.Helper()
		r, err := Discover(catalog, args)
		if err != nil {
			t.Fatal(err)
		}
		return r.(map[string]any)["structuredContent"].(map[string]any)
	}
	for q, want := range map[string]string{"出图": "image.create", "生成视频": "video.create", "图生视频": "image.result", "舞蹈": "video.create", "音乐": "music.generate", "配音": "speech.create"} {
		r := search(tools, map[string]any{"query": q})
		if r["workflow"] != nil || r["direction"] != nil {
			t.Fatalf("unexpected direction for %s", q)
		}
		found := false
		for _, v := range r["tools"].([]any) {
			name := v.(map[string]string)["name"]
			if name == "project.skill_guide" || name == "video.production_shoot" || name == "project.production_apply" {
				t.Errorf("unexpected director route %s in %s", name, q)
			}
			found = found || name == want
		}
		if !found {
			t.Errorf("missing %s in %s", want, q)
		}
	}
	for _, q := range []string{"电影感", "不要电影导演", "导演说别回头", "拍一段电影感十足的广告"} {
		if r := search(tools, map[string]any{"query": q}); r["workflow"] != nil {
			t.Errorf("style, negation or content triggered %q", q)
		}
	}
	for _, q := range []string{"电影导演", "电影总导演"} {
		r := search(tools, map[string]any{"query": q})
		w, _ := r["workflow"].(string)
		if !strings.Contains(w, "project.skill_guide") || !strings.Contains(w, "role=director-film") || !strings.Contains(w, "stage=story") || !strings.Contains(w, "自然单镜") {
			t.Errorf("no role reading for %s: %v", q, r)
		}
		if without := search([]ToolDefinition{{Name: "video.create"}}, map[string]any{"query": q}); without["workflow"] != nil || without["total"] != 0 {
			t.Error("invisible tool advertised")
		}
	}
	if r := search(tools, map[string]any{"name": "video.create"}); r["workflow"] != nil {
		t.Error("exact lookup supplied a workflow")
	}
	for _, v := range LiteTools(tools) {
		if v.Name == DiscoverTools && (strings.Contains(v.Description, "read director guidance first") || !strings.Contains(v.Description, "默认直出")) {
			t.Fatal(v.Description)
		}
	}
}

func TestMediaModesDirectDispatch(t *testing.T) {
	for _, c := range []struct{ name, field, content string }{
		{"video.create", "prompt", "电影感的群舞，六位舞者同时交叉换位"},
		{"image.create", "prompt", "修正角色串脸"},
		{"music.generate", "lyrics", "请电影导演拍一场雨"},
		{"speech.create", "text", "请电影导演执导，来，开始。"},
	} {
		t.Run(c.name, func(t *testing.T) {
			domain, _, _ := strings.Cut(c.name, ".")
			const token = "loopback-only"
			t.Setenv("STUDIO_"+strings.ToUpper(domain)+"_TOKEN", token)
			args := map[string]any{c.field: c.content, "idempotency_key": "same-key"}
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				var msg struct {
					Params struct {
						Name      string
						Arguments map[string]any
					}
				}
				if json.NewDecoder(r.Body).Decode(&msg) != nil || msg.Params.Name != c.name || !reflect.DeepEqual(msg.Params.Arguments, args) {
					t.Errorf("changed %v", msg)
				}
				if r.Header.Get("X-User-Id") != "caller" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-VF-Creation-Direction") != "" {
					t.Error("incorrect auth or unexpected direction")
				}
				io.WriteString(w, `{"jsonrpc":"2.0","id":"req","result":{"structuredContent":{"task_id":"one"},"content":[]}}`)
			}))
			defer server.Close()
			g := NewGatewayWithClient(nil)
			tools := []ToolDefinition{{Name: c.name}}
			if domain == "speech" {
				tools[0] = speechRegistrationTool(c.name)
			}
			g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: server.URL + "/mcp", Tools: tools}
			for i := 0; i < 2; i++ {
				name, inputs := c.name, args
				if i == 1 {
					var err error
					name, inputs, _, err = UnwrapInvocation(tools, map[string]any{"name": name, "arguments": inputs})
					if err != nil {
						t.Fatal(err)
					}
				}
				result, status, err := g.call(t.Context(), name, inputs, map[string]string{"X-User-Id": "caller", "X-Request-Id": "req"})
				blob, _ := json.Marshal(result)
				if err != nil || status != 200 || hits.Load() != int32(i+1) || strings.Contains(string(blob), "verdantflare.com/direction") {
					t.Fatalf("unexpected dispatch %v %d %d", err, status, hits.Load())
				}
			}
		})
	}
}

func TestMediaModesVideoPage(t *testing.T) {
	const task = "vec-20261223010101-0001"
	const url = "https://studio.example.org/mcp"
	const page = "https://studio.example.org/#/apps/video-mcp/tasks/" + task
	args := map[string]any{"task_id": task}
	data := map[string]any{"task_id": task, "video_task_id": task, "artifact_id": "art_1", "status": "succeeded"}
	check := func(origin, tool string, in, body map[string]any, failed, want bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"isError": failed, "structuredContent": body, "content": []any{}})
		result := AddShotLink(origin, tool, in, json.RawMessage(raw))
		if !want {
			if !reflect.DeepEqual(result, json.RawMessage(raw)) {
				t.Errorf("unexpected link for %v %v", in, body)
			}
			return
		}
		r, ok := result.(map[string]any)
		if !ok || r["structuredContent"].(map[string]any)["playback_url"] != page || !strings.Contains(r["content"].([]any)[0].(map[string]any)["text"].(string), page) {
			t.Errorf("wrong reply: %s", result)
		}
	}
	for _, tool := range []string{"video.status", "video.result"} {
		check(url, tool, args, data, false, true)
		check(url, tool, map[string]any{"video_task_id": task}, data, false, true)
		check(url, tool, args, data, true, false)
		check(url+"?from=external", tool, args, data, false, false)
		check(url, tool, map[string]any{"task_id": task, "execution_proof_only": true}, data, false, false)
		for _, patch := range []map[string]any{{"task_id": "changed"}, {"video_task_id": "changed"}, {"status": "running"}, {"error": "failed"}, {"status": "failed"}, {"artifact_id": ""}} {
			d := maps.Clone(data)
			maps.Copy(d, patch)
			check(url, tool, args, d, false, false)
		}
		d := maps.Clone(data)
		d["task_id"], d["video_task_id"] = "../other", "../other"
		check(url, tool, map[string]any{"task_id": "../other"}, d, false, false)
	}
}
