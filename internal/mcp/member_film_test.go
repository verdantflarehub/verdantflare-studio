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
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID {
			t.Error("actor")
		}
		switch r.URL.Path {
		case "/v2/artifacts/media/resolve":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		case "/v2/artifacts/" + v.VersionID + "/content":
			reads++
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
