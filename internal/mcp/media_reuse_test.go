package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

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
			json.NewEncoder(w).Encode(snap)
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
	resp, code, err := g.PutProjectMedia(ctx, auth().Principal(), snap.ProjectID, web.UploadID, strings.NewReader(webData), int64(len(webData)))
	if resp != nil {
		resp.Body.Close()
	}
	if err != nil || code != 200 {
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
	denied.Store(true)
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
