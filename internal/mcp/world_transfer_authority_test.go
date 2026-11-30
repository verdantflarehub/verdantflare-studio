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
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestWorldTransferClientBoundary(t *testing.T) {
	p, pi := projectTransferFixture()
	r := WorldTransferRequest{"read", WorldTransferTarget{Kind: "world_asset", AssetID: pi.Target.ProjectID, AssetVersionID: pi.Target.RevisionID}, *pi.ContentRef}
	var g *Gateway
	if _, e := g.AuthorizeWorldTransfer(t.Context(), project.Principal{}, r); !errors.Is(e, project.ErrForbidden) {
		t.Fatal("missing real identity accepted", e)
	}
	for _, mutate := range []func(*WorldTransferRequest){
		func(v *WorldTransferRequest) { v.Action = "write" },
		func(v *WorldTransferRequest) { v.Target.Kind = "project" },
		func(v *WorldTransferRequest) { v.Target.DraftID = p.RequestID },
		func(v *WorldTransferRequest) { v.Target.AssetVersionID = "" },
		func(v *WorldTransferRequest) { v.ContentRef.VersionID = "" },
	} {
		bad := r
		mutate(&bad)
		if _, e := g.AuthorizeWorldTransfer(t.Context(), p, bad); !errors.Is(e, project.ErrInvalid) {
			t.Fatal("invalid input reached configuration", e)
		}
	}
	if _, e := g.AuthorizeWorldTransfer(t.Context(), p, r); !errors.Is(e, project.ErrDependency) {
		t.Fatal("missing consumer authorized a read", e)
	}
	for _, access := range []project.Access{
		{AssetID: pi.Target.ProjectID},
		{WorldDraftID: pi.Target.ProjectID},
		{AssetID: pi.Target.ProjectID, AssetVersionID: pi.Target.RevisionID, ProjectID: pi.Target.ProjectID},
		{AssetID: pi.Target.ProjectID, AssetVersionID: pi.Target.RevisionID, WorldDraftID: pi.Target.ProjectID},
		{WorldDraftID: pi.Target.ProjectID, WorldDraftRevisionID: pi.Target.RevisionID, RevisionID: pi.Target.RevisionID},
	} {
		if _, e := worldTransferAccess(access, *pi.ContentRef); !errors.Is(e, project.ErrInvalid) {
			t.Fatal("mixed or incomplete access accepted", e)
		}
	}
	for _, a := range []project.Access{{AssetID: pi.Target.ProjectID, AssetVersionID: pi.Target.RevisionID}, {WorldDraftID: pi.Target.ProjectID, WorldDraftRevisionID: pi.Target.RevisionID}} {
		if _, e := worldTransferAccess(a, *pi.ContentRef); e != nil {
			t.Fatal(e)
		}
		q := desktopArtifactQuery(*pi.ContentRef, a)
		if q.Get("project_id") != "" || q.Get("asset_id") != a.AssetID || q.Get("world_draft_revision_id") != a.WorldDraftRevisionID {
			t.Fatal("world download scope changed")
		}
	}
}

// This TLS peer is a declared protocol fixture, not a real World deployment.
func TestWorldTransferClientTLSClosedRepliesAndRevocation(t *testing.T) {
	p, pi := projectTransferFixture()
	input := WorldTransferRequest{"read", WorldTransferTarget{Kind: "world_asset", AssetID: pi.Target.ProjectID, AssetVersionID: pi.Target.RevisionID}, *pi.ContentRef}
	var mu sync.Mutex
	fault, calls := "", 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if r.Method != "POST" || r.URL.Path != "/internal/v1/world/authorize_transfer" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("w", 32) || r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID || r.Header.Get("X-Request-Id") != p.RequestID || r.Header.Get("Cookie") != "" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("unbound World request")
		}
		var req WorldTransferRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req != input {
			t.Error("request scope changed")
		}
		w.Header().Set("Content-Type", "application/json")
		out := map[string]any{"allowed": true, "action": req.Action, "target": req.Target, "content_ref": req.ContentRef, "authorization_revision": strings.Repeat("a", 64)}
		switch fault {
		case "allowed":
			out["allowed"] = false
		case "target":
			out["target"] = WorldTransferTarget{Kind: "world_asset", AssetID: p.RequestID, AssetVersionID: p.RequestID}
		case "ref":
			out["content_ref"] = pi.Target
		case "null":
			out["content_ref"] = nil
		case "extra":
			out["source"] = "trusted"
		case "tag":
			out["authorization_revision"] = strings.Repeat("A", 64)
		case "mixed":
			out["target"] = WorldTransferTarget{Kind: "world_asset", AssetID: req.Target.AssetID, AssetVersionID: req.Target.AssetVersionID, DraftID: p.RequestID}
		case "oversize":
			out["authorization_revision"] = strings.Repeat("a", 17<<10)
		case "encoding":
			w.Header().Set("Content-Encoding", "gzip")
		case "duplicate-type":
			w.Header().Add("Content-Type", "application/json")
		case "duplicate-key":
			_, _ = w.Write([]byte(`{"allowed":true,"allowed":true}`))
			return
		case "redirect":
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(307)
			_, _ = w.Write([]byte(`{"code":"redirect"}`))
			return
		case "deny":
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"code":"forbidden"}`))
			return
		case "wrong-error":
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"code":"invalid_argument"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_WORLD_SERVICE_URL", server.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	g := NewGatewayWithClient(nil)
	g.httpClient.Transport = server.Client().Transport
	for _, kind := range []string{"world_asset", "world_draft"} {
		mu.Lock()
		if kind == "world_draft" {
			input.Target = WorldTransferTarget{Kind: kind, DraftID: pi.Target.ProjectID, DraftRevisionID: pi.Target.RevisionID}
		}
		fault = ""
		mu.Unlock()
		if _, e := g.AuthorizeWorldTransfer(t.Context(), p, input); e != nil {
			t.Fatal(e)
		}
		for _, f := range []string{"allowed", "target", "ref", "null", "extra", "tag", "mixed", "oversize", "encoding", "duplicate-type", "duplicate-key", "redirect", "wrong-error"} {
			mu.Lock()
			fault = f
			before := calls
			mu.Unlock()
			if _, e := g.AuthorizeWorldTransfer(t.Context(), p, input); !errors.Is(e, project.ErrDependency) {
				t.Fatal("invalid reply accepted", f, e)
			}
			mu.Lock()
			after := calls
			mu.Unlock()
			if after != before+1 {
				t.Fatal("request retried or redirected")
			}
		}
		mu.Lock()
		fault = "deny"
		mu.Unlock()
		if _, e := g.AuthorizeWorldTransfer(t.Context(), p, input); !errors.Is(e, project.ErrForbidden) {
			t.Fatal("revocation used prior success", e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := g.AuthorizeWorldTransfer(ctx, p, input); !errors.Is(e, project.ErrDependency) {
		t.Fatal("canceled request authorized", e)
	}
}

func TestDesktopArtifactWorldReadRealArtifactAndWorldProtocol(t *testing.T) {
	ctx := t.Context()
	requestID := desktopArtifactID()
	d, auth, _, identity := desktopRealArtifact(t, func() string { return requestID })
	text := "World fixed content readback"
	sum := sha256.Sum256([]byte(text))
	i := desktopconnection.UploadIntent{ProjectID: desktopArtifactID(), RevisionID: desktopArtifactID(), WriteID: desktopArtifactID(), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(text))}
	u, e := d.PrepareNew(ctx, auth(), i, "user_import", "text/plain")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = d.Put(ctx, auth(), u.UploadID, strings.NewReader(text), i.Size); e != nil {
		t.Fatal(e)
	}
	v, e := d.Commit(ctx, auth(), u.UploadID)
	if e != nil {
		t.Fatal(e)
	}
	var mu sync.Mutex
	denied, calls := false, 0
	var expected WorldTransferRequest
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		var input WorldTransferRequest
		if r.URL.Path != "/internal/v1/world/authorize_transfer" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("w", 32) || r.Header.Get("X-User-Id") != identity.SubjectID || r.Header.Get("X-Organization-Id") != identity.OrganizationID || json.NewDecoder(r.Body).Decode(&input) != nil || input != expected {
			t.Error("unbound read")
		}
		w.Header().Set("Content-Type", "application/json")
		if denied {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"code":"forbidden"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"allowed": true, "action": input.Action, "target": input.Target, "content_ref": input.ContentRef, "authorization_revision": strings.Repeat("a", 64)})
	}))
	defer peer.Close()
	t.Setenv("STUDIO_WORLD_SERVICE_URL", peer.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	origin, _ := d.gateway.BusinessEndpoint("artifact")
	target, _ := url.Parse(origin)
	counter := &desktopArtifactRequestCounter{next: peer.Client().Transport, host: target.Host}
	d.gateway.httpClient = &http.Client{Transport: counter}
	for _, access := range []project.Access{{AssetID: desktopArtifactID(), AssetVersionID: desktopArtifactID()}, {WorldDraftID: desktopArtifactID(), WorldDraftRevisionID: desktopArtifactID()}} {
		request, e := worldTransferAccess(access, v.ContentRef)
		if e != nil {
			t.Fatal(e)
		}
		mu.Lock()
		expected, denied = request, false
		mu.Unlock()
		for _, mode := range []string{"metadata", "text", "download"} {
			requestID = desktopArtifactID()
			args, _ := json.Marshal(map[string]any{"mode": mode, "content_ref": v.ContentRef, "access": access})
			value, e := d.Tool(ctx, auth(), "artifact.read", args)
			if e != nil {
				t.Fatal(mode, e)
			}
			out := value.(map[string]any)
			if mode == "text" && out["text"] != text {
				t.Fatal("wrong bytes")
			}
			if mode == "download" {
				u, e := url.Parse(out["content_path"].(string))
				if e != nil || u.Host != "" || u.Query().Get("asset_id") != access.AssetID || u.Query().Get("world_draft_id") != access.WorldDraftID || u.Query().Get("project_id") != "" {
					t.Fatal("download scope lost")
				}
			}
		}
		requestID = desktopArtifactID()
		download, e := d.OpenDownload(ctx, func(context.Context) (*desktopconnection.CredentialAuthorization, error) { return auth(), nil }, v.ContentRef, access)
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(download.Body)
		download.Body.Close()
		if e != nil || string(b) != text {
			t.Fatal("binary world readback", e)
		}
		requestID = desktopArtifactID()
		download, e = d.OpenDownload(ctx, func(context.Context) (*desktopconnection.CredentialAuthorization, error) { return auth(), nil }, v.ContentRef, access)
		if e != nil {
			t.Fatal(e)
		}
		mu.Lock()
		denied = true
		mu.Unlock()
		b, e = io.ReadAll(download.Body)
		download.Body.Close()
		if !errors.Is(e, project.ErrForbidden) || len(b) != 0 {
			t.Fatal("revoked World download released final bytes", e)
		}
		mu.Lock()
		denied = true
		beforeCalls := calls
		mu.Unlock()
		before := counter.count()
		if _, e := d.Metadata(ctx, auth(), v.ContentRef, access); !errors.Is(e, project.ErrForbidden) {
			t.Fatal("revoked access read metadata", e)
		}
		if counter.count() != before {
			t.Fatal("revoked World read reached Artifact")
		}
		mu.Lock()
		afterCalls := calls
		mu.Unlock()
		if afterCalls != beforeCalls+1 {
			t.Fatal("revocation did not query World")
		}
		mixed := access
		mixed.ProjectID = i.ProjectID
		if _, e := d.Metadata(ctx, auth(), v.ContentRef, mixed); !errors.Is(e, project.ErrInvalid) {
			t.Fatal("mixed access reached storage", e)
		}
		if counter.count() != before {
			t.Fatal("malformed access reached Artifact")
		}
	}
}
