package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestProjectContentReadChecksEachRevisionAndDownload(t *testing.T) {
	p, input := projectTransferFixture()
	ref := *input.ContentRef
	access := project.Access{ProjectID: input.Target.ProjectID, RevisionID: input.Target.RevisionID}
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", "https://project.example")
	t.Setenv("STUDIO_ARTIFACT_URL", "https://artifact.example")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
	g := NewGatewayWithClient(nil)
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: "https://artifact.example/mcp", Tools: []ToolDefinition{{Name: "artifact.read"}}}
	checks, reads := 0, 0
	status, decision := 200, `{"allowed":true}`
	g.httpClient.Transport = contentTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("X-User-Id") != p.SubjectID || req.Header.Get("X-Organization-Id") != p.OrganizationID || req.Header.Get("X-Request-Id") != p.RequestID {
			t.Fatal("identity changed")
		}
		code, body := 200, `{"jsonrpc":"2.0","id":"`+p.RequestID+`","result":{"content":[]}}`
		switch req.URL.Host {
		case "project.example":
			checks++
			if req.URL.Path != "/internal/v1/project/authorize_content" || req.Method != "POST" || req.Header.Get("Authorization") != "Bearer "+strings.Repeat("p", 32) {
				t.Fatal("wrong authority")
			}
			var permission project.Permission
			if json.NewDecoder(req.Body).Decode(&permission) != nil || permission.Action != "read" || permission.Version == nil || permission.Version.ContentRef != ref || permission.Version.OrganizationID != p.OrganizationID || permission.Access == nil || *permission.Access != access {
				t.Fatal("wrong project revision, file or tenant")
			}
			code, body = status, decision
		case "artifact.example":
			reads++
			if req.Header.Get("Authorization") != "Bearer "+strings.Repeat("a", 32) {
				t.Fatal("wrong artifact credential")
			}
		default:
			t.Fatal("unexpected service")
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {p.RequestID}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	read := func(mode string, want int) {
		t.Helper()
		before, prior := checks, reads
		var got int
		var err error
		if mode == "bytes" {
			resp, code, e := g.Transfer(t.Context(), p, "GET", "/v2/artifacts/"+ref.VersionID+"/content", desktopArtifactQuery(ref, access).Encode(), nil, 0)
			if resp != nil {
				resp.Body.Close()
			}
			got, err = code, e
		} else {
			args := map[string]any{"mode": mode, "access": access, "content_ref": ref}
			if mode == "metadata" {
				raw, _ := json.Marshal(args)
				_ = json.Unmarshal(raw, &args)
			}
			_, got, err = g.CallVerified(t.Context(), "artifact.read", args, p, access.ProjectID)
		}
		wantReads := prior
		if want == 200 {
			wantReads++
		}
		if got != want || (err == nil) != (want == 200) || checks != before+1 || reads != wantReads {
			t.Fatalf("%s status=%d want=%d checks=%d reads=%d", mode, got, want, checks-before, reads-prior)
		}
	}
	for _, mode := range []string{"metadata", "text", "download", "bytes"} {
		read(mode, 200)
	}
	status = 403
	for _, mode := range []string{"bytes", "metadata", "text", "download"} {
		read(mode, 403)
	}
	access.RevisionID = p.RequestID
	status = 200
	for _, bad := range []string{`{}`, `{"allowed":true,"allowed":false}`, `{"allowed":true,"extra":1}`} {
		decision = bad
		read("bytes", 503)
	}
	decision = `{"allowed":false}`
	read("metadata", 403)
	status = 503
	read("download", 503)
}

func TestImportRequiresProjectAuthority(t *testing.T) {
	p, input := projectTransferFixture()
	ref := *input.ContentRef
	snapshot := desktopSnapshotFixture()
	access := project.Access{ProjectID: snapshot.ProjectID, RevisionID: snapshot.RevisionID}
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", "https://project.example")
	t.Setenv("STUDIO_ARTIFACT_URL", "https://artifact.example")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
	g := NewGatewayWithClient(nil)
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: "https://artifact.example/mcp", Tools: []ToolDefinition{{Name: "artifact.import"}}}
	write := true
	checks, reads := 0, 0
	status, decision := 200, `{"allowed":true}`
	g.httpClient.Transport = contentTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("X-User-Id") != p.SubjectID || req.Header.Get("X-Organization-Id") != p.OrganizationID || req.Header.Get("X-Request-Id") != p.RequestID {
			t.Fatal("identity changed")
		}
		code, body := 200, `{"jsonrpc":"2.0","id":"`+p.RequestID+`","result":{"content":[]}}`
		switch req.URL.Host {
		case "project.example":
			checks++
			if req.Method != "POST" || req.Header.Get("Authorization") != "Bearer "+strings.Repeat("p", 32) {
				t.Fatal("wrong authority")
			}
			if write {
				var in struct {
					ProjectID    string `json:"project_id"`
					RequireWrite bool   `json:"require_write"`
				}
				if req.URL.Path != "/internal/v1/project/open" || json.NewDecoder(req.Body).Decode(&in) != nil || !in.RequireWrite || in.ProjectID != access.ProjectID {
					t.Fatal("write scope")
				}
				code = status
				raw, err := json.Marshal(snapshot)
				if err != nil {
					t.Fatal(err)
				}
				body = string(raw)
				if status == 403 {
					body = `{"code":"PERMISSION_DENIED","message":"access denied","request_id":"` + p.RequestID + `"}`
				}
			} else {
				var permission project.Permission
				if req.URL.Path != "/internal/v1/project/authorize_content" || json.NewDecoder(req.Body).Decode(&permission) != nil || permission.Action != "read" || permission.Version == nil || permission.Version.ContentRef != ref || permission.Version.OrganizationID != p.OrganizationID || permission.Access == nil || *permission.Access != access {
					t.Fatal("wrong project revision, file or tenant")
				}
				code, body = status, decision
			}
		case "artifact.example":
			reads++
			if req.Header.Get("X-Project-Id") != access.ProjectID {
				t.Fatal("scope")
			}
			if req.Header.Get("Authorization") != "Bearer "+strings.Repeat("a", 32) {
				t.Fatal("wrong artifact credential")
			}
		default:
			t.Fatal("unexpected service")
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {p.RequestID}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	args := map[string]any{"project_id": access.ProjectID, "source_url": "https://media.example/a"}
	call := func(header string, want int) {
		t.Helper()
		_, got, err := g.CallVerified(t.Context(), "artifact.import", args, p, header)
		if got != want || (err == nil) != (want == 200) {
			t.Fatal(got, err)
		}
	}
	call(p.RequestID, 400)
	call("", 200)
	snapshot.CanWrite = false
	call("", 503)
	snapshot.CanWrite = true
	status = 403
	call(access.ProjectID, 403)
	write = false
	delete(args, "source_url")
	args["content_ref"] = ref
	call("", 400)
	args["revision_id"] = access.RevisionID
	call("", 403)
	status = 200
	call(access.ProjectID, 200)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", "")
	call("", 503)
	if checks != 5 || reads != 2 {
		t.Fatal(checks, reads)
	}
}
