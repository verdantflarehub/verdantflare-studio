package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func desktopCompleteProject(t *testing.T, r ServiceRegistration) (ServiceRegistration, DesktopDomainPolicy) {
	t.Helper()
	raw, err := os.ReadFile("testdata/desktop-project-complete-tools.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &r.Tools); err != nil {
		t.Fatal(err)
	}
	_, digest, err := desktopNamedDefinitions(r, "project", desktopProjectNames)
	if err != nil {
		t.Fatal(err)
	}
	return r, DesktopDomainPolicy{r.Version, digest}
}

func TestDesktopCompleteProjectBoundaryAndOriginalSchema(t *testing.T) {
	desktopSplitCredentials(t)
	g := &Gateway{httpClient: &http.Client{}, services: desktopRegistrations(t)}
	base := desktopBuild(t, g, &desktopconnection.CredentialConsumer{}, &desktopconnection.UploadRegistry{})
	r, pin := desktopCompleteProject(t, g.services["project"])
	g.services["project"] = r
	p := base.policy
	p.Project = pin
	d, err := NewDesktop(g, base.consumer, base.artifact, base.image, p)
	if err != nil || len(d.definitions) != 19 || !sort.StringsAreSorted(desktopProjectNames) {
		t.Fatal("complete original schema did not compile", err)
	}
	raw := []byte(`{"commit_id":"` + desktopArtifactID() + `","name":"Desktop project","category":"test","entry_path":"entry.md","entry_text":"# Draft"}`)
	if _, err = d.arguments("project.create", raw); err == nil {
		t.Fatal("original profile gained project creation")
	}
	d.audio = &DesktopAudio{} // Only checks the profile admission and schemas.
	if _, err = d.arguments("project.create", raw); err != nil {
		t.Fatal("original create schema rejected", err)
	}
	for _, bad := range []string{
		`{"commit_id":"` + desktopArtifactID() + `","name":"x","category":"test","entry_path":"../entry.md","entry_text":""}`,
		`{"commit_id":"` + desktopArtifactID() + `","name":"x","category":"test","entry_path":"entry.md","entry_text":"","X-User-Id":"spoof"}`,
	} {
		if _, err = d.arguments("project.create", []byte(bad)); err == nil {
			t.Fatal("unsafe create arguments admitted")
		}
	}
	if _, err = d.arguments("project.hidden", []byte(`{}`)); err == nil {
		t.Fatal("unknown project operation admitted")
	}
	r.Tools[0].Description += " changed"
	g.services["project"] = r
	if d.current() == nil {
		t.Fatal("complete directory drift accepted")
	}
}

// Real CredentialConsumer and disposable PostgreSQL; the Project and media TLS
// peers are protocol fixtures, not the independent Project service or WorkBuddy.
func TestDesktopCompleteProjectTLSProfileIsolationAndDispatch(t *testing.T) {
	for _, scope := range []string{desktopconnection.WorkBuddyImageScope, desktopconnection.WorkBuddyVideoScope, desktopconnection.WorkBuddyMediaScope} {
		t.Run(scope, func(t *testing.T) {
			f := newDesktopImageFixtureScope(t, scope)
			var calls atomic.Int32
			var revoke atomic.Bool
			base, g := desktopPeer(t, f, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var rpc struct {
					ID     string `json:"id"`
					Params struct {
						Name      string         `json:"name"`
						Arguments map[string]any `json:"arguments"`
					} `json:"params"`
				}
				if json.NewDecoder(r.Body).Decode(&rpc) != nil || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("s", 32) || r.Header.Get("X-User-Id") != f.identity.SubjectID || r.Header.Get("X-Organization-Id") != f.identity.OrganizationID || r.Header.Get("X-Request-Id") != f.requestID || r.Header.Get("Cookie") != "" || r.Header.Get("X-Project-Id") != "" {
					t.Error("project request identity changed")
				}
				if rpc.Params.Name == "project.create" && rpc.Params.Arguments["commit_id"] != "01900000-0000-7000-8000-000000000001" {
					t.Error("create idempotency key changed")
				}
				if revoke.Load() {
					f.core.mu.Lock()
					f.core.denied = true
					f.core.mu.Unlock()
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": map[string]any{"content": []map[string]string{{"type": "text", "text": "project-result"}}, "structuredContent": map[string]string{"project_id": "01900000-0000-7000-8000-000000000002"}, "isError": false}})
			})
			projectRegistration, pin := desktopCompleteProject(t, g.services["project"])
			g.services["project"] = projectRegistration
			p := base.policy
			p.Project = pin
			video := desktopVideoRegistration(t)
			video.Endpoint = projectRegistration.Endpoint
			g.services["video"] = video
			_, digest, _ := videoDefinitions(video)
			for domain, registration := range desktopAudioRegistrations(t, projectRegistration.Endpoint) {
				g.services[domain] = registration
			}
			d, err := NewDiscoveringDesktopWithAudio(g, f.consumer, base.artifact, p, base.image.policy, DesktopVideoPolicy{video.Version, digest}, desktopAudioFixturePolicy(t, g.audioSnapshot()))
			if err != nil {
				t.Fatal(err)
			}
			tools, err := d.Tools(t.Context(), f.resolve)
			want := map[string]int{desktopconnection.WorkBuddyImageScope: 27, desktopconnection.WorkBuddyVideoScope: 71, desktopconnection.WorkBuddyMediaScope: 113}[scope]
			if err != nil || len(tools) != want {
				t.Fatal("profile directory", len(tools), err)
			}
			id := "01900000-0000-7000-8000-000000000001"
			raw := []byte(`{"commit_id":"` + id + `","name":"Desktop project","category":"test","entry_path":"entry.md","entry_text":"# Draft"}`)
			if scope != desktopconnection.WorkBuddyMediaScope {
				for _, name := range desktopProjectNames {
					i := sort.SearchStrings(desktopDomainNames["project"], name)
					if i < len(desktopDomainNames["project"]) && desktopDomainNames["project"][i] == name {
						continue
					}
					if _, _, err = d.Call(t.Context(), f.resolve, name, raw); !errors.Is(err, project.ErrForbidden) || calls.Load() != 0 {
						t.Fatal("old profile gained operation", name, err)
					}
					for _, tool := range tools {
						if tool.Name == name {
							t.Fatal("hidden operation discovered", name)
						}
					}
				}
				return
			}
			if _, status, err := d.Call(t.Context(), f.resolve, "project.create", raw); err != nil || status != 200 || calls.Load() != 1 {
				t.Fatal("create dispatch failed", status, err)
			}
			for name, args := range map[string]string{
				"project.commit":           `{"project_id":"` + id + `","expected_revision_id":"` + id + `","commit_id":"` + id + `","changes":{"set_metadata":{"name":"Saved project"}}}`,
				"project.open":             `{"project_id":"` + id + `"}`,
				"project.delete":           `{"project_id":"` + id + `","expected_revision_id":"` + id + `","change_id":"` + id + `","expected_lifecycle_version":0}`,
				"project.restore":          `{"project_id":"` + id + `","expected_revision_id":"` + id + `","change_id":"` + id + `","expected_lifecycle_version":1}`,
				"project.lifecycle_status": `{"project_id":"` + id + `","change_id":"` + id + `"}`,
			} {
				if _, status, err := d.Call(t.Context(), f.resolve, name, []byte(args)); err != nil || status != 200 {
					t.Fatal(name, status, err)
				}
			}
			before := calls.Load()
			if _, _, err = d.Call(t.Context(), f.resolve, "project.create", []byte(`{}`)); err == nil || calls.Load() != before {
				t.Fatal("invalid create dispatched")
			}
			revoke.Store(true)
			if value, status, err := d.Call(t.Context(), f.resolve, "project.create", raw); err == nil || value != nil || status != 403 || calls.Load() != before+1 {
				t.Fatal("revoked create reply released or redispatched", status, err)
			}
		})
	}
}
