package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func imageTransferFixture() (project.Principal, ImageTransferRequest) {
	p, pi := projectTransferFixture()
	return p, ImageTransferRequest{"read", ImageTransferTarget{"image", pi.Target.ProjectID, "imgtask-1234567890abcdef", "art-1234567890abcdef"}, *pi.ContentRef}
}
func TestImageTransferClientBoundary(t *testing.T) {
	p, input := imageTransferFixture()
	var g *Gateway
	if _, e := g.AuthorizeImageTransfer(t.Context(), project.Principal{}, input); !errors.Is(e, project.ErrForbidden) {
		t.Fatal(e)
	}
	for _, mutate := range []func(*ImageTransferRequest){
		func(r *ImageTransferRequest) { r.Action = "write" }, func(r *ImageTransferRequest) { r.Target.Kind = "project" }, func(r *ImageTransferRequest) { r.Target.ProjectID = "" },
		func(r *ImageTransferRequest) { r.Target.TaskID = "imgtask-1234567890ABCDEF" }, func(r *ImageTransferRequest) { r.Target.VersionID = "art-1234567890abcde" },
		func(r *ImageTransferRequest) { r.ContentRef.VersionID = r.Target.VersionID }, func(r *ImageTransferRequest) { r.Target.VersionID = r.ContentRef.VersionID },
	} {
		bad := input
		mutate(&bad)
		if _, e := g.AuthorizeImageTransfer(t.Context(), p, bad); !errors.Is(e, project.ErrInvalid) {
			t.Fatal("invalid claim accepted", e)
		}
	}
	if _, e := g.AuthorizeImageTransfer(t.Context(), p, input); !errors.Is(e, project.ErrDependency) {
		t.Fatal("missing dependency accepted", e)
	}
	for _, endpoint := range []string{"https://image.example.invalid/mcp?", "https://image.example.invalid/mcp#", "https://image.example.invalid/other", "https://image.example.invalid/%6dcp", "https://user@image.example.invalid/mcp"} {
		gateway := &Gateway{services: map[string]ServiceRegistration{"image": {Endpoint: endpoint}}}
		if _, ok := gateway.imageTransferOrigin(); ok {
			t.Fatal("noncanonical registered origin accepted")
		}
	}
}

// 5090 only: the Image peer is an explicit protocol fixture, not live Image.
func TestImageTransferClientTLSClosedRepliesAndNoCache(t *testing.T) {
	p, input := imageTransferFixture()
	var calls atomic.Int64
	var fault atomic.Value
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/internal/v1/image/authorize_transfer" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("i", 32) || r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID || r.Header.Get("X-Request-Id") != p.RequestID || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Project-Id") != "" {
			t.Error("identity or transfer target changed")
		}
		var received ImageTransferRequest
		if json.NewDecoder(r.Body).Decode(&received) != nil || received != input {
			t.Error("fixed output binding changed")
		}
		w.Header().Set("Content-Type", "application/json")
		out := map[string]any{"allowed": true, "action": "read", "target": input.Target, "content_ref": input.ContentRef, "authorization_revision": strings.Repeat("a", 64)}
		switch fault.Load() {
		case "denied":
			w.WriteHeader(403)
			io.WriteString(w, `{"code":"forbidden"}`)
			return
		case "invalid":
			w.WriteHeader(400)
			io.WriteString(w, `{"code":"invalid_argument"}`)
			return
		case "dependency":
			w.WriteHeader(503)
			io.WriteString(w, `{"code":"dependency_unavailable"}`)
			return
		case "wrong-error":
			w.WriteHeader(403)
			io.WriteString(w, `{"code":"allowed"}`)
			return
		case "error-extra":
			w.WriteHeader(403)
			io.WriteString(w, `{"code":"forbidden","secret":"synthetic"}`)
			return
		case "redirect":
			w.Header().Set("Location", "/credential-sink")
			w.WriteHeader(307)
			return
		case "timeout":
			select {
			case <-r.Context().Done():
			case <-time.After(1500 * time.Millisecond):
			}
			return
		case "duplicate":
			io.WriteString(w, `{"allowed":true,"allowed":false}`)
			return
		case "trailing":
			io.WriteString(w, `{} {}`)
			return
		case "null":
			io.WriteString(w, `null`)
			return
		case "allowed":
			out["allowed"] = false
		case "action":
			out["action"] = "write"
		case "task":
			target := input.Target
			target.TaskID = "imgtask-ffffffffffffffff"
			out["target"] = target
		case "native-version":
			target := input.Target
			target.VersionID = "art-ffffffffffffffff"
			out["target"] = target
		case "ref":
			ref := input.ContentRef
			ref.VersionID = p.RequestID
			out["content_ref"] = ref
		case "revision":
			out["authorization_revision"] = strings.Repeat("A", 64)
		case "extra":
			out["source"] = "server_observed"
		case "oversize":
			out["authorization_revision"] = strings.Repeat("a", 17<<10)
		case "type":
			w.Header().Set("Content-Type", "text/plain")
		case "duplicate-type":
			w.Header().Add("Content-Type", "application/json")
		case "encoding":
			w.Header().Set("Content-Encoding", "gzip")
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer peer.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "legacy")
	t.Setenv("STUDIO_IMAGE_TOKEN", strings.Repeat("i", 32))
	g := &Gateway{httpClient: peer.Client(), services: map[string]ServiceRegistration{"image": {Endpoint: peer.URL + "/mcp"}}}
	for range 2 {
		revision, e := g.AuthorizeImageTransfer(t.Context(), p, input)
		if e != nil || revision != strings.Repeat("a", 64) {
			t.Fatal(e, revision)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("positive permission cached")
	}
	for _, mode := range []string{"denied", "invalid", "dependency", "wrong-error", "error-extra", "redirect", "timeout", "duplicate", "trailing", "null", "allowed", "action", "task", "native-version", "ref", "revision", "extra", "oversize", "type", "duplicate-type", "encoding"} {
		t.Run(mode, func(t *testing.T) {
			fault.Store(mode)
			before := calls.Load()
			revision, e := g.AuthorizeImageTransfer(t.Context(), p, input)
			if e == nil || revision != "" || calls.Load() != before+1 {
				t.Fatal("malformed reply authorized or request retried", mode, e, calls.Load()-before)
			}
			if mode == "denied" && !errors.Is(e, project.ErrForbidden) {
				t.Fatal("business denial changed", e)
			}
			if mode == "invalid" && !errors.Is(e, project.ErrInvalid) {
				t.Fatal("argument denial changed", e)
			}
		})
	}
	fault.Store("")
	before := calls.Load()
	t.Setenv("STUDIO_IMAGE_TOKEN", "short")
	if _, e := g.AuthorizeImageTransfer(t.Context(), p, input); e == nil || calls.Load() != before {
		t.Fatal("missing internal credential dispatched")
	}
}
func TestImageTransferClientTLSFreshOpaqueAndRevocation(t *testing.T) {
	for _, mode := range []string{"allowed", "forged", "foreign-consumer", "mapping", "revoked", "deleted", "schema", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			f := newDesktopImageFixture(t)
			_, input := imageTransferFixture()
			input.Target.ProjectID = desktopArtifactID()
			var calls atomic.Int64
			var g *Gateway
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d, gw := desktopImagePeer(t, f, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var received ImageTransferRequest
				json.NewDecoder(r.Body).Decode(&received)
				if r.URL.Path != "/internal/v1/image/authorize_transfer" || received != input || r.Header.Get("X-User-Id") != f.identity.SubjectID || r.Header.Get("X-Organization-Id") != f.identity.OrganizationID || r.Header.Get("X-Request-Id") != f.requestID {
					t.Error("opaque identity or input lost")
				}
				switch mode {
				case "mapping":
					f.change("mapping_epoch", 2)
				case "revoked":
					f.core.mu.Lock()
					f.core.denied = true
					f.core.mu.Unlock()
				case "deleted":
					if _, e := f.store.Delete(t.Context(), "browser-fixture", desktopArtifactID(), f.connection.ConnectionID, f.connection.Revision); e != nil {
						t.Error(e)
					}
				case "schema":
					g.mu.Lock()
					reg := g.services["image"]
					reg.Version = "0.8.0"
					g.services["image"] = reg
					g.mu.Unlock()
				case "cancel":
					cancel()
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"allowed": true, "action": received.Action, "target": received.Target, "content_ref": received.ContentRef, "authorization_revision": strings.Repeat("a", 64)})
			})
			g = gw
			t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "legacy")
			resolve := DesktopArtifactIdentity(f.resolve)
			if mode == "forged" {
				resolve = func(context.Context) (*desktopconnection.CredentialAuthorization, error) {
					return &desktopconnection.CredentialAuthorization{}, nil
				}
			}
			if mode == "foreign-consumer" {
				other := newDesktopImageFixture(t)
				resolve = other.resolve
			}
			revision, e := d.AuthorizeTransfer(ctx, resolve, input)
			if mode == "allowed" {
				if e != nil || revision != strings.Repeat("a", 64) || calls.Load() != 1 {
					t.Fatal(e, revision, calls.Load())
				}
				return
			}
			expected := int64(1)
			if mode == "forged" || mode == "foreign-consumer" {
				expected = 0
			}
			if e == nil || revision != "" || calls.Load() != expected {
				t.Fatal("invalid identity released transfer permission", mode, e, calls.Load())
			}
		})
	}
}
