package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// Snapshots are byte-identical to the actual three service schema sources.
func desktopRegistrations(t *testing.T) map[string]ServiceRegistration {
	t.Helper()
	out := map[string]ServiceRegistration{"image": desktopImageRegistration(t)}
	for domain := range desktopDomainNames {
		b, e := os.ReadFile("testdata/desktop-" + domain + "-tools.json")
		if e != nil {
			t.Fatal(e)
		}
		var tools []ToolDefinition
		if json.Unmarshal(b, &tools) != nil {
			t.Fatal("invalid original schemas")
		}
		out[domain] = ServiceRegistration{Domain: domain, Version: "0.1.0", Endpoint: "https://business.example.invalid/mcp", Tools: tools}
	}
	return out
}

func desktopBuild(t *testing.T, g *Gateway, c *desktopconnection.CredentialConsumer, registry *desktopconnection.UploadRegistry) *Desktop {
	t.Helper()
	pins := map[string]DesktopDomainPolicy{}
	for domain := range desktopDomainNames {
		r := g.services[domain]
		tools, sha, e := desktopDefinitions(r, domain)
		if e != nil {
			t.Fatal(e)
		}
		pins[domain] = DesktopDomainPolicy{r.Version, sha}
		for _, tool := range tools {
			c := desktopSchemaCompiler()
			id := "vf://desktop/" + tool.Name
			if e := c.AddResource(id, tool.InputSchema); e != nil {
				t.Fatal(tool.Name, e)
			}
			if _, e := c.Compile(id); e != nil {
				t.Fatal(tool.Name, e)
			}
		}
	}
	r := g.services["image"]
	_, sha, e := imageDefinitions(r)
	if e != nil {
		t.Fatal(e)
	}
	image, e := NewDesktopImage(g, c, DesktopImagePolicy{r.Version, sha})
	if e != nil {
		t.Fatal(e)
	}
	a, e := NewDesktopArtifact(g, registry, desktopArtifactID())
	if e != nil {
		t.Fatal(e)
	}
	d, e := NewDesktop(g, c, a, image, DesktopPolicy{pins["project"], pins["world"], pins["artifact"]})
	if e != nil {
		t.Fatal(e)
	}
	return d
}

func TestDesktopDirectoryBoundaryOriginalSchemasAndPinning(t *testing.T) {
	desktopSplitCredentials(t)
	g := &Gateway{httpClient: &http.Client{}, services: desktopRegistrations(t)}
	d := desktopBuild(t, g, &desktopconnection.CredentialConsumer{}, &desktopconnection.UploadRegistry{})
	if len(d.definitions) != 11 {
		t.Fatal("exact non-image directory", len(d.definitions))
	}
	for domain, names := range desktopDomainNames {
		r := g.services[domain]
		tools, _, e := desktopDefinitions(r, domain)
		if e != nil || len(tools) != len(names) {
			t.Fatal(domain, e)
		}
		r.Tools = append(r.Tools, r.Tools[0])
		if _, _, e := desktopDefinitions(r, domain); e == nil {
			t.Fatal("duplicate directory")
		}
	}
	valid := map[string]string{"project.list": `{}`, "project.open": `{"project_id":"` + desktopArtifactID() + `"}`, "world.list": `{}`, "world.commit_status": `{"commit_id":"` + desktopArtifactID() + `"}`}
	for name, raw := range valid {
		if _, e := d.arguments(name, []byte(raw)); e != nil {
			t.Fatal(name, e)
		}
	}
	for _, name := range []string{"project.create", "project.delete", "world.delete", "artifact.delete", "project.open.hidden", "image.hidden"} {
		if _, e := d.arguments(name, []byte(`{}`)); !errors.Is(e, project.ErrForbidden) {
			t.Fatal(name, e)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{"project_id":"x","project_id":"y"}`, `{} {}`, `{}`, `{"project_id":1}`} {
		if _, e := d.arguments("project.open", []byte(raw)); e == nil {
			t.Fatal("invalid parameters", raw)
		}
	}
	r := g.services["world"]
	r.Version = "0.2.0"
	g.services["world"] = r
	if d.current() == nil {
		t.Fatal("version drift accepted")
	}
	g.services = desktopRegistrations(t)
	g.services["world"].Tools[0].InputSchema["$ref"] = "https://must-not-fetch.example.invalid/schema"
	// Select an admitted tool to exercise the no-network compiler.
	for i := range g.services["world"].Tools {
		if g.services["world"].Tools[i].Name == "world.get" {
			g.services["world"].Tools[i].InputSchema["$ref"] = "https://must-not-fetch.example.invalid/schema"
		}
	}
	_, sha, _ := desktopDefinitions(g.services["world"], "world")
	d.policy.World.ToolsSHA256 = sha
	if _, e := NewDesktop(g, d.consumer, d.artifact, d.image, d.policy); e == nil {
		t.Fatal("external schema admitted")
	}
}

func desktopSplitCredentials(t *testing.T) {
	t.Helper()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("s", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
}

func TestDesktopDirectoryBoundarySplitCredentials(t *testing.T) {
	desktopSplitCredentials(t)
	g := &Gateway{httpClient: &http.Client{}, services: desktopRegistrations(t)}
	d := desktopBuild(t, g, &desktopconnection.CredentialConsumer{}, &desktopconnection.UploadRegistry{})
	for _, bad := range []struct{ key, value string }{
		{"STUDIO_CONTENT_SERVICE_MODE", ""}, {"STUDIO_CONTENT_SERVICE_MODE", "legacy"}, {"STUDIO_CONTENT_SERVICE_MODE", "other"},
		{"STUDIO_PROJECT_SERVICE_TOKEN", ""}, {"STUDIO_WORLD_SERVICE_TOKEN", ""}, {"STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("s", 32)},
		{"STUDIO_ARTIFACT_SERVICE_TOKEN", ""}, {"STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 31) + " "},
	} {
		prior := os.Getenv(bad.key)
		t.Setenv(bad.key, bad.value)
		if _, e := NewDesktop(g, d.consumer, d.artifact, d.image, d.policy); e == nil {
			t.Fatal("unsafe construction", bad.key)
		}
		if d.current() == nil {
			t.Fatal("runtime dependency drift", bad.key)
		}
		t.Setenv(bad.key, prior)
	}
	// A valid controlled key rotation does not force a schema-policy change.
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("v", 32))
	if e := d.current(); e != nil {
		t.Fatal("valid key rotation rejected", e)
	}
}

func desktopPeer(t *testing.T, f *desktopImageFixture, handler http.HandlerFunc) (*Desktop, *Gateway) {
	t.Helper()
	peer := httptest.NewTLSServer(handler)
	t.Cleanup(peer.Close)
	g := &Gateway{httpClient: peer.Client(), services: desktopRegistrations(t)}
	for domain, r := range g.services {
		r.Endpoint = peer.URL + "/mcp"
		g.services[domain] = r
		t.Setenv("STUDIO_"+strings.ToUpper(domain)+"_TOKEN", strings.Repeat("s", 32))
	}
	desktopSplitCredentials(t)
	registry, e := desktopconnection.NewUploadRegistry(f.consumer, &desktopArtifactAuthority{})
	if e != nil {
		t.Fatal(e)
	}
	return desktopBuild(t, g, f.consumer, registry), g
}

// Real PostgreSQL and opaque CredentialConsumer; application peers are
// deliberately synthetic TLS protocol fixtures, not real WorkBuddy or Hub.
func TestDesktopDirectoryTLSExactDirectoryNativeBusinessErrors(t *testing.T) {
	f := newDesktopImageFixture(t)
	calls := 0
	d, _ := desktopPeer(t, f, func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		key := strings.Repeat("s", 32)
		if strings.Contains(string(b), `"name":"world.list"`) {
			key = strings.Repeat("w", 32)
		}
		if r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("X-User-Id") != f.identity.SubjectID || r.Header.Get("X-Organization-Id") != f.identity.OrganizationID || r.Header.Get("X-Project-Id") != "" || r.Header.Get("Cookie") != "" {
			t.Error("identity boundary or cross-service credential")
		}
		if strings.Contains(string(b), "prj_studio_default") || strings.Contains(string(b), "synthetic-external-token") {
			t.Error("legacy context leaked")
		}
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		w.WriteHeader(403)
		imageReply(w, r, json.RawMessage(`{"content":[{"type":"text","text":"denied"}],"structuredContent":{"code":"PERMISSION_DENIED","extension":9007199254740993},"isError":true}`))
	})
	tools, e := d.Tools(t.Context(), f.resolve)
	if e != nil || !exactLegacyDesktopDirectory(tools) {
		t.Fatal(e, len(tools))
	}
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	if !sort.StringsAreSorted(names) {
		t.Fatal("unstable directory")
	}
	for _, tool := range tools {
		if tool.Name == "world.get" {
			tool.InputSchema["PRIVATE"] = true
		}
	}
	if d.current() != nil {
		t.Fatal("caller mutated frozen schema")
	}
	for _, name := range []string{"project.create", "artifact.delete", "world.delete"} {
		if _, _, e := d.Call(t.Context(), f.resolve, name, []byte(`{}`)); e == nil {
			t.Fatal("hidden tool dispatched")
		}
	}
	if calls != 0 {
		t.Fatal("hidden dispatch")
	}
	for _, name := range []string{"project.list", "world.list"} {
		value, status, e := d.Call(t.Context(), f.resolve, name, []byte(`{}`))
		b, _ := json.Marshal(value)
		if e != nil || status != 403 || !strings.Contains(string(b), "9007199254740993") || !strings.Contains(string(b), `"isError":true`) {
			t.Fatal("native business error lost", status, e)
		}
	}
	if calls != 2 {
		t.Fatal("retry or missing dispatch", calls)
	}
	// Invalid artifact arguments cannot fall back to a direct MCP call.
	_, _, e = d.Call(t.Context(), f.resolve, "artifact.read", []byte(`{}`))
	if e == nil || calls != 2 {
		t.Fatal("artifact bypass", e, calls)
	}
	value, status, e := d.Call(t.Context(), f.resolve, "artifact.write", []byte(`{"mode":"status","upload_id":"`+desktopArtifactID()+`"}`))
	b, _ := json.Marshal(value)
	if e != nil || status != 200 || calls != 2 || !strings.Contains(string(b), `"isError":true`) || !strings.Contains(string(b), "NOT_FOUND") {
		t.Fatal("artifact did not use persistent connection upload registry", status, e, calls)
	}
}

func TestDesktopDirectoryTLSPostDispatchBindingAndDirectoryDrift(t *testing.T) {
	for _, mode := range []string{"mapping", "directory", "version", "revoked", "deleted", "canceled", "mode", "credential"} {
		t.Run(mode, func(t *testing.T) {
			f := newDesktopImageFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var g *Gateway
			calls := 0
			d, gw := desktopPeer(t, f, func(w http.ResponseWriter, r *http.Request) {
				calls++
				switch mode {
				case "mapping":
					f.change("mapping_id", desktopArtifactID())
				case "directory":
					g.mu.Lock()
					g.services["world"].Tools[0].Description += "changed"
					g.mu.Unlock()
				case "version":
					g.mu.Lock()
					r := g.services["artifact"]
					r.Version = "0.2.0"
					g.services["artifact"] = r
					g.mu.Unlock()
				case "revoked":
					f.core.mu.Lock()
					f.core.denied = true
					f.core.mu.Unlock()
				case "deleted":
					_, e := f.store.Delete(t.Context(), "browser-fixture", desktopArtifactID(), f.connection.ConnectionID, 1)
					if e != nil {
						t.Error(e)
					}
				case "canceled":
					cancel()
				case "mode":
					if e := os.Setenv("STUDIO_CONTENT_SERVICE_MODE", "legacy"); e != nil {
						t.Error(e)
					}
				case "credential":
					if e := os.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("s", 32)); e != nil {
						t.Error(e)
					}
				}
				imageReply(w, r, json.RawMessage(`{"structuredContent":{"items":[],"note":"PRIVATE"},"isError":false}`))
			})
			g = gw
			if v, _, e := d.Call(ctx, f.resolve, "project.list", []byte(`{}`)); e == nil || v != nil || calls != 1 {
				t.Fatal("post-dispatch authority drift released reply", e, calls)
			}
		})
	}
}

func TestDesktopDirectoryTLSForeignConsumerAndPreDispatchFailure(t *testing.T) {
	f := newDesktopImageFixture(t)
	calls := 0
	d, g := desktopPeer(t, f, func(w http.ResponseWriter, r *http.Request) {
		calls++
		imageReply(w, r, map[string]any{"content": []any{}})
	})
	foreign := newDesktopImageFixture(t)
	for _, resolve := range []DesktopArtifactIdentity{nil, foreign.resolve, func(context.Context) (*desktopconnection.CredentialAuthorization, error) {
		return &desktopconnection.CredentialAuthorization{}, nil
	}} {
		if _, e := d.Tools(t.Context(), resolve); e == nil {
			t.Fatal("untrusted identity")
		}
	}
	g.mu.Lock()
	r := g.services["project"]
	r.Version = "0.2.0"
	g.services["project"] = r
	g.mu.Unlock()
	if _, _, e := d.Call(t.Context(), f.resolve, "world.list", []byte(`{}`)); e == nil || calls != 0 {
		t.Fatal("directory drift dispatched", e, calls)
	}
}

func TestDesktopBudgetExplicitDirectory(t *testing.T) {
	desktopSplitCredentials(t)
	g := &Gateway{httpClient: &http.Client{}, services: desktopRegistrations(t)}
	d := desktopBuild(t, g, &desktopconnection.CredentialConsumer{}, &desktopconnection.UploadRegistry{})
	policy := d.policy
	for domain, pin := range map[string]*DesktopDomainPolicy{"project": &policy.Project, "artifact": &policy.Artifact, "world": &policy.World} {
		r := g.services[domain]
		name := domain + ".budget"
		registered := false
		for _, tool := range r.Tools {
			if tool.Name == name {
				registered = true
			}
		}
		if !registered {
			r.Tools = append(r.Tools, ToolDefinition{Name: name, Description: "Quote", InputSchema: map[string]any{"type": "object"}})
		}
		g.services[domain] = r
		names := append([]string{name}, desktopDomainNames[domain]...)
		sort.Strings(names)
		_, hash, err := desktopNamedDefinitions(r, domain, names)
		if err != nil {
			t.Fatal(err)
		}
		pin.ToolsSHA256 = hash
	}
	if d.current() != nil || d.admitted("project.budget") || d.admitted("artifact.budget") || d.admitted("world.budget") {
		t.Fatal("old pin expanded or invalidated")
	}
	next, err := NewDesktop(g, d.consumer, d.artifact, d.image, policy)
	if err != nil {
		t.Fatal(err)
	}
	for domain, target := range map[string]string{"project": "project.list", "world": "world.list", "artifact": "artifact.read"} {
		name := domain + ".budget"
		quote := func(target string) error {
			b, _ := json.Marshal(map[string]any{"tool": target, "arguments": map[string]any{}})
			_, err := next.arguments(name, b)
			return err
		}
		if err := quote(target); err != nil {
			t.Fatal(name, err)
		}
		for _, other := range []string{name, "artifact.delete", "world.list", "project.create", "project.list", "artifact.read"} {
			if other != target && quote(other) == nil {
				t.Fatal("escaped directory", name, other)
			}
		}
		if _, err := next.arguments(name, []byte(`{"tool":"`+target+`","arguments":{},"limit":1}`)); err == nil {
			t.Fatal("unexpected parameter")
		}
	}
	next.definitions["project.create"] = ToolDefinition{Name: "project.create"}
	if _, err := next.arguments("project.budget", []byte(`{"tool":"project.create","arguments":{}}`)); err == nil {
		t.Fatal("hidden project extension")
	}
	r := g.services["world"]
	for i := range r.Tools {
		if r.Tools[i].Name == "world.budget" {
			r.Tools[i].Description += " drift"
		}
	}
	if next.current() == nil {
		t.Fatal("quote definition drift accepted")
	}
}
