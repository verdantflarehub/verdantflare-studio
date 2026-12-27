package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/HugoSmits86/nativewebp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestProjectPreviewIsPrivate(t *testing.T) {
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer peer.Close()
	g := NewGatewayWithClient(nil)
	tools := []ToolDefinition{{Name: "project.thumbnail"}, {Name: "project.thumbnail.get"}, budgetFixture("project")}
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: peer.URL, Tools: tools}
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid := desktopArtifactID()
	for _, name := range []string{"project.thumbnail", "project.thumbnail.get"} {
		for _, list := range [][]ToolDefinition{g.ListTools(), SiteTools(tools)} {
			for _, tool := range list {
				if tool.Name == name {
					t.Fatal("visible", name)
				}
			}
		}
		args := map[string]any{"project_id": pid, "revision_id": desktopArtifactID(), "file_id": desktopArtifactID(), "edge": 320}
		for op, input := range map[string]map[string]any{name: args, "project.budget": {"tool": name, "arguments": args}} {
			_, direct, _ := g.CallVerified(t.Context(), op, input, p, pid)
			_, proxy, _ := g.call(t.Context(), op, input, nil)
			_, _, _, err := UnwrapInvocation(tools, map[string]any{"name": op, "arguments": input})
			if direct != 404 || proxy != 404 || err == nil || hits.Load() != 0 {
				t.Fatalf("%s %s direct=%d proxy=%d err=%v hits=%d", name, op, direct, proxy, err, hits.Load())
			}
		}
	}
}

func TestDesktopProjectPreviewPins(t *testing.T) {
	r, old := desktopCompleteProject(t, desktopRegistrations(t)["project"])
	r.Tools = slices.DeleteFunc(r.Tools, func(tool ToolDefinition) bool { return projectPreviewTool(tool.Name) })
	if _, _, e := desktopPinnedDefinitions(r, "project", old); e == nil {
		t.Fatal("accepted stale directory")
	}
	names := slices.DeleteFunc(slices.Clone(desktopProjectNames), projectPreviewTool)
	_, hash, e := desktopNamedDefinitions(r, "project", names)
	if e != nil {
		t.Fatal(e)
	}
	tools, _, e := desktopPinnedDefinitions(r, "project", DesktopDomainPolicy{Version: r.Version, ToolsSHA256: hash})
	if e != nil || len(tools) != len(names) {
		t.Fatal(e)
	}
}

func TestProjectThumbnailBusinessEndpoint(t *testing.T) {
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid, rev, file := desktopArtifactID(), desktopArtifactID(), desktopArtifactID()
	frame := image.NewRGBA(image.Rect(0, 0, 128, 128))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range frame.Pix {
		frame.Pix[i] = byte(rng.Uint32())
		if i%4 == 3 {
			frame.Pix[i] = 255
		}
	}
	var encoded bytes.Buffer
	if err := nativewebp.Encode(&encoded, frame, nil); err != nil || encoded.Len() <= 16<<10 {
		t.Fatal("invalid preview fixture")
	}
	data := encoded.Bytes()
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		var input map[string]any
		if r.URL.Path != projectThumbnailPath || r.Method != "POST" || r.Header.Get("X-User-Id") != p.SubjectID ||
			r.Header.Get("X-Organization-Id") != p.OrganizationID || r.Header.Get("X-Project-Id") != pid || r.Header.Get("X-Request-Id") != p.RequestID ||
			json.NewDecoder(r.Body).Decode(&input) != nil || input["project_id"] != pid || input["revision_id"] != rev ||
			input["file_id"] != file || input["edge"] != float64(640) || (input["preview"] == "poster") != (n == 2) {
			t.Error("preview scope")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", p.RequestID)
		switch n {
		case 3:
			w.WriteHeader(403)
			json.NewEncoder(w).Encode(map[string]string{"code": "PERMISSION_DENIED", "message": "denied", "request_id": p.RequestID})
			return
		case 4:
			w.Header().Set("X-Request-Id", desktopArtifactID())
		case 5:
			json.NewEncoder(w).Encode(map[string]string{"mime": "image/webp", "data": "AA=="})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"mime": "image/webp", "data": base64.StdEncoding.EncodeToString(data)})
	}))
	defer peer.Close()
	worldMediaTestEnv(t)
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", peer.URL)
	g := NewGatewayWithClient(nil)
	for i, want := range []int{200, 200, 403, 503, 502} {
		out, code := g.ProjectThumbnail(t.Context(), p, pid, rev, file, 640, i == 1)
		if code != want || want == 200 && !bytes.Equal(data, out) || want != 200 && out != nil {
			t.Fatalf("case %d status %d", i, code)
		}
	}
	if _, code := g.ProjectThumbnail(t.Context(), p, pid, rev, file, 1024, false); code != 400 || hits.Load() != 5 {
		t.Fatal("bad dimensions reached server")
	}
}
