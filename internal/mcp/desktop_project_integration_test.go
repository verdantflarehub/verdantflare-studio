package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/artifactclient"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
)

// Real Project, Artifact executable, PostgreSQL, HTTPS desktop dispatch and
// CredentialConsumer. Browser/Core identity and directory remain explicit test
// fixtures; this is not actual Hub login or WorkBuddy acceptance.
func TestDesktopProjectReadRealServicesAndCurrentPermissions(t *testing.T) {
	ctx := t.Context()
	f := newDesktopImageFixture(t)
	var active atomic.Pointer[project.Service]
	authority := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := active.Load()
		if s == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		h, err := s.AuthorityHandler(strings.Repeat("a", 32))
		if err != nil {
			t.Error("Project authority unavailable")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(w, r)
	})
	writeAuthority := &desktopArtifactAuthority{}
	registry, err := desktopconnection.NewUploadRegistry(f.consumer, writeAuthority)
	if err != nil {
		t.Fatal(err)
	}
	auth := func() *desktopconnection.CredentialAuthorization {
		a, err := f.resolve(ctx)
		if err != nil {
			t.Fatal("test identity unavailable")
		}
		return a
	}
	artifact, _, _, _ := desktopRealArtifactUsingRegistry(t, registry, auth, writeAuthority, f.identity, authority)
	origin, ok := artifact.gateway.BusinessEndpoint("artifact")
	if !ok {
		t.Fatal("Artifact endpoint unavailable")
	}
	content, err := artifactclient.New(origin, strings.Repeat("r", 32))
	if err != nil {
		t.Fatal(err)
	}
	db := testdb.New(t)
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	service, err := project.NewService(ctx, db, content, nil)
	if err != nil {
		t.Fatal(err)
	}
	active.Store(service)
	principal := project.Principal{OrganizationID: f.identity.OrganizationID, SubjectID: f.identity.SubjectID, RequestID: f.requestID}
	create := func(p project.Principal, name string) project.Result {
		t.Helper()
		result, err := service.Create(ctx, p, project.CreateRequest{CommitID: desktopArtifactID(), Name: name, Category: "test", EntryPath: "entry.md", EntryText: "# Persistent project content"})
		if err != nil {
			t.Fatal("real Project/Artifact creation failed", err)
		}
		return result
	}
	visible := create(principal, "Visible desktop project")
	other := principal
	other.SubjectID = desktopArtifactID()
	private := create(other, "Private same-organization project")
	other.OrganizationID = desktopArtifactID()
	foreign := create(other, "Foreign-organization project")
	h, err := service.MCPHandler(strings.Repeat("s", 32), strings.Repeat("a", 32))
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	desktop, _ := desktopPeer(t, f, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		h.ServeHTTP(w, r)
	})
	call := func(name string, arguments any, want int) json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(arguments)
		result, status, err := desktop.Call(ctx, f.resolve, name, raw)
		if err != nil || status != want {
			t.Fatalf("desktop %s expected %d got %d, error %v", name, want, status, err)
		}
		raw, err = json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var envelope struct {
			StructuredContent json.RawMessage `json:"structuredContent"`
			IsError           bool            `json:"isError"`
		}
		if json.Unmarshal(raw, &envelope) != nil || envelope.IsError != (want >= 400) || len(envelope.StructuredContent) == 0 {
			t.Fatal("native business result lost")
		}
		return envelope.StructuredContent
	}
	list := func(requireWrite bool, want int) {
		t.Helper()
		raw := call("project.list", map[string]any{"require_write": requireWrite}, http.StatusOK)
		var result project.ListResult
		if json.Unmarshal(raw, &result) != nil || len(result.Items) != want {
			t.Fatal("project list did not apply current membership", string(raw))
		}
		if want == 1 && (result.Items[0].ProjectID != visible.ProjectID || result.Items[0].HeadRevisionID != visible.RevisionID) {
			t.Fatal("wrong project or revision released")
		}
		if strings.Contains(string(raw), private.ProjectID) || strings.Contains(string(raw), foreign.ProjectID) {
			t.Fatal("ungranted project released")
		}
	}
	if tools, err := desktop.Tools(ctx, f.resolve); err != nil || !exactLegacyDesktopDirectory(tools) {
		t.Fatal("actual dispatcher directory unavailable", err)
	}
	list(false, 1)
	call("project.list", map[string]any{}, http.StatusOK)
	var opened project.OpenResult
	if json.Unmarshal(call("project.open", map[string]any{"project_id": visible.ProjectID, "require_write": false}, http.StatusOK), &opened) != nil || opened.Manifest.ProjectID != visible.ProjectID || opened.RevisionID != visible.RevisionID || opened.ManifestRef != visible.ManifestRef {
		t.Fatal("fixed Project/Artifact manifest did not survive desktop dispatch")
	}
	for _, id := range []string{private.ProjectID, foreign.ProjectID} {
		call("project.open", map[string]string{"project_id": id}, http.StatusForbidden)
	}
	// Explicit isolated permission-transition fixtures; never mutate an actual
	// user's grants to make an acceptance test pass.
	if _, err := db.Exec(ctx, `UPDATE studio.project_members SET role='reader' WHERE project_id=$1 AND subject_id=$2`, visible.ProjectID, principal.SubjectID); err != nil {
		t.Fatal(err)
	}
	list(false, 1)
	list(true, 0)
	call("project.open", map[string]any{"project_id": visible.ProjectID, "require_write": true}, http.StatusForbidden)
	if _, err := db.Exec(ctx, `DELETE FROM studio.project_members WHERE project_id=$1 AND subject_id=$2`, visible.ProjectID, principal.SubjectID); err != nil {
		t.Fatal(err)
	}
	list(false, 0)
	call("project.open", map[string]string{"project_id": visible.ProjectID}, http.StatusForbidden)
	f.core.mu.Lock()
	f.core.denied = true
	f.core.mu.Unlock()
	before := calls.Load()
	if value, _, err := desktop.Call(context.Background(), f.resolve, "project.list", []byte(`{}`)); err == nil || value != nil || calls.Load() != before {
		t.Fatal("revoked Core identity dispatched to Project")
	}
}
