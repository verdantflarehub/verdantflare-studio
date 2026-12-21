package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type desktopArtifactRequestCounter struct {
	next  http.RoundTripper
	host  string
	mu    sync.Mutex
	calls int
}

func (c *desktopArtifactRequestCounter) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == c.host {
		c.mu.Lock()
		c.calls++
		c.mu.Unlock()
	}
	return c.next.RoundTrip(r)
}
func (c *desktopArtifactRequestCounter) count() int { c.mu.Lock(); defer c.mu.Unlock(); return c.calls }

func desktopSnapshotFixture() desktopProjectSnapshot {
	pid, rev, file := desktopArtifactID(), desktopArtifactID(), desktopArtifactID()
	ref := project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}
	return desktopProjectSnapshot{Result: project.Result{ProjectID: pid, RevisionID: rev, ManifestRef: ref,
		Manifest: project.Manifest{SchemaVersion: 1, Kind: "project", ProjectID: pid, Name: "Project", Category: "test", Status: "active", EntryDocumentID: file,
			Files: []project.File{{ID: file, Path: "entry.md", Role: "document", Content: ref}}, Selections: []project.Selection{}, AssetRefs: []project.AssetRef{}, RunRefs: []project.RunRef{}, DomainDocuments: []project.DomainDocument{}}, Invalidated: []string{}},
		HeadRevisionID: rev, CreatedAt: time.Now().UTC(), CanWrite: true, LifecycleVersion: 0}
}

func TestDesktopArtifactToolBoundary(t *testing.T) {
	s := desktopSnapshotFixture()
	if !validDesktopProjectSnapshot(s, s.ProjectID) {
		t.Fatal("valid Project response rejected")
	}
	for _, change := range []func(*desktopProjectSnapshot){
		func(s *desktopProjectSnapshot) { s.CanWrite = false }, func(s *desktopProjectSnapshot) { s.HeadRevisionID = desktopArtifactID() },
		func(s *desktopProjectSnapshot) { s.LifecycleVersion = -1 }, func(s *desktopProjectSnapshot) { s.Invalidated = nil },
		func(s *desktopProjectSnapshot) { s.Manifest.ProjectID = desktopArtifactID() },
	} {
		bad := s
		change(&bad)
		if validDesktopProjectSnapshot(bad, s.ProjectID) {
			t.Fatal("invalid snapshot accepted")
		}
	}
	i := desktopconnection.UploadIntent{ProjectID: s.ProjectID, WriteID: desktopArtifactID(), SHA256: strings.Repeat("a", 64), Size: 42}
	original := artifactWriteSHA(i, "user_import", "text/plain", "")
	for _, v := range []string{artifactWriteSHA(i, "user_edit", "text/plain", ""), artifactWriteSHA(i, "user_import", "text/markdown", ""), artifactWriteSHA(i, "user_import", "text/plain", s.ManifestRef.ArtifactID)} {
		if original == v {
			t.Fatal("different original request shares descriptor")
		}
	}
	var d *DesktopArtifact
	if _, e := d.Tool(t.Context(), nil, "artifact.delete", []byte(`{}`)); !errors.Is(e, project.ErrForbidden) {
		t.Fatal("delete reached dependency", e)
	}
	if desktopArtifactTextMIME("text/plain; charset=latin-1") || desktopArtifactTextMIME("application/octet-stream") || !desktopArtifactTextMIME("application/example+json") {
		t.Fatal("text MIME boundary")
	}
}

// Uses actual Artifact/PostgreSQL, but the Project service is an explicit TLS
// protocol peer. It does not prove a real Project lifecycle or desktop login.
func TestDesktopArtifactToolsRealArtifactAndProjectProtocol(t *testing.T) {
	ctx := t.Context()
	d, auth, writeAuthority, identity := desktopRealArtifact(t)
	snapshot := desktopSnapshotFixture()
	var mu sync.Mutex
	projectCalls := 0
	denied, badSnapshot, reader := false, false, false
	wireFault := ""
	var granted project.ContentRef
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		projectCalls++
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", r.Header.Get("X-Request-Id"))
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("p", 32) || r.Header.Get("X-User-Id") != identity.SubjectID || r.Header.Get("X-Organization-Id") != identity.OrganizationID || r.Header.Get("Cookie") != "" {
			t.Error("Project service identity lost")
		}
		if r.URL.Path == "/internal/v1/project/open" {
			var input struct {
				ProjectID    string `json:"project_id"`
				RequireWrite bool   `json:"require_write"`
			}
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.ProjectID != snapshot.ProjectID || !input.RequireWrite {
				t.Error("open did not require original project write")
			}
			s := snapshot
			if badSnapshot {
				s.LifecycleVersion = -1
			}
			if reader {
				s.CanWrite = false
			}
			if wireFault != "" {
				raw, _ := json.Marshal(s)
				var fields map[string]any
				_ = json.Unmarshal(raw, &fields)
				switch wireFault {
				case "project":
					fields["project_id"] = desktopArtifactID()
				case "head":
					fields["head_revision_id"] = desktopArtifactID()
				case "write":
					fields["can_write"] = false
				case "lifecycle":
					fields["lifecycle_version"] = "0" // Numeric zero is the valid initial version.
				case "extra":
					fields["admin"] = true
				case "missing":
					delete(fields, "can_delete")
				case "request":
					w.Header().Set("X-Request-Id", desktopArtifactID())
				case "duplicate":
					_, _ = w.Write(append([]byte(`{"can_write":true,`), raw[1:]...))
					return
				case "redirect":
					w.Header().Set("Location", "/redirect-target")
					w.WriteHeader(302)
					return
				}
				_ = json.NewEncoder(w).Encode(fields)
				return
			}
			_ = json.NewEncoder(w).Encode(s)
			return
		}
		if r.URL.Path == "/internal/v1/project/authorize_content" {
			if r.Method != http.MethodPost {
				t.Error("unexpected Project path")
				w.WriteHeader(404)
				return
			}
			var input project.Permission
			expected := project.Access{ProjectID: snapshot.ProjectID, RevisionID: snapshot.RevisionID}
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.Action != "read" || input.Access == nil || *input.Access != expected || input.Version == nil || input.Version.OrganizationID != identity.OrganizationID || input.Version.ContentRef != granted {
				t.Error("wrong fixed content scope")
				w.WriteHeader(403)
				return
			}
			if denied {
				w.WriteHeader(403)
			}
			_ = json.NewEncoder(w).Encode(map[string]bool{"allowed": !denied})
			return
		}
		if r.URL.Path != "/internal/v1/project/authorize_transfer" {
			t.Error("unexpected Project path")
			w.WriteHeader(404)
			return
		}
		var input ProjectTransferRequest
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Target.ProjectID != snapshot.ProjectID {
			t.Error("wrong fixed target")
		}
		if input.Target.RevisionID != snapshot.RevisionID {
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"code":"conflict"}`))
			return
		}
		if denied || !validProjectTransfer(input) || (input.Action == "read" && (input.ContentRef == nil || (*input.ContentRef != snapshot.ManifestRef && *input.ContentRef != granted))) || (input.Action == "write" && reader) {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"code":"forbidden"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"allowed": true, "action": input.Action, "target": input.Target, "content_ref": input.ContentRef, "authorization_revision": strings.Repeat("a", 64)})
	}))
	defer peer.Close()
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", peer.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	origin, _ := d.gateway.BusinessEndpoint("artifact")
	target, _ := url.Parse(origin)
	wire := &desktopTransferTamper{next: peer.Client().Transport}
	counter := &desktopArtifactRequestCounter{next: wire, host: target.Host}
	d.gateway.httpClient = &http.Client{Transport: counter}
	d.gateway.services["project"] = ServiceRegistration{Domain: "project", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "project.open"}}}
	writeAuthority.mu.Lock()
	writeAuthority.delegate = d.gateway
	writeAuthority.mu.Unlock()
	call := func(name string, value any) (any, error) {
		b, e := json.Marshal(value)
		if e != nil {
			t.Fatal(e)
		}
		return d.Tool(ctx, auth(), name, b)
	}
	text := "WorkBuddy original tool round trip"
	request := map[string]any{"mode": "text", "write_id": desktopArtifactID(), "source": project.Source{Kind: "user_import", ProjectID: snapshot.ProjectID}, "mime": "text/plain", "text": text}
	value, e := call("artifact.write", request)
	if e != nil {
		t.Fatal("original text", e)
	}
	v := value.(map[string]any)["version"].(project.ContentVersion)
	if v.SHA256 == "" || v.Size != int64(len(text)) {
		t.Fatal("missing real receipt")
	}
	if _, e = call("artifact.write", request); e != nil {
		t.Fatal("completed same-key recovery", e)
	}
	request["mime"] = "text/markdown"
	if _, e = call("artifact.write", request); !errors.Is(e, project.ErrIdempotency) {
		t.Fatal("changed completed descriptor accepted", e)
	}
	request["mime"] = "text/plain"
	request["artifact_id"] = v.ArtifactID
	if _, e = call("artifact.write", request); !errors.Is(e, project.ErrIdempotency) {
		t.Fatal("new object retry changed into existing-container request", e)
	}
	delete(request, "artifact_id")
	mu.Lock()
	savedRevision := snapshot.RevisionID
	snapshot.RevisionID = desktopArtifactID()
	snapshot.HeadRevisionID = snapshot.RevisionID
	mu.Unlock()
	beforeArtifact := counter.count()
	if _, e = call("artifact.write", request); !errors.Is(e, desktopconnection.ErrRevision) {
		t.Fatal("original retry rebound after head changed", e)
	}
	if counter.count() != beforeArtifact {
		t.Fatal("head conflict reached Artifact")
	}
	mu.Lock()
	snapshot.RevisionID = savedRevision
	snapshot.HeadRevisionID = savedRevision
	mu.Unlock()
	for _, mode := range []string{"metadata", "text", "download"} {
		out, e := call("artifact.read", map[string]any{"mode": mode, "content_ref": v.ContentRef})
		if e != nil {
			t.Fatal(mode, e)
		}
		m := out.(map[string]any)
		if mode == "text" && m["text"] != text {
			t.Fatal("real text mismatch")
		}
		if mode == "download" {
			path, ok := m["content_path"].(string)
			if !ok || !strings.HasPrefix(path, "/v2/artifacts/"+v.VersionID+"/content?") {
				t.Fatal("uncontrolled download path")
			}
		}
	}
	// Explicit Project reader access must not require write; implicit completed
	// readback must still require its original write permission.
	mu.Lock()
	granted = v.ContentRef
	reader = true
	mu.Unlock()
	writeAuthority.mu.Lock()
	writeAuthority.denied = true
	writeAuthority.mu.Unlock()
	access := project.Access{ProjectID: snapshot.ProjectID, RevisionID: snapshot.RevisionID}
	if _, e = call("artifact.read", map[string]any{"mode": "text", "content_ref": v.ContentRef, "access": access}); e != nil {
		t.Fatal("reader incorrectly required write", e)
	}
	if _, e = call("artifact.read", map[string]any{"mode": "text", "content_ref": v.ContentRef}); !errors.Is(e, desktopconnection.ErrForbidden) {
		t.Fatal("implicit read lost original write check", e)
	}
	mu.Lock()
	denied = true
	before := projectCalls
	mu.Unlock()
	if _, e = call("artifact.read", map[string]any{"mode": "text", "content_ref": v.ContentRef, "access": access}); !errors.Is(e, project.ErrForbidden) {
		t.Fatal("revoked reader returned bytes", e)
	}
	if _, e = call("artifact.delete", map[string]any{"content_ref": v.ContentRef, "reason": "test"}); !errors.Is(e, project.ErrForbidden) {
		t.Fatal("delete accepted", e)
	}
	mu.Lock()
	if projectCalls != before+1 {
		t.Error("delete contacted Project")
	}
	denied = false
	reader = false
	mu.Unlock()
	writeAuthority.mu.Lock()
	writeAuthority.denied = false
	writeAuthority.mu.Unlock()
	// Existing container must appear in the real snapshot; an unrelated ID is
	// rejected before Artifact. The associated ID creates a new fixed version.
	mu.Lock()
	snapshot.ManifestRef = v.ContentRef
	snapshot.Manifest.Files[0].Content = v.ContentRef
	mu.Unlock()
	request["write_id"] = desktopArtifactID()
	request["artifact_id"] = desktopArtifactID()
	beforeArtifact = counter.count()
	if _, e = call("artifact.write", request); !errors.Is(e, project.ErrForbidden) {
		t.Fatal("unassociated container accepted", e)
	}
	if counter.count() != beforeArtifact {
		t.Fatal("unassociated container reached Artifact")
	}
	request["artifact_id"] = v.ArtifactID
	value, e = call("artifact.write", request)
	if e != nil {
		t.Fatal("associated new version", e)
	}
	next := value.(map[string]any)["version"].(project.ContentVersion)
	if next.ArtifactID != v.ArtifactID || next.VersionID == v.VersionID || next.VersionNo != v.VersionNo+1 {
		t.Fatal("existing container new version mismatch")
	}
	wire.mu.Lock()
	wire.oldVersion = true
	wire.prior = v.ContentRef
	wire.mu.Unlock()
	request["write_id"] = desktopArtifactID()
	if _, e = call("artifact.write", request); !errors.Is(e, project.ErrDependency) {
		t.Fatal("old version rebound as new upload", e)
	}
	registration, e := d.registry.ResolveWrite(ctx, auth(), request["write_id"].(string))
	if e != nil || registration.State != "preparing" || registration.ContentRef != nil {
		t.Fatal("old-version response was bound locally", e)
	}
	wire.mu.Lock()
	wire.oldVersion = false
	wire.mu.Unlock()
	request["write_id"] = desktopArtifactID()
	mu.Lock()
	badSnapshot = true
	mu.Unlock()
	if _, e = call("artifact.write", request); !errors.Is(e, project.ErrDependency) {
		t.Fatal("invalid lifecycle accepted", e)
	}
	mu.Lock()
	badSnapshot = false
	mu.Unlock()
	for _, fault := range []string{"project", "head", "write", "lifecycle", "extra", "missing", "request", "duplicate", "redirect"} {
		mu.Lock()
		wireFault = fault
		mu.Unlock()
		request["write_id"] = desktopArtifactID()
		beforeArtifact = counter.count()
		if _, e = call("artifact.write", request); !errors.Is(e, project.ErrDependency) {
			t.Fatal("malformed Project reply accepted", fault, e)
		}
		if counter.count() != beforeArtifact {
			t.Fatal("malformed Project reply reached Artifact", fault)
		}
	}
	mu.Lock()
	wireFault = ""
	mu.Unlock()
	// Prepare/PUT/status/commit retains the original public tool envelopes.
	data := "prepared via original tool"
	sum := sha256.Sum256([]byte(data))
	value, e = call("artifact.write", map[string]any{"mode": "prepare", "write_id": desktopArtifactID(), "source": project.Source{Kind: "user_edit", ProjectID: snapshot.ProjectID}, "mime": "text/plain", "sha256": hex.EncodeToString(sum[:]), "size": len(data)})
	if e != nil {
		t.Fatal("prepare tool", e)
	}
	u := value.(map[string]any)["upload"].(DesktopUpload)
	if _, e = d.Put(ctx, auth(), u.UploadID, strings.NewReader(data), int64(len(data))); e != nil {
		t.Fatal("prepared PUT", e)
	}
	if _, e = call("artifact.write", map[string]any{"mode": "status", "upload_id": u.UploadID}); e != nil {
		t.Fatal("status tool", e)
	}
	if _, e = call("artifact.write", map[string]any{"mode": "commit", "upload_id": u.UploadID}); e != nil {
		t.Fatal("commit tool", e)
	}
	for _, bad := range []string{
		`{"mode":"status","mode":"commit","upload_id":"` + u.UploadID + `"}`,
		`{"mode":"text","write_id":"` + desktopArtifactID() + `","source":{"kind":"user_import","project_id":"` + snapshot.ProjectID + `"},"mime":"text/plain"}`,
		`{"mode":"status","upload_id":"` + u.UploadID + `","source":{}}`,
	} {
		mu.Lock()
		before = projectCalls
		mu.Unlock()
		if _, e = d.Tool(ctx, auth(), "artifact.write", []byte(bad)); !errors.Is(e, project.ErrInvalid) {
			t.Fatal("malformed shape accepted", e)
		}
		mu.Lock()
		if projectCalls != before {
			t.Error("invalid input reached Project")
		}
		mu.Unlock()
	}
}
