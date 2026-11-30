package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func projectTransferFixture() (project.Principal, ProjectTransferRequest) {
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{OrganizationID: id(), SubjectID: id(), RequestID: id()}
	return p, ProjectTransferRequest{Action: "read", Target: ProjectTransferTarget{"project", id(), id()}, ContentRef: &project.ContentRef{StoreID: id(), ArtifactID: id(), VersionID: id()}}
}

func TestProjectTransferClientBoundaryRejectsMissingIdentityAndScope(t *testing.T) {
	p, input := projectTransferFixture()
	var g *Gateway
	if _, e := g.AuthorizeProjectTransfer(t.Context(), project.Principal{}, input); !errors.Is(e, project.ErrForbidden) {
		t.Fatal("missing real identity accepted", e)
	}
	for _, mutate := range []func(*ProjectTransferRequest){
		func(v *ProjectTransferRequest) { v.Target.Kind = "world_asset" },
		func(v *ProjectTransferRequest) { v.Target.RevisionID = "" },
		func(v *ProjectTransferRequest) { v.ContentRef = nil },
		func(v *ProjectTransferRequest) { v.Action = "delete" },
		func(v *ProjectTransferRequest) { v.WriteID = p.RequestID },
	} {
		bad := input
		mutate(&bad)
		if _, e := g.AuthorizeProjectTransfer(t.Context(), p, bad); !errors.Is(e, project.ErrInvalid) {
			t.Fatal("invalid domain/scope reached configuration", e)
		}
	}
	if _, e := g.AuthorizeProjectTransfer(t.Context(), p, input); !errors.Is(e, project.ErrDependency) {
		t.Fatal("missing consumer substituted authorization", e)
	}
}

// These explicit HTTPS protocol fixtures execute only on 5090 dev. They do not
// prove a live Project deployment, external identity or WorkBuddy invocation.
func TestProjectTransferClientTLSClosedRepliesAndNoPositiveCache(t *testing.T) {
	p, input := projectTransferFixture()
	var mu sync.Mutex
	var mutate func(map[string]any)
	code, calls := 200, 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		change, status, expectedInput := mutate, code, input
		mu.Unlock()
		if r.Method != "POST" || r.URL.Path != "/internal/v1/project/authorize_transfer" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("p", 32) || r.Header.Get("X-User-Id") != p.SubjectID || r.Header.Get("X-Organization-Id") != p.OrganizationID || r.Header.Get("X-Request-Id") != p.RequestID || r.Header.Get("Cookie") != "" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("request not bound to controlled target and verified identity")
		}
		var req ProjectTransferRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Action != expectedInput.Action || req.Target != expectedInput.Target || (req.ContentRef == nil) != (expectedInput.ContentRef == nil) || req.ContentRef != nil && *req.ContentRef != *expectedInput.ContentRef {
			t.Error("input target/reference changed")
		}
		out := map[string]any{"allowed": true, "action": req.Action, "target": req.Target, "content_ref": req.ContentRef, "authorization_revision": strings.Repeat("a", 64)}
		if status != 200 {
			out = map[string]any{"code": "forbidden"}
		}
		if change != nil {
			change(out)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	t.Setenv("STUDIO_PROJECT_SERVICE_URL", server.URL)
	t.Setenv("STUDIO_PROJECT_SERVICE_TOKEN", strings.Repeat("p", 32))
	t.Setenv("STUDIO_WORLD_SERVICE_TOKEN", strings.Repeat("w", 32))
	g := NewGatewayWithClient(nil)
	g.httpClient.Transport = server.Client().Transport
	if tag, e := g.AuthorizeProjectTransfer(t.Context(), p, input); e != nil || tag != strings.Repeat("a", 64) {
		t.Fatal("fresh controlled reply failed", e)
	}
	for _, change := range []func(map[string]any){
		func(v map[string]any) { v["allowed"] = false },
		func(v map[string]any) { v["source"] = "trusted" },
		func(v map[string]any) {
			v["target"] = ProjectTransferTarget{"project", input.Target.ProjectID, p.RequestID}
		},
		func(v map[string]any) { v["content_ref"] = nil },
		func(v map[string]any) {
			v["content_ref"] = project.ContentRef{StoreID: p.RequestID, ArtifactID: p.RequestID, VersionID: p.RequestID}
		},
		func(v map[string]any) { v["authorization_revision"] = strings.Repeat("A", 64) },
	} {
		mu.Lock()
		mutate = change
		mu.Unlock()
		if _, e := g.AuthorizeProjectTransfer(t.Context(), p, input); !errors.Is(e, project.ErrDependency) {
			t.Fatal("malformed or unbound reply accepted", e)
		}
	}
	mu.Lock()
	mutate, code = nil, 403
	before := calls
	mu.Unlock()
	if _, e := g.AuthorizeProjectTransfer(t.Context(), p, input); !errors.Is(e, project.ErrForbidden) {
		t.Fatal("revoked access used a prior success", e)
	}
	mu.Lock()
	if calls != before+1 {
		t.Fatal("no fresh check or unintended retry")
	}
	code = 200
	mu.Unlock()
	// A new upload has a nullable reference; acceptance remains only the
	// Project write query, with no inferred Studio registration or Artifact I/O.
	size := int64(0)
	mu.Lock()
	input.Action, input.ContentRef, input.WriteID, input.SHA256, input.Size = "write", nil, p.RequestID, strings.Repeat("b", 64), &size
	mu.Unlock()
	if _, e := g.AuthorizeProjectTransfer(t.Context(), p, input); e != nil {
		t.Fatal("closed nullable write response rejected", e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := g.AuthorizeProjectTransfer(ctx, p, input); !errors.Is(e, project.ErrDependency) {
		t.Fatal("cancelled request reused write permission", e)
	}
}
