package mcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVideoContentTransfer(t *testing.T) {
	t.Setenv("STUDIO_VIDEO_TOKEN", "internal-video")
	t.Setenv("VIDEO_MCP_BEARER_TOKEN", "")
	t.Setenv("STUDIO_BEARER_TOKEN", "external-studio")
	path := "/artifacts/art_" + strings.Repeat("a", 32) + "/content"
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Path != path || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer internal-video" || r.Header.Get("Cookie") != "" || r.Header.Get("X-User-Id") != "verified-user" {
			t.Error("incorrect destination or leaked credentials")
		}
		if v, ok := r.Header["Range"]; ok && (len(v) != 1 || v[0] == "") {
			t.Error("empty or duplicate range")
		}
		http.ServeContent(w, r, "clip.mp4", time.Time{}, strings.NewReader("video-bytes"))
	}))
	defer upstream.Close()
	g := NewGatewayWithClient(nil)
	g.services["video"] = ServiceRegistration{Endpoint: upstream.URL + "/mcp", Tools: []ToolDefinition{{Name: "video.result"}}}
	for _, header := range []string{"", "bytes=0-4", "bytes=500-"} {
		if _, status, err := g.VideoContent(t.Context(), path, header, nil); status != 410 || err == nil || calls != 0 {
			t.Fatal("legacy video download reached upstream")
		}
	}
	for _, bad := range []string{"/v2/artifacts/id/content", "/runtime-artifacts/art_" + strings.Repeat("a", 32) + "/content", path + "?url=http://other", strings.Replace(path, "art_", "../", 1)} {
		if _, status, err := g.VideoContent(t.Context(), bad, "", nil); status != 400 || err == nil {
			t.Fatal("invalid route accepted", bad)
		}
	}
}
