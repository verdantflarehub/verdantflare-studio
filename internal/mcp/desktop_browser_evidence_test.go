package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
)

type desktopEvidenceBrowser struct {
	mu    sync.Mutex
	p     desktopconnection.BrowserEvidenceIdentity
	calls int
}

func (b *desktopEvidenceBrowser) ResolveBrowser(ctx context.Context, secret string) (desktopconnection.BrowserIdentity, error) {
	p, e := b.ResolveEvidenceBrowser(ctx, secret)
	return p.BrowserIdentity, e
}
func (b *desktopEvidenceBrowser) ResolveEvidenceBrowser(_ context.Context, secret string) (desktopconnection.BrowserEvidenceIdentity, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	if secret != "evidence-browser-fixture" {
		return desktopconnection.BrowserEvidenceIdentity{}, desktopconnection.ErrUnauthorized
	}
	return b.p, nil
}

type desktopEvidenceAuthority struct{}

func (desktopEvidenceAuthority) Snapshot(context.Context, string, desktopconnection.BrowserIdentity, desktopconnection.Connection) (desktopconnection.VerificationSnapshot, error) {
	return desktopconnection.VerificationSnapshot{IdentitySHA256: strings.Repeat("a", 64), CapabilitiesSHA256: strings.Repeat("b", 64)}, nil
}
func desktopEvidenceRegistry(t *testing.T) (*desktopconnection.UploadRegistry, func() *desktopconnection.CredentialAuthorization, *desktopArtifactAuthority, *desktopEvidenceBrowser, desktopconnection.Connection) {
	t.Helper()
	ctx := t.Context()
	db := testdb.New(t)
	if e := migrations.Apply(ctx, db); e != nil {
		t.Fatal(e)
	}
	p := desktopconnection.BrowserEvidenceIdentity{BrowserIdentity: desktopconnection.BrowserIdentity{StationID: desktopArtifactID(), OrganizationID: desktopArtifactID(), SubjectID: desktopArtifactID(), Kind: "business_browser"}, SessionID: desktopArtifactID(), MappingID: desktopArtifactID(), MappingEpoch: 1, ExpiresAt: time.Now().Add(time.Hour).UTC()}
	b := &desktopEvidenceBrowser{p: p}
	s, e := desktopconnection.New(db, p.StationID, "https://studio.example.invalid", "dev", b, desktopArtifactIntent{})
	if e != nil {
		t.Fatal(e)
	}
	c, e := s.Create(ctx, "evidence-browser-fixture", desktopArtifactID(), desktopconnection.CreateRequest{IntentID: desktopArtifactID(), DeviceID: "device-fixture", HostProductID: "workbuddy", ScopeID: "workbuddy-b01-v1", EnvironmentRef: "dev", ReleaseID: "release-1", ManifestSHA256: strings.Repeat("a", 64), Label: "Desktop"})
	if e != nil {
		t.Fatal(e)
	}
	core := desktopArtifactCore{map[string]any{"credential_id": desktopArtifactID(), "kind": "business_mcp", "station_id": c.StationID, "organization_id": c.OrganizationID, "subject_id": c.OwnerUserID, "connection_id": c.ConnectionID, "device_id": c.DeviceID, "host_product_id": c.HostProductID, "resource": "https://studio.example.invalid/mcp/desktop/" + c.ConnectionID, "scope_id": c.ScopeID, "connection_revision": c.Revision, "authorization_epoch": c.AuthorizationEpoch, "mapping_id": p.MappingID, "mapping_epoch": p.MappingEpoch, "expires_at": time.Now().Add(time.Hour).UTC()}}
	consumer, e := desktopconnection.NewCredentialConsumer(s, core)
	if e != nil {
		t.Fatal(e)
	}
	auth := func() *desktopconnection.CredentialAuthorization {
		t.Helper()
		a, e := consumer.Resolve(ctx, "credential-fixture", c.ConnectionID, desktopArtifactID())
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	authority := &desktopArtifactAuthority{}
	r, e := desktopconnection.NewUploadRegistry(consumer, authority)
	if e != nil {
		t.Fatal(e)
	}
	return r, auth, authority, b, c
}

func evidenceMaterial(t *testing.T, c desktopconnection.Connection, v desktopconnection.Verification, r desktopconnection.ObservationRequest) []byte {
	t.Helper()
	data, e := json.Marshal(expectedLocalEvidence(c, v, r))
	if e != nil {
		t.Fatal(e)
	}
	return data
}
func evidenceDigest(data []byte) string { s := sha256.Sum256(data); return hex.EncodeToString(s[:]) }

func TestDesktopLocalEvidenceClosedMaterialBoundary(t *testing.T) {
	c := desktopconnection.Connection{ConnectionID: desktopArtifactID(), StationID: desktopArtifactID(), OrganizationID: desktopArtifactID(), OwnerUserID: desktopArtifactID(), DeviceID: "device-1", HostProductID: "workbuddy", ScopeID: "workbuddy-b01-v1", EnvironmentRef: "dev", ReleaseID: "release-1", ManifestSHA256: strings.Repeat("a", 64), Revision: 1, AuthorizationEpoch: 1}
	p := desktopconnection.BrowserIdentity{StationID: c.StationID, OrganizationID: c.OrganizationID, SubjectID: c.OwnerUserID, Kind: "business_browser"}
	v := desktopconnection.Verification{VerificationID: desktopArtifactID(), ConnectionID: c.ConnectionID, ConnectionRevision: 1, AuthorizationEpoch: 1, ConfigSHA256: strings.Repeat("b", 64), Status: "pending", ExpiresAt: time.Now().Add(time.Minute)}
	r := desktopconnection.ObservationRequest{ObservationID: desktopArtifactID(), Kind: "installed", EvidenceSHA256: strings.Repeat("c", 64)}
	if !localEvidenceContext(p, c, v, r) {
		t.Fatal("valid context refused")
	}
	bad := v
	bad.ConnectionRevision++
	if localEvidenceContext(p, c, bad, r) {
		t.Fatal("stale verification accepted")
	}
	if _, e := NewDesktopLocalEvidence(nil); !errors.Is(e, project.ErrInvalid) {
		t.Fatal(e)
	}
	if b, e := (*DesktopArtifact)(nil).ReadBrowserEvidence(t.Context(), project.ContentRef{}, "", nil); e == nil || b != nil {
		t.Fatal("nil reader accepted")
	}
}

func TestDesktopLocalEvidenceRealArtifactAndVerificationStore(t *testing.T) {
	ctx := t.Context()
	registry, auth, authority, browser, c := desktopEvidenceRegistry(t)
	d, _, _, _ := desktopRealArtifactUsingRegistry(t, registry, auth, authority, browser.p.BrowserIdentity)
	reader, e := NewDesktopLocalEvidence(d)
	if e != nil {
		t.Fatal(e)
	}
	verifications, e := desktopconnection.NewVerificationStore(registry.ConnectionStore(), desktopEvidenceAuthority{}, reader)
	if e != nil {
		t.Fatal(e)
	}
	v, e := verifications.Start(ctx, "evidence-browser-fixture", desktopArtifactID(), c.ConnectionID, 1, strings.Repeat("d", 64))
	if e != nil {
		t.Fatal(e)
	}
	r := desktopconnection.ObservationRequest{ObservationID: desktopArtifactID(), Kind: "connected"}
	data := evidenceMaterial(t, c, v, r)
	i := desktopconnection.UploadIntent{ProjectID: desktopArtifactID(), RevisionID: desktopArtifactID(), WriteID: desktopArtifactID(), SHA256: evidenceDigest(data), Size: int64(len(data))}
	u, e := d.PrepareNew(ctx, auth(), i, "user_import", "application/json")
	if e != nil {
		t.Fatal("real prepare", e)
	}
	if _, e = d.Put(ctx, auth(), u.UploadID, bytes.NewReader(data), i.Size); e != nil {
		t.Fatal("real put", e)
	}
	version, e := d.Commit(ctx, auth(), u.UploadID)
	if e != nil {
		t.Fatal("real commit", e)
	}
	r.EvidenceRef = desktopconnection.EvidenceRef{StoreID: version.StoreID, ArtifactID: version.ArtifactID, VersionID: version.VersionID}
	r.EvidenceSHA256 = i.SHA256
	o, batch, e := verifications.AddLocalEvidence(ctx, "evidence-browser-fixture", c.ConnectionID, v.VerificationID, r)
	if e != nil || o.Source != "local_reported" || o.AdapterVersion != "vf-local-evidence-v1" || batch.Status != "collecting" {
		t.Fatal("real evidence was rejected or promoted", e)
	}
	if again, _, e := verifications.AddLocalEvidence(ctx, "evidence-browser-fixture", c.ConnectionID, v.VerificationID, r); e != nil || again.ObservationID != o.ObservationID {
		t.Fatal("same evidence not idempotent", e)
	}
	bad := r
	bad.ObservationID = desktopArtifactID()
	if _, _, e = verifications.AddLocalEvidence(ctx, "evidence-browser-fixture", c.ConnectionID, v.VerificationID, bad); !errors.Is(e, desktopconnection.ErrForbidden) {
		t.Fatal("material attached to a different observation", e)
	}
	authority.mu.Lock()
	authority.denied = true
	authority.mu.Unlock()
	if _, e = reader.ReadLocal(ctx, "evidence-browser-fixture", browser.p.BrowserIdentity, c, v, r); !errors.Is(e, desktopconnection.ErrForbidden) {
		t.Fatal("real read cached Project permission", e)
	}
}

// Actual persistent registration and HTTPS transport; browser/Core/Project and
// Artifact reply bytes are explicit fixtures here. Real storage is above.
func TestDesktopLocalEvidenceTLSIntegrityAndClosedSchema(t *testing.T) {
	ctx := t.Context()
	registry, auth, authority, browser, c := desktopEvidenceRegistry(t)
	v := desktopconnection.Verification{VerificationID: desktopArtifactID(), ConnectionID: c.ConnectionID, ConnectionRevision: c.Revision, AuthorizationEpoch: c.AuthorizationEpoch, ConfigSHA256: strings.Repeat("d", 64), Status: "pending", ExpiresAt: time.Now().Add(time.Minute)}
	var version project.ContentVersion
	var data []byte
	mode := ""
	metadataCalls, contentCalls := 0, 0
	var cancelRead context.CancelFunc
	var peerMu sync.Mutex
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peerMu.Lock()
		defer peerMu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("r", 32) || r.Header.Get("X-User-Id") != c.OwnerUserID || r.Header.Get("X-Organization-Id") != c.OrganizationID || !project.ValidID(r.Header.Get("X-Request-Id")) || r.Header.Get("Cookie") != "" {
			t.Error("verified identity lost")
		}
		if strings.HasSuffix(r.URL.Path, "/content") {
			contentCalls++
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("ETag", `"sha256-`+version.SHA256+`"`)
			switch mode {
			case "etag":
				w.Header().Set("ETag", `"wrong"`)
			case "duplicate-etag":
				w.Header().Add("ETag", w.Header().Get("ETag"))
			case "mime":
				w.Header().Set("Content-Type", "text/plain")
			case "compressed":
				w.Header().Set("Content-Encoding", "gzip")
			case "identity-change":
				browser.mu.Lock()
				browser.p.UserRevocationVersion++
				browser.mu.Unlock()
			case "project-revoked":
				authority.mu.Lock()
				authority.denied = true
				authority.mu.Unlock()
			case "cancel":
				cancelRead()
			case "redirect":
				w.Header().Set("Location", "/must-not-follow")
				w.WriteHeader(302)
				return
			}
			body := data
			if mode == "digest" {
				body = bytes.Repeat([]byte("x"), len(data))
			}
			w.Write(body)
			return
		}
		metadataCalls++
		if r.URL.Path != "/v2/artifacts/"+version.VersionID {
			t.Error("arbitrary path or redirect followed")
		}
		out := version
		if mode == "metadata-owner" {
			out.CreatedBy = desktopArtifactID()
		}
		if mode == "metadata-size" {
			out.Size = localEvidenceLimit + 1
		}
		if mode == "metadata-mime" {
			out.MIME = "text/plain"
		}
		if mode == "metadata-identity-change" {
			browser.mu.Lock()
			browser.p.UserRevocationVersion++
			browser.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_ARTIFACT_URL", server.URL)
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", strings.Repeat("r", 32))
	g := NewGatewayWithClient(nil)
	g.httpClient = server.Client()
	g.services["artifact"] = ServiceRegistration{Domain: "artifact", Endpoint: server.URL + "/mcp", Tools: []ToolDefinition{{Name: "artifact.read"}}}
	d, e := NewDesktopArtifact(g, registry, desktopArtifactID())
	if e != nil {
		t.Fatal(e)
	}
	reader, e := NewDesktopLocalEvidence(d)
	if e != nil {
		t.Fatal(e)
	}
	request := desktopconnection.ObservationRequest{ObservationID: desktopArtifactID(), Kind: "installed"}
	run := func(t *testing.T, raw []byte, expected bool) {
		t.Helper()
		peerMu.Lock()
		data = raw
		peerMu.Unlock()
		r := request
		ref := project.ContentRef{StoreID: d.storeID, ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}
		i := desktopconnection.UploadIntent{ProjectID: desktopArtifactID(), RevisionID: desktopArtifactID(), WriteID: desktopArtifactID(), SHA256: evidenceDigest(raw), Size: int64(len(raw))}
		i.RequestSHA256 = artifactWriteSHA(i, "user_import", "application/json", "")
		u, e := registry.Begin(ctx, auth(), i)
		if e != nil {
			t.Fatal(e)
		}
		u, e = registry.BindPrepared(ctx, auth(), u.RegistrationID, u.Revision, desktopArtifactID(), ref)
		if e != nil {
			t.Fatal(e)
		}
		u, e = registry.StartUploading(ctx, auth(), u.RegistrationID, u.Revision)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = registry.Complete(ctx, auth(), u.RegistrationID, u.Revision); e != nil {
			t.Fatal(e)
		}
		peerMu.Lock()
		version = project.ContentVersion{SchemaVersion: 2, ContentRef: ref, OrganizationID: c.OrganizationID, CreatedBy: c.OwnerUserID, SHA256: i.SHA256, Size: i.Size, MIME: "application/json", VersionNo: 1, CreatedAt: time.Now().UTC(), Source: project.Source{Kind: "user_import", ProjectID: i.ProjectID}}
		peerMu.Unlock()
		r.EvidenceRef = desktopconnection.EvidenceRef{StoreID: ref.StoreID, ArtifactID: ref.ArtifactID, VersionID: ref.VersionID}
		r.EvidenceSHA256 = i.SHA256
		readCtx, stop := context.WithCancel(ctx)
		peerMu.Lock()
		cancelRead = stop
		peerMu.Unlock()
		confirmation, e := reader.ReadLocal(readCtx, "evidence-browser-fixture", browser.p.BrowserIdentity, c, v, r)
		stop()
		if expected {
			if e != nil || confirmation.AdapterVersion != "vf-local-evidence-v1" {
				t.Fatal("valid evidence rejected", e)
			}
		} else if e == nil {
			t.Fatal("bad evidence accepted")
		}
	}
	r := request
	good := evidenceMaterial(t, c, v, r)
	run(t, good, true)
	for _, mutation := range []string{"etag", "duplicate-etag", "mime", "compressed", "digest", "redirect", "metadata-owner", "metadata-size", "metadata-mime", "metadata-identity-change", "identity-change", "project-revoked", "cancel"} {
		t.Run(mutation, func(t *testing.T) {
			peerMu.Lock()
			mode = mutation
			peerMu.Unlock()
			run(t, good, false)
			peerMu.Lock()
			mode = ""
			peerMu.Unlock()
			authority.mu.Lock()
			authority.denied = false
			authority.mu.Unlock()
		})
	}
	var original map[string]json.RawMessage
	json.Unmarshal(good, &original)
	for _, field := range []string{"schema_version", "observation_id", "kind", "connection_id", "verification_id", "connection_revision", "authorization_epoch", "device_id", "host_product_id", "scope_id", "environment_ref", "release_id", "manifest_sha256", "config_sha256"} {
		t.Run("mismatch-"+field, func(t *testing.T) {
			fields := map[string]json.RawMessage{}
			for k, val := range original {
				fields[k] = val
			}
			fields[field] = json.RawMessage(`"different"`)
			switch field {
			case "schema_version", "connection_revision", "authorization_epoch":
				fields[field] = json.RawMessage(`2`)
			case "observation_id", "connection_id", "verification_id":
				fields[field] = json.RawMessage(fmt.Sprintf("%q", desktopArtifactID()))
			}
			raw, _ := json.Marshal(fields)
			run(t, raw, false)
		})
	}
	for name, raw := range map[string][]byte{
		"unknown":   append(append([]byte{}, good[:len(good)-1]...), []byte(`,"pass":true}`)...),
		"duplicate": append(append([]byte{}, good[:len(good)-1]...), []byte(`,"kind":"installed"}`)...),
		"case":      bytes.Replace(good, []byte(`"kind"`), []byte(`"Kind"`), 1),
		"null":      bytes.Replace(good, []byte(`"installed"`), []byte(`null`), 1),
	} {
		t.Run(name, func(t *testing.T) { run(t, raw, false) })
	}
	peerMu.Lock()
	before := metadataCalls + contentCalls
	peerMu.Unlock()
	bad := r
	bad.EvidenceRef = desktopconnection.EvidenceRef{StoreID: d.storeID, ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}
	bad.EvidenceSHA256 = strings.Repeat("a", 64)
	if _, e := reader.ReadLocal(ctx, "evidence-browser-fixture", browser.p.BrowserIdentity, c, v, bad); e == nil {
		t.Fatal("unknown ref accepted")
	}
	peerMu.Lock()
	after := metadataCalls + contentCalls
	peerMu.Unlock()
	if after != before {
		t.Fatal("unknown ref reached Artifact")
	}
	peerMu.Lock()
	before = metadataCalls + contentCalls
	peerMu.Unlock()
	run(t, bytes.Repeat([]byte(" "), int(localEvidenceLimit+1)), false)
	peerMu.Lock()
	after = metadataCalls + contentCalls
	peerMu.Unlock()
	if before != after {
		t.Fatal("oversized registration reached Artifact")
	}
}
