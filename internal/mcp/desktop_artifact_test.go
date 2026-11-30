package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
)

func desktopArtifactID() string { return uuid.Must(uuid.NewV7()).String() }
func TestDesktopArtifactBoundaryRejectsMalformedReplies(t *testing.T) {
	i := desktopconnection.UploadIntent{ProjectID: desktopArtifactID(), RevisionID: desktopArtifactID(), WriteID: desktopArtifactID(), SHA256: strings.Repeat("a", 64), Size: 4}
	ref := project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}
	u := desktopconnection.UploadRegistration{OrganizationID: desktopArtifactID(), SubjectID: desktopArtifactID(), Intent: i, ContentRef: &ref}
	v := project.ContentVersion{SchemaVersion: 2, ContentRef: ref, OrganizationID: u.OrganizationID, CreatedBy: u.SubjectID, SHA256: i.SHA256, Size: i.Size, MIME: "text/plain", VersionNo: 1, CreatedAt: time.Now(), Source: project.Source{Kind: "user_import", ProjectID: i.ProjectID}}
	u.Intent.RequestSHA256 = artifactWriteSHA(i, "user_import", "text/plain", "")
	if !validDesktopArtifactVersion(v, u, ref.StoreID) {
		t.Fatal("valid immutable receipt rejected")
	}
	for _, change := range []func(*project.ContentVersion){
		func(v *project.ContentVersion) { v.StoreID = desktopArtifactID() }, func(v *project.ContentVersion) { v.ArtifactID = desktopArtifactID() },
		func(v *project.ContentVersion) { v.VersionID = desktopArtifactID() }, func(v *project.ContentVersion) { v.OrganizationID = desktopArtifactID() },
		func(v *project.ContentVersion) { v.CreatedBy = desktopArtifactID() }, func(v *project.ContentVersion) { v.SHA256 = strings.Repeat("b", 64) },
		func(v *project.ContentVersion) { v.Size++ }, func(v *project.ContentVersion) { v.SchemaVersion = 1 }, func(v *project.ContentVersion) { v.Source.TaskID = desktopArtifactID() },
		func(v *project.ContentVersion) { v.MIME = "text/markdown" }, func(v *project.ContentVersion) { v.Source.Kind = "user_edit" },
	} {
		bad := v
		change(&bad)
		if validDesktopArtifactVersion(bad, u, ref.StoreID) {
			t.Fatal("wrong receipt accepted")
		}
	}
	good := DesktopUpload{desktopArtifactID(), ref.VersionID, ref.ArtifactID, "prepared", ""}
	good.ContentPath = "/v2/artifacts/uploads/" + good.UploadID + "/content"
	if !good.valid() {
		t.Fatal("valid upload rejected")
	}
	good.ContentPath = "https://other.invalid/content"
	if good.valid() {
		t.Fatal("arbitrary upload URL accepted")
	}
	if _, e := NewDesktopArtifact(nil, nil, ref.StoreID); !errors.Is(e, project.ErrInvalid) {
		t.Fatal(e)
	}
}

type desktopArtifactBrowser struct {
	p desktopconnection.BrowserIdentity
}

func (b desktopArtifactBrowser) ResolveBrowser(context.Context, string) (desktopconnection.BrowserIdentity, error) {
	return b.p, nil
}

type desktopArtifactIntent struct{}

func (desktopArtifactIntent) CheckIntent(context.Context, desktopconnection.BrowserIdentity, desktopconnection.CreateRequest) error {
	return nil
}

type desktopArtifactCore struct{ reply map[string]any }

func (c desktopArtifactCore) Receiver() string { return "core" }
func (c desktopArtifactCore) Call(context.Context, string, any) ([]byte, error) {
	return json.Marshal(c.reply)
}

type desktopArtifactAuthority struct {
	mu       sync.Mutex
	denied   bool
	delegate desktopconnection.UploadWriteAuthority
}

func (f *desktopArtifactAuthority) AuthorizeUploadWrite(ctx context.Context, p project.Principal, i desktopconnection.UploadIntent, ref *project.ContentRef) error {
	f.mu.Lock()
	denied, delegate := f.denied, f.delegate
	f.mu.Unlock()
	if denied {
		return project.ErrForbidden
	}
	if delegate != nil {
		return delegate.AuthorizeUploadWrite(ctx, p, i, ref)
	}
	return nil
}

type desktopReadCounter struct{ count int }

func (r *desktopReadCounter) Read([]byte) (int, error) { r.count++; return 0, io.EOF }

func desktopArtifactRegistryFixture(t *testing.T, requestID ...func() string) (*desktopconnection.UploadRegistry, func() *desktopconnection.CredentialAuthorization, *desktopArtifactAuthority, desktopconnection.BrowserIdentity) {
	t.Helper()
	ctx := t.Context()
	db := testdb.New(t)
	if e := migrations.Apply(ctx, db); e != nil {
		t.Fatal(e)
	}
	identity := desktopconnection.BrowserIdentity{StationID: desktopArtifactID(), OrganizationID: desktopArtifactID(), SubjectID: desktopArtifactID(), Kind: "business_browser"}
	s, e := desktopconnection.New(db, identity.StationID, "https://studio.example.invalid", "dev", desktopArtifactBrowser{identity}, desktopArtifactIntent{})
	if e != nil {
		t.Fatal(e)
	}
	c, e := s.Create(ctx, "browser-fixture", desktopArtifactID(), desktopconnection.CreateRequest{IntentID: desktopArtifactID(), DeviceID: "device-fixture", HostProductID: "workbuddy", ScopeID: "workbuddy-b01-v1", EnvironmentRef: "dev", ReleaseID: "release-1", ManifestSHA256: strings.Repeat("a", 64), Label: "Desktop"})
	if e != nil {
		t.Fatal(e)
	}
	core := desktopArtifactCore{map[string]any{"credential_id": desktopArtifactID(), "kind": "business_mcp", "station_id": c.StationID, "organization_id": c.OrganizationID, "subject_id": c.OwnerUserID, "connection_id": c.ConnectionID, "device_id": c.DeviceID, "host_product_id": c.HostProductID, "resource": "https://studio.example.invalid/mcp/desktop/" + c.ConnectionID, "scope_id": c.ScopeID, "connection_revision": c.Revision, "authorization_epoch": c.AuthorizationEpoch, "mapping_id": desktopArtifactID(), "mapping_epoch": 1, "expires_at": time.Now().Add(time.Hour).UTC()}}
	consumer, e := desktopconnection.NewCredentialConsumer(s, core)
	if e != nil {
		t.Fatal(e)
	}
	auth := func() *desktopconnection.CredentialAuthorization {
		t.Helper()
		id := desktopArtifactID()
		if len(requestID) > 0 {
			id = requestID[0]()
		}
		a, e := consumer.Resolve(ctx, "credential-fixture", c.ConnectionID, id)
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	authority := &desktopArtifactAuthority{}
	registry, e := desktopconnection.NewUploadRegistry(consumer, authority)
	if e != nil {
		t.Fatal(e)
	}
	return registry, auth, authority, identity
}

// All listeners and database work in this test execute on 5090 dev only. The
// Artifact peer is an explicit HTTPS protocol fixture, not the storage service.
func TestDesktopArtifactTLSRegistrationTransportAndIntegrity(t *testing.T) {
	ctx := t.Context()
	registry, auth, authority, identity := desktopArtifactRegistryFixture(t)
	data := "evidence for WorkBuddy"
	sum := sha256.Sum256([]byte(data))
	i := desktopconnection.UploadIntent{ProjectID: desktopArtifactID(), RevisionID: desktopArtifactID(), WriteID: desktopArtifactID(), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	ref := project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}
	u := DesktopUpload{desktopArtifactID(), ref.VersionID, ref.ArtifactID, "prepared", ""}
	u.ContentPath = "/v2/artifacts/uploads/" + u.UploadID + "/content"
	v := project.ContentVersion{SchemaVersion: 2, ContentRef: ref, OrganizationID: identity.OrganizationID, CreatedBy: identity.SubjectID, SHA256: i.SHA256, Size: i.Size, MIME: "text/plain", VersionNo: 1, CreatedAt: time.Now().UTC(), Source: project.Source{Kind: "user_import", ProjectID: i.ProjectID}}
	var mu sync.Mutex
	badVersion, corruptContent, redirect, uploaded, committed := false, false, false, false, false
	calls, redirectCalls := 0, 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("a", 32) || r.Header.Get("X-User-Id") != identity.SubjectID || r.Header.Get("X-Organization-Id") != identity.OrganizationID || !project.ValidID(r.Header.Get("X-Request-Id")) || r.Header.Get("Cookie") != "" {
			t.Error("private service or real principal lost")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/redirect-target" {
			redirectCalls++
			return
		}
		if redirect {
			w.Header().Set("Location", "/redirect-target")
			w.WriteHeader(302)
			return
		}
		version := v
		if badVersion {
			version.StoreID = desktopArtifactID()
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/v2/artifacts/uploads":
			var req struct {
				WriteID string         `json:"write_id"`
				Source  project.Source `json:"source"`
				SHA256  string         `json:"sha256"`
				Size    int64          `json:"size"`
				MIME    string         `json:"mime"`
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.WriteID != i.WriteID || req.SHA256 != i.SHA256 || req.Size != i.Size || req.Source != v.Source || req.MIME != v.MIME {
				t.Error("prepare no longer matches original request")
			}
			json.NewEncoder(w).Encode(u)
		case r.Method == "PUT" && r.URL.Path == u.ContentPath:
			b, e := io.ReadAll(io.LimitReader(r.Body, i.Size+1))
			if e != nil || string(b) != data || r.ContentLength != i.Size {
				t.Error("upload bytes changed")
			}
			uploaded = true
			json.NewEncoder(w).Encode(u)
		case r.Method == "POST" && r.URL.Path == "/v2/artifacts/uploads/"+u.UploadID+"/commit":
			if !uploaded {
				w.WriteHeader(409)
				json.NewEncoder(w).Encode(map[string]string{"code": "CONTENT_NOT_READY", "message": "not ready", "request_id": r.Header.Get("X-Request-Id")})
				return
			}
			committed = true
			json.NewEncoder(w).Encode(version)
		case r.Method == "GET" && r.URL.Path == "/v2/artifacts/uploads/"+u.UploadID:
			reply := u
			if committed {
				reply.State = "committed"
			}
			json.NewEncoder(w).Encode(reply)
		case r.Method == "GET" && r.URL.Path == "/v2/artifacts/"+ref.VersionID:
			json.NewEncoder(w).Encode(version)
		case r.Method == "GET" && r.URL.Path == "/v2/artifacts/"+ref.VersionID+"/content":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			body := data
			if corruptContent {
				body = strings.Repeat("x", len(data))
			}
			io.WriteString(w, body)
		default:
			t.Error("unexpected downstream route")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_ARTIFACT_URL", server.URL)
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
	g := NewGatewayWithClient(nil)
	g.httpClient.Transport = server.Client().Transport
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: server.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.write"}, {Name: "artifact.read"}}}
	d, e := NewDesktopArtifact(g, registry, ref.StoreID)
	if e != nil {
		t.Fatal(e)
	}
	reply, e := d.PrepareNew(ctx, auth(), i, "user_import", "text/plain")
	if e != nil || reply.UploadID != u.UploadID {
		t.Fatal("Prepare", e)
	}
	if _, e = d.ReadCompleted(ctx, auth(), ref, 1<<20); e == nil {
		t.Fatal("prepared accepted as persisted evidence")
	}
	if _, e = d.Commit(ctx, auth(), u.UploadID); !errors.Is(e, project.ErrNotReady) {
		t.Fatal("missing bytes commit accepted", e)
	}
	authority.mu.Lock()
	authority.denied = true
	authority.mu.Unlock()
	reader := &desktopReadCounter{}
	mu.Lock()
	before := calls
	mu.Unlock()
	if _, e = d.Put(ctx, auth(), u.UploadID, reader, i.Size); !errors.Is(e, desktopconnection.ErrForbidden) || reader.count != 0 {
		t.Fatal("unauthorized input consumed", e)
	}
	mu.Lock()
	if calls != before {
		t.Fatal("unauthorized downstream request")
	}
	mu.Unlock()
	authority.mu.Lock()
	authority.denied = false
	authority.mu.Unlock()
	if _, e = d.Put(ctx, auth(), u.UploadID, strings.NewReader(data), i.Size); e != nil {
		t.Fatal("Put", e)
	}
	mu.Lock()
	badVersion = true
	mu.Unlock()
	if _, e = d.Commit(ctx, auth(), u.UploadID); !errors.Is(e, project.ErrDependency) {
		t.Fatal("wrong store commit trusted", e)
	}
	if _, e = registry.ResolveCompleted(ctx, auth(), ref); e == nil {
		t.Fatal("invalid commit marked completed")
	}
	mu.Lock()
	badVersion = false
	mu.Unlock()
	if _, e = d.Commit(ctx, auth(), u.UploadID); e != nil {
		t.Fatal("commit reconciliation", e)
	}
	if b, e := d.ReadCompleted(ctx, auth(), ref, 1<<20); e != nil || string(b) != data {
		t.Fatal("readback", e)
	}
	mu.Lock()
	corruptContent = true
	mu.Unlock()
	if _, e = d.ReadCompleted(ctx, auth(), ref, 1<<20); !errors.Is(e, project.ErrDependency) {
		t.Fatal("corrupt bytes trusted", e)
	}
	mu.Lock()
	redirect = true
	mu.Unlock()
	if _, e = d.Status(ctx, auth(), u.UploadID); !errors.Is(e, project.ErrDependency) {
		t.Fatal("redirect accepted", e)
	}
	mu.Lock()
	if redirectCalls != 0 {
		t.Fatal("followed redirect")
	}
	mu.Unlock()
}
