package mcp

import (
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWorldContentReadChecksEachVersionAndDownload(t *testing.T) {
	p, fixture := projectTransferFixture()
	ref := *fixture.ContentRef
	a := project.Access{AssetID: fixture.Target.ProjectID, AssetVersionID: fixture.Target.RevisionID}
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_WORLD_SERVICE_URL", "https://world.example")
	t.Setenv("STUDIO_ARTIFACT_URL", "https://artifact.example")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
	g := NewGatewayWithClient(nil)
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: "https://artifact.example/mcp", Tools: []ToolDefinition{{Name: "artifact.read"}}}
	checks, reads, want := 0, 0, 200
	g.httpClient.Transport = contentTransport(func(req *http.Request) (*http.Response, error) {
		code, body := 200, `{"jsonrpc":"2.0","id":"`+p.RequestID+`","result":{"content":[]}}`
		switch req.URL.Host {
		case "world.example":
			checks++
			var input WorldTransferRequest
			expected, _ := worldTransferAccess(a, ref)
			if req.URL.Path != "/internal/v1/world/authorize_transfer" || json.NewDecoder(req.Body).Decode(&input) != nil || input != expected {
				t.Fatal("wrong World scope")
			}
			b, _ := json.Marshal(map[string]any{"allowed": true, "action": "read", "target": input.Target, "content_ref": ref, "authorization_revision": strings.Repeat("a", 64)})
			code, body = want, string(b)
			if want == 403 {
				body = `{"code":"forbidden"}`
			}
		case "artifact.example":
			reads++
		default:
			t.Fatal("unexpected service")
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, want = range []int{200, 403} {
		for _, mode := range []string{"metadata", "text", "download", "bytes"} {
			var got int
			if mode == "bytes" {
				resp, status, _ := g.Transfer(t.Context(), p, "GET", "/v2/artifacts/"+ref.VersionID+"/content", desktopArtifactQuery(ref, a).Encode(), nil, 0)
				if resp != nil {
					resp.Body.Close()
				}
				got = status
			} else {
				_, got, _ = g.CallVerified(t.Context(), "artifact.read", map[string]any{"mode": mode, "content_ref": ref, "access": a}, p, "")
			}
			if got != want {
				t.Fatalf("%s got %d want %d", mode, got, want)
			}
		}
	}
	if _, status, _ := g.CallVerified(t.Context(), "artifact.read", map[string]any{"mode": "text", "content_ref": ref}, p, ""); status != 403 || checks != 8 || reads != 4 {
		t.Fatal(status, checks, reads)
	}
}
