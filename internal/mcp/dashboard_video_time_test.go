package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestProjectFilmTiming(t *testing.T) {
	id := desktopArtifactID
	task := "vec-20261226000000-0001"
	p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	v := project.ContentVersion{SchemaVersion: 2, ContentRef: project.ContentRef{StoreID: id(), ArtifactID: id(), VersionID: id()}, Size: 5,
		SHA256: strings.Repeat("a", 64), MIME: "video/mp4", OrganizationID: p.OrganizationID,
		Source: project.Source{RunID: task, Kind: "task_output", ServiceID: "video", ProjectID: id()}}
	data := map[string]any{"project_id": v.Source.ProjectID, "task_id": task, "video_task_id": task, "status": "succeeded",
		"artifact_id": "vfa1_" + v.VersionID, "media": map[string]any{"size": 5, "sha256": v.SHA256}, "prompt": "private",
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:03:00Z", "completed_at": "2026-01-01T00:03:00Z"}
	g := NewGatewayWithClient(nil)
	g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: "https://video.invalid/mcp", Tools: []ToolDefinition{{Name: "video.result"}}}
	t.Setenv("STUDIO_VIDEO_TOKEN", strings.Repeat("v", 48))
	g.httpClient = &http.Client{Transport: contentTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/api/tasks/"+task || r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID {
			t.Fatal("unexpected video request")
		}
		body, _ := json.Marshal(data)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	read := func() []int64 { return g.VideoWindow(t.Context(), p, task, v) }
	const start = 1767225600000
	if w := read(); !slices.Equal(w, []int64{start, start + 180000}) {
		t.Fatal("legacy bounds", w)
	}
	data["completed_at"] = "2026-01-01T00:02:00Z"
	if w := read(); !slices.Equal(w, []int64{start + 120000, start + 120000}) {
		t.Fatal("completed", w)
	}
	data["timing"] = map[string]any{"generation_completed_at": "2026-01-01T00:01:00Z"}
	if w := read(); !slices.Equal(w, []int64{start + 60000, start + 60000}) {
		t.Fatal("generated", w)
	}
	for k, bad := range map[string]any{"project_id": id(), "status": "failed", "task_id": "other", "video_task_id": "other", "artifact_id": "vfa1_" + id(), "media": nil, "updated_at": "bad", "completed_at": "2025-12-01T00:00:00Z", "timing": map[string]any{"generation_completed_at": "2026-01-01T00:02:01Z"}} {
		saved := data[k]
		data[k] = bad
		if w := read(); w != nil {
			t.Fatal(k, w)
		}
		data[k] = saved
	}
}

func TestProjectFilmReceipt(t *testing.T) {
	id := desktopArtifactID
	p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	task := "video_task_" + strings.Repeat("a", 32)
	src := project.Source{Kind: "task_output", ProjectID: id(), ServiceID: "video", RunID: "video_order_" + strings.Repeat("b", 32)}
	v := project.ContentVersion{SchemaVersion: 2, ContentRef: project.ContentRef{StoreID: id(), ArtifactID: id(), VersionID: id()},
		OrganizationID: p.OrganizationID, VersionNo: 1, CreatedAt: time.Now(), CreatedBy: id(), Size: 5, MIME: "video/mp4", SHA256: strings.Repeat("a", 64), Source: src}
	film := MemberFilm{Task: task, Project: src.ProjectID, Fixed: "vfa1_" + v.VersionID, Source: src, SHA: v.SHA256, Size: v.Size}
	g := NewGatewayWithClient(nil)
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: "https://artifact.invalid/mcp", Tools: []ToolDefinition{{Name: "artifact.read"}}}
	g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: "https://video.invalid/mcp", Tools: []ToolDefinition{{Name: "video.result"}}}
	t.Setenv("STUDIO_ARTIFACT_URL", "https://artifact.invalid")
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("s", 48))
	t.Setenv("STUDIO_VIDEO_TOKEN", strings.Repeat("v", 48))
	resolves := 0
	g.httpClient = &http.Client{Transport: contentTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID {
			t.Fatal("actor")
		}
		var data any
		switch r.Method + " " + r.URL.Path {
		case "GET /api/tasks/" + task + "/receipt":
			data = film
		case "POST /v2/artifacts/media/resolve":
			var req map[string]string
			if json.NewDecoder(r.Body).Decode(&req) != nil || req["artifact_id"] != film.Fixed || req["project_id"] != src.ProjectID {
				t.Fatal("scope")
			}
			resolves++
			data = v
		default:
			t.Fatal("unexpected request")
		}
		body, _ := json.Marshal(data)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	read := func() int {
		got, status, err := g.ProjectVideoMedia(t.Context(), p, src.ProjectID, task)
		if status == 200 && (err != nil || got.ContentRef != v.ContentRef) {
			t.Fatal("wrong fixed output")
		}
		return status
	}
	if status := read(); status != 200 || resolves != 1 {
		t.Fatal("receipt", status, resolves)
	}
	film.Task = "video_task_" + strings.Repeat("c", 32)
	if read() != 403 || resolves != 1 {
		t.Fatal("unrelated task resolved")
	}
	film.Task = task
	film.SHA = strings.Repeat("c", 64)
	if read() == 200 {
		t.Fatal("accepted mismatched output")
	}
	if _, status, _ := g.VideoMedia(t.Context(), p, src.ProjectID, task, "", ""); status != 400 {
		t.Fatal("fixed version required")
	}
}
