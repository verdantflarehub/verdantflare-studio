package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestCopyMemberFilm(t *testing.T) {
	id := desktopArtifactID
	p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	task := "video_task_" + strings.Repeat("a", 32)
	src := project.Source{Kind: "task_output", ProjectID: id(), ServiceID: "video", RunID: "video_order_" + strings.Repeat("b", 32)}
	v := project.ContentVersion{SchemaVersion: 2, ContentRef: project.ContentRef{StoreID: id(), ArtifactID: id(), VersionID: id()}, OrganizationID: p.OrganizationID, VersionNo: 1, CreatedAt: time.Now(), CreatedBy: id(), Size: 5, MIME: "video/mp4", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("movie"))), Source: src}
	film := MemberFilm{Task: task, Project: src.ProjectID, Fixed: "vfa1_" + v.VersionID, Source: src, SHA: v.SHA256, Size: 5}
	body := "movie"
	reads := 0
	revoked := false
	replaceOnDownload := false
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID {
			t.Error("actor")
		}
		switch r.URL.Path {
		case "/api/tasks/" + task + "/receipt", "/api/tasks/" + task + "/order/original", "/api/tasks/" + task + "/order/corrected":
			if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("v", 48) || r.Method != "GET" {
				t.Error("wrong Video request")
			}
			if revoked {
				w.WriteHeader(403)
				return
			}
			json.NewEncoder(w).Encode(film)
		case "/v2/artifacts/media/resolve":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		case "/v2/artifacts/" + v.VersionID + "/content":
			reads++
			if replaceOnDownload {
				film.Fixed = "vfa1_" + id()
			}
			if r.URL.Query().Get("store_id") != v.StoreID || r.URL.Query().Get("artifact_id") != v.ArtifactID {
				t.Error("ref")
			}
			w.Write([]byte(body))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	g.httpClient = peer.Client()
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.read"}}}
	t.Setenv("STUDIO_ARTIFACT_URL", peer.URL)
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("s", 48))
	g.services["video"] = ServiceRegistration{Domain: "video", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "video.result"}}}
	t.Setenv("STUDIO_VIDEO_TOKEN", strings.Repeat("v", 48))
	version, status, err := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed)
	if status != 200 || err != nil || version.ContentRef != v.ContentRef {
		t.Fatal(status, err)
	}
	if _, status, _ := g.VideoMedia(t.Context(), p, id(), task, "", film.Fixed); status != 403 {
		t.Fatal("cross project")
	}
	if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, "", "vfa1_"+id()); status != 403 {
		t.Fatal("wrong version")
	}
	resp, status, err := g.DownloadVideoMedia(t.Context(), p, film.Project, task, "", version)
	if status != 200 || err != nil || reads != 1 {
		t.Fatal(status, err)
	}
	resp.Body.Close()
	for _, role := range []string{"original", "corrected"} {
		if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, role, film.Fixed); status != 403 {
			t.Fatal("foreign owner", status)
		}
		owner := v.CreatedBy
		v.CreatedBy = p.SubjectID
		if _, status, err := g.VideoMedia(t.Context(), p, film.Project, task, role, film.Fixed); status != 200 {
			t.Fatal(status, err)
		}
		v.CreatedBy = owner
	}
	originalTask := task
	task = "vec-20261226000000-0001"
	film.Task = task
	if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed); status != 403 {
		t.Fatal("operator order mismatch", status)
	}
	film.Source.RunID = task
	v.Source = film.Source
	if _, status, err := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed); status != 200 {
		t.Fatal(status, err)
	}
	if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, "original", film.Fixed); status != 400 {
		t.Fatal("wrong role")
	}
	task = "tela-20261226000000-0001"
	film.Task = task
	if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed); status != 403 {
		t.Fatal("foreign run", status)
	}
	film.Source.RunID = task
	v.Source = film.Source
	if _, status, err := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed); status != 200 || err != nil {
		t.Fatal("tela film", status, err)
	}
	if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, "corrected", film.Fixed); status != 400 {
		t.Fatal("tela role", status)
	}
	if _, err := g.memberVersion(t.Context(), p, task, film); err == nil {
		t.Fatal("tela in member channel")
	}
	for _, prefix := range []string{"vls", "hmt", "hcs"} {
		task = prefix + "-20261226000000-0001"
		film.Task = task
		film.Source.RunID = task
		v.Source = film.Source
		if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed); status != 403 {
			t.Fatal("other owner", task, status)
		}
		saved := v.CreatedBy
		v.CreatedBy = p.SubjectID
		if _, status, err := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed); status != 200 || err != nil {
			t.Fatal(task, status, err)
		}
		if _, err := g.memberVersion(t.Context(), p, task, film); err == nil {
			t.Fatal("member", task)
		}
		if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, "original", film.Fixed); status != 400 {
			t.Fatal("role", task, status)
		}
		film.Source.RunID = originalTask
		if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed); status != 403 {
			t.Fatal("wrong run", task, status)
		}
		v.CreatedBy = saved
	}
	task = originalTask
	film.Task = task
	film.Source = project.Source{Kind: "task_output", ProjectID: film.Project, ServiceID: "comfyui", RunID: "bdef0000-0000-4000-8000-000000000001"}
	v.Source = film.Source
	v.MIME = "video/webm"
	comfy, status, err := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed)
	if err != nil || status != 200 {
		t.Fatal("comfy receipt", status, err)
	}
	resp, status, err = g.DownloadVideoMedia(t.Context(), p, film.Project, task, "", comfy)
	if status != 200 || err != nil || reads != 2 {
		t.Fatal("comfy content", status, err)
	}
	resp.Body.Close()
	if _, err := g.memberVersion(t.Context(), p, task, film); err == nil {
		t.Fatal("comfy member")
	}
	for _, role := range []string{"original", "corrected"} {
		if _, status, _ := g.VideoMedia(t.Context(), p, film.Project, task, role, film.Fixed); status != 403 {
			t.Fatal("comfy role", role, status)
		}
	}
	v.Source.RunID = id()
	if _, status, _ := g.DownloadVideoMedia(t.Context(), p, film.Project, task, "", comfy); status != 403 || reads != 2 {
		t.Fatal("comfy changed", status)
	}
	v.Source = film.Source
	v.MIME = "video/mp4"
	if _, status, _ := g.DownloadVideoMedia(t.Context(), p, film.Project, task, "", comfy); status != 403 || reads != 2 {
		t.Fatal("comfy mime changed", status)
	}
	film.Source.RunID = id()
	film.Source.TaskID = film.Source.RunID
	v.Source = film.Source
	if _, status, err := g.VideoMedia(t.Context(), p, film.Project, task, "", film.Fixed); status != 200 || err != nil {
		t.Fatal("comfy task", status, err)
	}
	film.Source = src
	v.Source = src
	revoked = true
	if _, status, _ := g.DownloadVideoMedia(t.Context(), p, film.Project, task, "", version); status != 403 || reads != 2 {
		t.Fatal("revoked")
	}
	revoked, replaceOnDownload = false, true
	if resp, status, err := g.DownloadVideoMedia(t.Context(), p, film.Project, task, "", version); resp != nil || status != 403 || err == nil || reads != 3 {
		t.Fatal("film replaced while opening the stream", status, reads)
	}
	revoked, replaceOnDownload = true, false
	film.Fixed = "vfa1_" + v.VersionID
	reads = 0
	var dst bytes.Buffer
	copyFilm := func() error { return g.CopyMemberFilm(t.Context(), p, task, film, &dst) }
	if err := copyFilm(); err != nil || dst.String() != "movie" {
		t.Fatal(err, dst.String())
	}
	v.Source.RunID = "video_order_" + strings.Repeat("c", 32)
	if copyFilm() == nil || reads != 1 {
		t.Fatal("wrong order")
	}
	v.Source = src
	for _, body = range []string{"other", "longer", "tiny"} {
		if copyFilm() == nil {
			t.Fatal("bad media", body)
		}
	}
}
