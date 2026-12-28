package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestDesktopStationMediaReceipt(t *testing.T) {
	p := project.Principal{OrganizationID: desktopArtifactID(), SubjectID: desktopArtifactID(), RequestID: desktopArtifactID()}
	ref := project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}
	i := desktopconnection.UploadIntent{ProjectID: desktopArtifactID(), WriteID: desktopArtifactID(), SHA256: strings.Repeat("a", 64), Size: 17}
	i.RequestSHA256 = artifactWriteSHA(i, "user_import", "audio/wav", "")
	u := desktopconnection.UploadRegistration{State: "uploading", UploadID: desktopArtifactID(), Intent: i, ContentRef: &ref, OrganizationID: p.OrganizationID, SubjectID: p.SubjectID}
	v := project.ContentVersion{SchemaVersion: 2, ContentRef: ref, OrganizationID: p.OrganizationID, CreatedBy: p.SubjectID, SHA256: i.SHA256, Size: i.Size, MIME: "audio/wav", VersionNo: 1, CreatedAt: time.Now().UTC(), Source: project.Source{Kind: "user_import", ProjectID: i.ProjectID}}
	hit := mediaFromVersion(v)
	for _, tc := range []struct {
		name               string
		completed, success bool
		commits, resolves  int32
	}{
		{"registered", false, true, 1, 1},
		{"retry", true, true, 0, 1},
		{"ordinary", false, false, 1, 0},
		{"ordinary-retry", true, false, 0, 1},
		{"wrong-size", false, false, 1, 1},
		{"wrong-id", false, false, 1, 0},
		{"non-media", false, false, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var commits, resolves atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Header.Get("X-Project-Id") != i.ProjectID || r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID {
					t.Error("lost project or principal")
				}
				switch r.URL.Path {
				case "/mcp":
					commits.Add(1)
					var req struct {
						Params struct {
							Name      string
							Arguments map[string]string
						}
					}
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.Params.Name != "artifact.write" || req.Params.Arguments["mode"] != "commit_media" || req.Params.Arguments["upload_id"] != u.UploadID || req.Params.Arguments["project_id"] != i.ProjectID {
						t.Error("unexpected commit")
					}
					out := hit
					switch tc.name {
					case "wrong-size":
						out.Size++
					case "wrong-id":
						out.ArtifactID = "vfa1_" + desktopArtifactID()
					case "non-media":
						out.MIME = "text/plain"
					}
					var data any = out
					if tc.name == "ordinary" {
						data = map[string]string{"code": "PERMISSION_DENIED", "request_id": p.RequestID}
					}
					json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"isError": tc.name == "ordinary", "structuredContent": data}})
				case "/v2/artifacts/media/resolve":
					resolves.Add(1)
					if tc.name == "ordinary-retry" {
						w.WriteHeader(404)
						json.NewEncoder(w).Encode(map[string]string{"code": "NOT_FOUND", "message": "missing", "request_id": p.RequestID})
						return
					}
					json.NewEncoder(w).Encode(v)
				default:
					t.Error("unexpected fallback")
					w.WriteHeader(404)
				}
			}))
			defer peer.Close()
			t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
			t.Setenv("STUDIO_ARTIFACT_URL", peer.URL)
			t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
			g := NewGatewayWithClient(nil)
			g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.write"}}}
			d := DesktopArtifact{gateway: g, storeID: ref.StoreID}
			reg := u
			if tc.completed {
				reg.State = "completed"
			}
			got, err := d.stationMediaReceipt(t.Context(), p, reg)
			if tc.name == "ordinary" && err != project.ErrForbidden {
				t.Fatal("Station permission denial lost")
			}
			if (err == nil) != tc.success || tc.success && got != hit || !tc.success && got != (mediaReceipt{}) || commits.Load() != tc.commits || resolves.Load() != tc.resolves {
				t.Fatalf("error=%v commits=%d resolves=%d", err, commits.Load(), resolves.Load())
			}
		})
	}
}

func TestPortraitFrameLookupWithNamedProjectSource(t *testing.T) {
	// Decode the actual Project wire shape independently of Studio's snapshot type.
	// A group display name must never confer write access or escape into the reply.
	for _, tc := range []struct {
		name      string
		source    string
		write, ok bool
	}{
		{"named", `{"kind":"group","role":"editor","name":"示例组"}`, true, true},
		{"no grant", `{"kind":"group","role":"editor","name":"示例组"}`, false, false},
		{"wrong type", `{"kind":"group","role":"editor","name":7}`, true, false},
		{"unexpected field", `{"kind":"group","role":"editor","extra":true}`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := project.Principal{OrganizationID: desktopArtifactID(), SubjectID: desktopArtifactID(), RequestID: desktopArtifactID()}
			snap := desktopSnapshotFixture()
			snap.CanWrite = tc.write
			wire := struct {
				desktopProjectSnapshot
				Sources []json.RawMessage `json:"access_sources"`
			}{snap, []json.RawMessage{json.RawMessage(`{"kind":"ownership","role":"owner"}`), json.RawMessage(tc.source)}}
			aid := "vfa1_" + desktopArtifactID()
			var opens, lookups atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Request-Id", p.RequestID)
				switch r.URL.Path {
				case "/internal/v1/project/open":
					opens.Add(1)
					json.NewEncoder(w).Encode(wire)
				case "/mcp":
					lookups.Add(1)
					hit := mediaReceipt{Status: "hit", ArtifactID: aid, SHA256: strings.Repeat("b", 64), Size: 32, MIME: "image/png"}
					json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"structuredContent": hit}})
				default:
					t.Error("unexpected route")
					w.WriteHeader(404)
				}
			}))
			defer peer.Close()
			t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "legacy")
			t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
			t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
			g := NewGatewayWithClient(nil)
			g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: peer.URL + "/mcp"}
			g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.lookup"}}}
			out, status, err := g.CallVerified(t.Context(), "artifact.lookup", map[string]any{"project_id": snap.ProjectID, "artifact_id": aid}, p, snap.ProjectID)
			if !tc.ok {
				if err == nil || out != nil || lookups.Load() != 0 {
					t.Fatal("untrusted snapshot reached lookup")
				}
				return
			}
			data, _ := json.Marshal(out)
			if err != nil || status != 200 || opens.Load() != 2 || lookups.Load() != 1 || !strings.Contains(string(data), aid) || strings.Contains(string(data), "示例组") {
				t.Fatalf("status=%d error=%v opens=%d lookups=%d", status, err, opens.Load(), lookups.Load())
			}
		})
	}
}

func TestProjectMediaRevokedDuringDispatch(t *testing.T) {
	p := project.Principal{OrganizationID: desktopArtifactID(), SubjectID: desktopArtifactID(), RequestID: desktopArtifactID()}
	snap := desktopSnapshotFixture()
	snap.AccessSources = []snapshotAccessSource{{Kind: "personal", Role: "owner"}}
	id := desktopArtifactID()
	path := "/v2/artifacts/uploads/" + id
	var revoked atomic.Bool
	var puts, calls atomic.Int32
	var resolves, grants atomic.Int32
	ref := project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", p.RequestID)
		switch r.URL.Path {
		case "/v2/artifacts/media/resolve":
			resolves.Add(1)
			json.NewEncoder(w).Encode(project.ContentVersion{
				ContentRef: ref, SchemaVersion: 2, VersionNo: 1, OrganizationID: p.OrganizationID,
				CreatedBy: p.SubjectID, CreatedAt: time.Now(), MIME: "image/png", Size: 4,
				SHA256: strings.Repeat("a", 64), Source: project.Source{Kind: "user_import", ProjectID: snap.ProjectID},
			})
		case "/internal/v1/project/authorize_content":
			var grant project.Permission
			if json.NewDecoder(r.Body).Decode(&grant) != nil || grant.Access == nil || grant.Access.ProjectID != snap.ProjectID || grant.Access.RevisionID != snap.RevisionID || grant.Version == nil || grant.Version.ContentRef != ref {
				t.Error("different project, revision or content")
			}
			grants.Add(1)
			if !revoked.Load() {
				json.NewEncoder(w).Encode(map[string]bool{"allowed": true})
				return
			}
			fallthrough
		case "/internal/v1/project/open":
			if revoked.Load() {
				w.WriteHeader(403)
				json.NewEncoder(w).Encode(map[string]string{"code": "PERMISSION_DENIED", "message": "denied", "request_id": p.RequestID})
				return
			}
			json.NewEncoder(w).Encode(snap)
		case path:
			revoked.Store(true)
			json.NewEncoder(w).Encode(DesktopUpload{UploadID: id, VersionID: desktopArtifactID(), ArtifactID: desktopArtifactID(), State: "prepared", ContentPath: path + "/content"})
		case path + "/content":
			puts.Add(1)
		case "/mcp":
			calls.Add(1)
			revoked.Store(true)
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": p.RequestID, "result": map[string]any{"structuredContent": map[string]string{"status": "pending"}}})
		default:
			t.Error("unexpected route")
			w.WriteHeader(404)
		}
	}))
	defer peer.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "legacy")
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("a", 32))
	g := NewGatewayWithClient(nil)
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: peer.URL + "/mcp"}
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.lookup"}, {Name: "artifact.write"}, {Name: "artifact.read"}}}
	body := strings.NewReader("data")
	resp, code, err := g.PutProjectMedia(t.Context(), p, snap.ProjectID, id, body, 4)
	if resp != nil {
		resp.Body.Close()
	}
	if err != project.ErrForbidden || code != 403 || puts.Load() != 0 || body.Len() != 4 {
		t.Errorf("PUT status=%d calls=%d unread=%d", code, puts.Load(), body.Len())
	}
	for i, op := range []string{"lookup", "prepare_media", "commit_media"} {
		revoked.Store(false)
		name := "artifact.write"
		args := map[string]any{"project_id": snap.ProjectID}
		if op == "lookup" {
			name = "artifact.lookup"
		} else {
			args["mode"] = op
		}
		if op == "commit_media" {
			args["upload_id"] = id
		} else {
			args["size"] = 4
			args["sha256"] = strings.Repeat("a", 64)
		}
		if op == "prepare_media" {
			args["write_id"] = desktopArtifactID()
			args["mime"] = "image/png"
		}
		result, status, e := g.CallVerified(t.Context(), name, args, p, snap.ProjectID)
		if status != 403 || e != project.ErrForbidden || result != nil || calls.Load() != int32(i+1) {
			t.Errorf("%s status=%d calls=%d", op, status, calls.Load())
		}
	}
	revoked.Store(false)
	read := map[string]any{"mode": "download", "artifact_id": "vfa1_" + ref.VersionID, "project_id": snap.ProjectID, "revision_id": snap.RevisionID}
	result, status, e := g.CallVerified(t.Context(), "artifact.read", read, p, snap.ProjectID)
	if status != 403 || e != project.ErrForbidden || result != nil || resolves.Load() != 1 || grants.Load() != 2 || calls.Load() != 4 {
		t.Errorf("read status=%d resolutions=%d grants=%d calls=%d", status, resolves.Load(), grants.Load(), calls.Load())
	}
}

func TestMediaDirectoryPin(t *testing.T) {
	r := ServiceRegistration{Domain: "artifact", Version: "0.3.0"}
	for _, name := range []string{"artifact.lookup", "artifact.read", "artifact.write", "artifact.delete"} {
		r.Tools = append(r.Tools, ToolDefinition{Name: name, Description: name, InputSchema: map[string]any{"type": "object"}})
	}
	for _, names := range [][]string{{"artifact.read", "artifact.write"}, {"artifact.lookup", "artifact.read", "artifact.write"}} {
		_, hash, err := desktopNamedDefinitions(r, "artifact", names)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := desktopPinnedDefinitions(r, "artifact", DesktopDomainPolicy{r.Version, hash})
		if err != nil || len(got) != len(names) {
			t.Fatal(got, err)
		}
		for i, name := range names {
			if got[i].Name != name {
				t.Fatal(got)
			}
		}
	}
	if _, _, err := desktopPinnedDefinitions(r, "artifact", DesktopDomainPolicy{r.Version, strings.Repeat("0", 64)}); err == nil {
		t.Fatal("accepted wrong pin")
	}
}

func TestMediaGatewayRejectsMixedScope(t *testing.T) {
	g := NewGatewayWithClient(nil)
	p := project.Principal{OrganizationID: desktopArtifactID(), SubjectID: desktopArtifactID(), RequestID: desktopArtifactID()}
	for _, name := range []string{"artifact.lookup", "artifact.write", "artifact.read"} {
		_, status, err := g.CallVerified(t.Context(), name, map[string]any{"mode": "prepare_media", "project_id": desktopArtifactID(), "artifact_id": "vfa1_" + desktopArtifactID()}, p, desktopArtifactID())
		if status != 400 || err == nil {
			t.Fatal(name, status, err)
		}
	}
}

// Real PostgreSQL and Station Artifact. Project is a scoped protocol peer.
func TestMediaDesktopAndGateway(t *testing.T) {
	ctx := t.Context()
	d, auth, authority, owner := desktopRealArtifact(t)
	snap := desktopSnapshotFixture()
	other := desktopSnapshotFixture()
	var denied atomic.Bool
	var granted atomic.Pointer[project.ContentRef]
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", r.Header.Get("X-Request-Id"))
		if denied.Load() || r.Header.Get("X-User-Id") != owner.SubjectID || r.Header.Get("X-Organization-Id") != owner.OrganizationID {
			w.WriteHeader(403)
			json.NewEncoder(w).Encode(map[string]string{"code": "PERMISSION_DENIED", "message": "Access denied", "request_id": r.Header.Get("X-Request-Id")})
			return
		}
		switch r.URL.Path {
		case "/internal/v1/project/open":
			view := snap
			var scope struct {
				ProjectID    string `json:"project_id"`
				RequireWrite bool   `json:"require_write"`
			}
			if json.NewDecoder(r.Body).Decode(&scope) != nil {
				w.WriteHeader(400)
				return
			}
			if scope.ProjectID == other.ProjectID {
				view = other
			}
			view.CanWrite = scope.RequireWrite
			json.NewEncoder(w).Encode(view)
		case "/internal/v1/project/authorize_transfer":
			var v ProjectTransferRequest
			if json.NewDecoder(r.Body).Decode(&v) != nil || !validProjectTransfer(v) || v.Target.ProjectID != snap.ProjectID || v.Target.RevisionID != snap.RevisionID || v.Action == "read" && (granted.Load() == nil || v.ContentRef == nil || *v.ContentRef != *granted.Load()) {
				w.WriteHeader(403)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"allowed": true, "action": v.Action, "target": v.Target, "content_ref": v.ContentRef, "authorization_revision": strings.Repeat("a", 64)})
		case "/internal/v1/project/authorize_content":
			var v project.Permission
			if json.NewDecoder(r.Body).Decode(&v) != nil || v.Access == nil || v.Access.ProjectID != snap.ProjectID || v.Access.RevisionID != snap.RevisionID || v.Version == nil || granted.Load() == nil || v.Version.ContentRef != *granted.Load() {
				w.WriteHeader(403)
				return
			}
			json.NewEncoder(w).Encode(map[string]bool{"allowed": true})
		default:
			t.Errorf("unexpected Project operation %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer peer.Close()
	g := d.gateway
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", peer.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	g.httpClient = peer.Client()
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "project.open"}}}
	reg := g.services["artifact"]
	reg.Tools = append(reg.Tools, ToolDefinition{Name: "artifact.lookup"})
	g.services["artifact"] = reg
	authority.mu.Lock()
	authority.delegate = g
	authority.mu.Unlock()
	type obj = map[string]any
	call := func(name string, args obj) mediaReceipt {
		t.Helper()
		b, _ := json.Marshal(args)
		v, e := d.Tool(ctx, auth(), name, b)
		if e != nil {
			t.Fatal(name, e)
		}
		return v.(mediaReceipt)
	}
	data := "reuse media fixture"
	h := sha256.Sum256([]byte(data))
	hash := hex.EncodeToString(h[:])
	query := obj{"project_id": snap.ProjectID, "sha256": hash, "size": len(data)}
	if call("artifact.lookup", query).Status != "miss" {
		t.Fatal("unexpected hit")
	}
	req := obj{"mode": "prepare_media", "project_id": snap.ProjectID, "sha256": hash, "size": len(data), "mime": "audio/wav", "write_id": desktopArtifactID()}
	u := call("artifact.write", req)
	if u.Status != "prepared" {
		t.Fatal(u)
	}
	if _, err := d.Put(ctx, auth(), u.UploadID, strings.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if got := call("artifact.write", req); got.Status != "ready" || got.UploadID != u.UploadID {
		t.Fatal(got)
	}
	hit := call("artifact.write", obj{"mode": "commit_media", "project_id": snap.ProjectID, "upload_id": u.UploadID})
	if !hit.validLookup("", hash, int64(len(data))) || call("artifact.lookup", query) != hit {
		t.Fatal(hit)
	}
	v, err := g.resolveMediaID(ctx, auth().Principal(), snap.ProjectID, hit.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	granted.Store(&v.ContentRef)
	read := obj{"mode": "download", "project_id": snap.ProjectID, "revision_id": snap.RevisionID, "artifact_id": hit.ArtifactID}
	if out := call("artifact.read", read); out.ArtifactID != hit.ArtifactID || out.ContentPath == "" {
		t.Fatal(out)
	}
	for name, args := range map[string]obj{"artifact.lookup": query, "artifact.read": read} {
		result, status, err := g.CallVerified(ctx, name, args, auth().Principal(), snap.ProjectID)
		raw, _ := json.Marshal(result)
		if err != nil || status != 200 || !strings.Contains(string(raw), hit.ArtifactID) {
			t.Fatal(name, status, err, string(raw))
		}
	}

	draft := obj{"pending_voice_binding": obj{"project_id": snap.ProjectID, "revision_id": snap.RevisionID}, "schema_version": 1, "voice_id": "sample", "label": "sample", "engine": "indextts2", "model_manifest_sha256": strings.Repeat("a", 64), "candidate_state": "candidate", "listening_review": "pending", "reference": obj{"artifact_id": hit.ArtifactID, "sha256": hash}}
	raw, _ := json.Marshal(draft)
	bind := func(desktop *DesktopArtifact, s string) (string, error) {
		return g.bindVoiceDraft(ctx, auth().Principal(), desktop, auth(), snap.ProjectID, "application/json", s)
	}
	for _, desktop := range []*DesktopArtifact{nil, d} {
		bound, e := bind(desktop, string(raw))
		var parsed struct {
			Reference struct {
				Ref project.ContentRef `json:"content_ref"`
			} `json:"reference"`
		}
		if e != nil || json.Unmarshal([]byte(bound), &parsed) != nil || parsed.Reference.Ref != v.ContentRef || strings.Contains(bound, "pending_voice_binding") {
			t.Fatal("binding", e)
		}
		if old, e := bind(desktop, bound); e != nil || old != bound {
			t.Fatal("legacy changed")
		}
		for _, bad := range []string{strings.ReplaceAll(string(raw), hash, strings.Repeat("b", 64)), strings.ReplaceAll(string(raw), snap.RevisionID, desktopArtifactID()), strings.ReplaceAll(string(raw), snap.ProjectID, desktopArtifactID())} {
			if _, e := bind(desktop, bad); e == nil {
				t.Fatal("invalid draft accepted")
			}
		}
	}
	if published, status, e := g.PublishedMedia(ctx, auth().Principal(), project.Access{ProjectID: snap.ProjectID, RevisionID: snap.RevisionID}, hit.ArtifactID); e != nil || status != 200 || published.ContentRef != v.ContentRef {
		t.Fatal("dashboard fixed ID", status, e)
	}
	// Exercise the web transfer boundary against the same Station instance.
	webData := data + "-web"
	webDigest := sha256.Sum256([]byte(webData))
	webSHA := hex.EncodeToString(webDigest[:])
	webWrite := obj{"mode": "prepare_media", "project_id": snap.ProjectID, "sha256": webSHA, "size": len(webData), "mime": "audio/wav", "write_id": desktopArtifactID()}
	webCall := func(args obj) mediaReceipt {
		t.Helper()
		result, status, err := g.CallVerified(ctx, "artifact.write", args, auth().Principal(), "")
		raw, _ := json.Marshal(result)
		var envelope struct {
			Receipt mediaReceipt `json:"structuredContent"`
		}
		if err != nil || status != 200 || json.Unmarshal(raw, &envelope) != nil || envelope.Receipt.Status == "" {
			t.Fatal("web write", status, err, string(raw))
		}
		return envelope.Receipt
	}
	web := webCall(webWrite)
	if web.Status != "prepared" {
		t.Fatal(web)
	}
	// Both projects are writable by the same actor. Check the upload binding
	// before a transport can pull any bytes from the wrong request.
	for _, target := range []struct {
		name string
		put  func(context.Context, project.Principal, string, string, io.Reader, int64) (*http.Response, int, error)
	}{
		{"other project", g.PutProjectMedia}, {"draft", g.PutDraftMedia},
	} {
		body := strings.NewReader(webData)
		rejected, status, err := target.put(ctx, auth().Principal(), other.ProjectID, web.UploadID, body, int64(len(webData)))
		if rejected != nil {
			rejected.Body.Close()
		}
		if status != 403 || err == nil || body.Len() != len(webData) {
			t.Errorf("%s scope: status=%d, consumed=%d", target.name, status, len(webData)-body.Len())
		}
	}
	// A stale directory must not allow a service URL alone to send bytes.
	delete(g.services, "artifact")
	unread := strings.NewReader(webData)
	stale, st, staleErr := g.PutProjectMedia(ctx, auth().Principal(), snap.ProjectID, web.UploadID, unread, int64(len(webData)))
	g.services["artifact"] = reg
	if stale != nil {
		stale.Body.Close()
	}
	if staleErr == nil || st != 503 || unread.Len() != len(webData) {
		t.Fatal("missing directory consumed data", st, staleErr)
	}
	denied.Store(true)
	active := func() error { return nil }
	if _, status, err := g.PutClientUpload(ctx, auth().Principal(), web.ContentPath, unread, int64(len(webData)), active); status != 403 || err == nil || unread.Len() != len(webData) {
		t.Fatal("revoked project PUT", status, err)
	}
	denied.Store(false)
	if _, status, err := g.PutClientUpload(ctx, auth().Principal(), web.ContentPath, unread, int64(len(webData)+1), active); status != 400 || err == nil || unread.Len() != len(webData) {
		t.Fatal("wrong upload length", status, err)
	}
	otherOwner := auth().Principal()
	otherOwner.SubjectID = desktopArtifactID()
	if _, status, err := g.PutClientUpload(ctx, otherOwner, web.ContentPath, unread, int64(len(webData)), active); status != 404 || err == nil || unread.Len() != len(webData) {
		t.Fatal("wrong owner", status, err)
	}
	for _, tc := range []struct {
		status int
		check  func() error
	}{{403, nil}, {403, func() error { return project.ErrForbidden }}, {503, func() error { return project.ErrDependency }}} {
		if _, status, err := g.PutClientUpload(ctx, auth().Principal(), web.ContentPath, unread, int64(len(webData)), tc.check); status != tc.status || err == nil || unread.Len() != len(webData) {
			t.Fatal("session changed before PUT", status, err)
		}
	}
	receipt, code, err := g.PutClientUpload(ctx, auth().Principal(), web.ContentPath, unread, int64(len(webData)), active)
	if err != nil || code != 200 || len(receipt) == 0 {
		t.Fatal("web PUT", code, err)
	}
	if recovered := webCall(webWrite); recovered.Status != "ready" || recovered.UploadID != web.UploadID {
		t.Fatal(recovered)
	}
	committed := webCall(obj{"mode": "commit_media", "project_id": snap.ProjectID, "upload_id": web.UploadID})
	if !committed.validLookup("", webSHA, int64(len(webData))) || committed.Status != "hit" || webCall(webWrite) != committed {
		t.Fatal("web commit", committed)
	}
	if desktop := call("artifact.lookup", obj{"project_id": snap.ProjectID, "artifact_id": committed.ArtifactID}); desktop != committed {
		t.Fatal("web/desktop identity", desktop)
	}
	// Task visibility alone never grants access to an unpublished version.
	taskID := "tela-20261225000000-0001"
	tela := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := obj{"project_id": snap.ProjectID, "task_id": taskID, "status": "running"}
		if !denied.Load() {
			data["fixed_inputs"] = obj{"audio": committed.ArtifactID}
		}
		json.NewEncoder(w).Encode(obj{"jsonrpc": "2.0", "id": r.Header.Get("X-Request-Id"), "result": obj{"structuredContent": data}})
	}))
	defer tela.Close()
	g.services["tela"] = ServiceRegistration{Domain: "tela", Endpoint: tela.URL + "/mcp", Tools: []ToolDefinition{{Name: "tela.status"}}}
	a := project.Access{ProjectID: snap.ProjectID}
	if _, _, status, _ := g.TelaMedia(ctx, auth().Principal(), a, taskID, "audio", committed.ArtifactID); status != 403 {
		t.Fatal("unpublished", status)
	}
	webVersion, err := g.resolveMediaID(ctx, auth().Principal(), snap.ProjectID, committed.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	granted.Store(&webVersion.ContentRef)
	input, revision, status, err := g.TelaMedia(ctx, auth().Principal(), a, taskID, "audio", committed.ArtifactID)
	if err != nil || status != 200 || revision != snap.RevisionID {
		t.Fatal("Tela descriptor", status, err)
	}
	q := url.Values{"store_id": {input.StoreID}, "artifact_id": {input.ArtifactID}, "project_id": {a.ProjectID}, "project_revision_id": {revision}}
	download := func() (*http.Response, int, error) {
		return g.Transfer(ctx, auth().Principal(), "GET", "/v2/artifacts/"+input.VersionID+"/content", q.Encode(), nil, 0)
	}
	stream, status, err := download()
	if err != nil || status != 200 {
		t.Fatal("Tela stream", status, err)
	}
	content, err := io.ReadAll(stream.Body)
	stream.Body.Close()
	if err != nil || string(content) != webData {
		t.Fatal("Tela bytes mismatch")
	}
	granted.Store(&v.ContentRef)
	if _, status, _ := download(); status != 403 {
		t.Fatal("revoked reference", status)
	}
	denied.Store(true)
	a.RevisionID = revision
	if _, _, status, _ := g.TelaMedia(ctx, auth().Principal(), a, taskID, "audio", committed.ArtifactID); status != 403 {
		t.Fatal("revoked Tela task", status)
	}
	body := strings.NewReader(data)
	if _, status, e := g.PutProjectMedia(ctx, auth().Principal(), snap.ProjectID, u.UploadID, body, int64(len(data))); e == nil || status != 403 || body.Len() != len(data) {
		t.Fatal("revoked upload consumed content", status, e)
	}
	if _, status, e := g.PublishedMedia(ctx, auth().Principal(), project.Access{ProjectID: snap.ProjectID, RevisionID: snap.RevisionID}, hit.ArtifactID); e == nil || status != 403 {
		t.Fatal("revoked descriptor", status, e)
	}
	if _, e := bind(d, string(raw)); e == nil {
		t.Fatal("revoked binding accepted")
	}
	b, _ := json.Marshal(query)
	if _, err = d.Tool(ctx, auth(), "artifact.lookup", b); err == nil {
		t.Fatal("revocation ignored")
	}
}

func TestDraftMediaGateway(t *testing.T) {
	ctx := t.Context()
	d, auth, _, owner := desktopRealArtifact(t)
	g := d.gateway
	p := auth().Principal()
	draft, revision := desktopArtifactID(), desktopArtifactID()
	var denied atomic.Bool
	var member atomic.Pointer[project.ContentRef]
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", p.RequestID)
		var in struct {
			Action   string              `json:"action"`
			Draft    string              `json:"world_draft_id"`
			Revision string              `json:"world_draft_revision_id"`
			Ref      *project.ContentRef `json:"content_ref"`
		}
		if r.URL.Path != "/internal/v1/world/authorize_draft_media" || r.Header.Get("X-User-Id") != owner.SubjectID || r.Header.Get("X-Organization-Id") != owner.OrganizationID || r.Header.Get("X-Request-Id") != p.RequestID || json.NewDecoder(r.Body).Decode(&in) != nil {
			t.Error("bad request")
			w.WriteHeader(400)
			return
		}
		if denied.Load() || in.Draft != draft || in.Action == "read" && (member.Load() == nil || in.Ref == nil || *in.Ref != *member.Load() || in.Revision != revision) {
			w.WriteHeader(403)
			json.NewEncoder(w).Encode(map[string]string{"code": "PERMISSION_DENIED", "message": "denied", "request_id": p.RequestID})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"allowed": true, "world_draft_id": draft, "action": in.Action})
	}))
	defer peer.Close()
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_URL", peer.URL)
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	g.httpClient = peer.Client()
	g.services["world"] = ServiceRegistration{Domain: "world", Endpoint: peer.URL + "/mcp", Tools: []ToolDefinition{{Name: "world.draft"}}}
	reg := g.services["artifact"]
	reg.Tools = append(reg.Tools, ToolDefinition{Name: "artifact.lookup"})
	g.services["artifact"] = reg
	type obj = map[string]any
	call := func(name string, args obj) mediaReceipt {
		t.Helper()
		result, status, err := g.CallVerified(ctx, name, args, p, "")
		raw, _ := json.Marshal(result)
		var envelope struct {
			Receipt mediaReceipt `json:"structuredContent"`
		}
		if err != nil || status != 200 || json.Unmarshal(raw, &envelope) != nil || envelope.Receipt.Status == "" {
			t.Fatal(status, err, string(raw))
		}
		return envelope.Receipt
	}
	data := "draft fixture"
	h := sha256.Sum256([]byte(data))
	sha := hex.EncodeToString(h[:])
	write := obj{"mode": "prepare_media", "world_draft_id": draft, "write_id": desktopArtifactID(), "sha256": sha, "size": len(data), "mime": "image/png"}
	u := call("artifact.write", write)
	if u.Status != "prepared" {
		t.Fatal(u)
	}
	body := strings.NewReader(data)
	// A handle for this draft must fail in both a different draft and a
	// writable project even though the same principal owns the upload.
	other := desktopSnapshotFixture()
	projectPeer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", p.RequestID)
		json.NewEncoder(w).Encode(other)
	}))
	defer projectPeer.Close()
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", projectPeer.URL)
	g.services["project"] = ServiceRegistration{Domain: "project", Endpoint: projectPeer.URL + "/mcp", Tools: []ToolDefinition{{Name: "project.open"}}}
	for _, put := range []func(context.Context, project.Principal, string, string, io.Reader, int64) (*http.Response, int, error){g.PutDraftMedia, g.PutProjectMedia} {
		resp, status, err := put(ctx, p, other.ProjectID, u.UploadID, body, int64(len(data)))
		if resp != nil {
			resp.Body.Close()
		}
		if err == nil || status != 403 || body.Len() != len(data) {
			t.Fatalf("wrong scope status=%d consumed=%d", status, len(data)-body.Len())
		}
	}
	denied.Store(true)
	if _, status, err := g.PutDraftMedia(ctx, p, draft, u.UploadID, body, int64(len(data))); status != 403 || err == nil || body.Len() != len(data) {
		t.Fatal("denied", status, err)
	}
	if res, status, _ := g.Transfer(ctx, p, "PUT", u.ContentPath, "", strings.NewReader(data), int64(len(data))); status != 403 {
		if res != nil {
			res.Body.Close()
		}
		t.Fatal("unscoped upload replay", status)
	}
	if _, status, err := g.PutClientUpload(ctx, p, u.ContentPath, body, int64(len(data)), func() error { return nil }); status != 403 || err == nil || body.Len() != len(data) {
		t.Fatal("revoked draft PUT", status, err)
	}
	denied.Store(false)
	checks := 0
	recheck := func() error {
		checks++
		if checks == 2 {
			return project.ErrForbidden
		}
		return nil
	}
	receipt, status, err := g.PutClientUpload(ctx, p, u.ContentPath, body, int64(len(data)), recheck)
	if err != project.ErrForbidden || status != 403 || receipt != nil || checks != 2 {
		t.Fatal("draft session changed after PUT", status, err)
	}
	if v := call("artifact.write", write); v.Status != "ready" || v.UploadID != u.UploadID {
		t.Fatal(v)
	}
	hit := call("artifact.write", obj{"mode": "commit_media", "world_draft_id": draft, "upload_id": u.UploadID})
	if hit.Status != "hit" || call("artifact.write", write) != hit || call("artifact.lookup", obj{"world_draft_id": draft, "artifact_id": hit.ArtifactID}) != hit {
		t.Fatal(hit)
	}
	v, status, err := g.DraftImportVersion(ctx, p, draft, hit.ArtifactID)
	if status != 200 || err != nil {
		t.Fatal(status, err)
	}
	a := project.Access{WorldDraftID: draft, WorldDraftRevisionID: revision}
	if _, status, _ := g.PublishedMedia(ctx, p, a, hit.ArtifactID); status != 403 {
		t.Fatal("unlisted media", status)
	}
	if res, status, _ := g.Transfer(ctx, p, "GET", "/v2/artifacts/"+v.VersionID+"/content", "store_id="+v.StoreID+"&artifact_id="+v.ArtifactID, nil, 0); status != 403 {
		if res != nil {
			res.Body.Close()
		}
		t.Fatal("unscoped download", status)
	}
	member.Store(&v.ContentRef)
	read := obj{"world_draft_id": draft, "world_draft_revision_id": revision, "mode": "download", "artifact_id": hit.ArtifactID}
	download := call("artifact.read", read)
	path, query, _ := strings.Cut(download.ContentPath, "?")
	checked := false
	resp, status, err := g.OpenClientDownload(ctx, p, path, query, 1<<20, func() error { checked = true; return nil })
	if err != nil || status != 200 {
		t.Fatal("download", status, err)
	}
	content, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil || string(content) != data || !checked {
		t.Fatal("download verification", readErr, checked)
	}
	legacyArgs := obj{"mode": "prepare", "write_id": desktopArtifactID(), "mime": "application/json", "source": obj{"kind": "user_import", "world_draft_id": draft}, "size": len(data), "sha256": sha}
	result, code, e := g.CallVerified(ctx, "artifact.write", legacyArgs, p, "")
	raw, _ := json.Marshal(result)
	var legacy struct {
		Content struct {
			Upload DesktopUpload `json:"upload"`
		} `json:"structuredContent"`
	}
	if e != nil || code != 200 || json.Unmarshal(raw, &legacy) != nil || !legacy.Content.Upload.valid() {
		t.Fatal("legacy", code, e, string(raw))
	}
	old := legacy.Content.Upload
	resp, status, err = g.PutDraftMedia(ctx, p, draft, old.UploadID, strings.NewReader(data), int64(len(data)))
	if resp != nil {
		resp.Body.Close()
	}
	if status != 200 || err != nil {
		t.Fatal("legacy put", status, err)
	}
	if ver, code, e := g.CommitDraftUpload(ctx, p, draft, old.UploadID); e != nil || code != 200 || ver.VersionID != old.VersionID {
		t.Fatal("legacy commit", code, e)
	}
	denied.Store(true)
	if _, status, _ := g.Transfer(ctx, p, "GET", path, query, nil, 0); status != 403 {
		t.Fatal("revoked download", status)
	}
	if _, status, _ := g.CallVerified(ctx, "artifact.write", write, p, ""); status != 403 {
		t.Fatal("revoked retry", status)
	}
}

func TestMediaDesktopDraftProjection(t *testing.T) {
	var tool ToolDefinition
	if err := json.Unmarshal([]byte(`{"name":"artifact.read","description":"Read","inputSchema":{"type":"object","additionalProperties":false,"properties":{"project_id":{},"world_draft_id":{},"world_draft_revision_id":{}},"oneOf":[{"required":["project_id"]},{"required":["world_draft_id","world_draft_revision_id"]}]}}`), &tool); err != nil {
		t.Fatal(err)
	}
	reg := ServiceRegistration{Domain: "artifact", Version: "0.3.0", Tools: []ToolDefinition{tool}}
	clone, pin, err := desktopNamedDefinitions(reg, "artifact", []string{"artifact.read"})
	if err != nil {
		t.Fatal(err)
	}
	limitDesktopDraftMedia(&clone[0])
	raw, _ := json.Marshal(clone[0].InputSchema)
	_, after, err := desktopNamedDefinitions(reg, "artifact", []string{"artifact.read"})
	if err != nil || pin != after || strings.Contains(string(raw), "world_draft") || !strings.Contains(string(raw), "project_id") {
		t.Fatal(string(raw), err)
	}
}
