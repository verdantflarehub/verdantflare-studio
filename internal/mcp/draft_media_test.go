package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestDraftWriteReceipt(t *testing.T) {
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	draft, upload := desktopArtifactID(), desktopArtifactID()
	v := project.ContentVersion{
		SchemaVersion: 2, OrganizationID: p.OrganizationID, CreatedBy: p.SubjectID,
		ContentRef: project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()},
		Source:     project.Source{Kind: "user_import", WorldDraftID: draft},
		Size:       5, SHA256: strings.Repeat("a", 64), MIME: "image/png", VersionNo: 1, CreatedAt: time.Now().UTC(),
	}
	for _, op := range []struct{ name, path, id string }{
		{"resolve", "/v2/artifacts/media/resolve", "vfa1_" + v.VersionID},
		{"commit", "/v2/artifacts/uploads/" + upload + "/commit", upload},
	} {
		for _, tc := range []struct {
			name                 string
			before, after, calls int
		}{
			{"active", 200, 200, 1},
			{"already_closed", 403, 403, 0},
			{"closed_in_flight", 200, 403, 1},
			{"world_unavailable", 200, 503, 1},
		} {
			t.Run(op.name+"/"+tc.name, func(t *testing.T) {
				var calls atomic.Int32
				peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-Request-Id", p.RequestID)
					switch r.URL.Path {
					case op.path:
						calls.Add(1)
						json.NewEncoder(w).Encode(v)
					case "/internal/v1/world/authorize_draft_media":
						status := tc.before
						if calls.Load() > 0 {
							status = tc.after
						}
						if status != 200 {
							w.WriteHeader(status)
							json.NewEncoder(w).Encode(map[string]string{"request_id": p.RequestID, "code": map[int]string{403: "PERMISSION_DENIED", 503: "DEPENDENCY_UNAVAILABLE"}[status], "message": "unavailable"})
							return
						}
						json.NewEncoder(w).Encode(map[string]any{"allowed": true, "action": "write", "world_draft_id": draft})
					default:
						t.Errorf("unexpected request %s", r.URL.Path)
						w.WriteHeader(404)
					}
				}))
				defer peer.Close()
				t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
				for _, service := range []string{"PROJECT_SERVICE", "WORLD_SERVICE", "ARTIFACT"} {
					t.Setenv("STUDIO_"+service+"_URL", peer.URL)
				}
				for _, service := range []string{"PROJECT", "WORLD", "ARTIFACT"} {
					t.Setenv("STUDIO_"+service+"_SERVICE_TOKEN", strings.Repeat(service[:1], 32))
				}
				g := NewGatewayWithClient(nil)
				call := g.DraftImportVersion
				if op.name == "commit" {
					call = g.CommitDraftUpload
				}
				got, status, err := call(context.Background(), p, draft, op.id)
				if status != tc.after || (err == nil) != (status == 200) || int(calls.Load()) != tc.calls {
					t.Fatalf("status=%d err=%v calls=%d", status, err, calls.Load())
				}
				if status == 200 && got.VersionID != v.VersionID || status != 200 && got != (project.ContentVersion{}) {
					t.Fatal("unexpected version receipt")
				}
			})
		}
	}
}
