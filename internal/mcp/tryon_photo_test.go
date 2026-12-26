package mcp

import (
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTryOnPrivateTransport(t *testing.T) {
	id := desktopArtifactID
	p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	in := project.PhotoTransfer{ProjectID: id(), IntentID: id(), Consent: true, WriteID: id(), SHA256: strings.Repeat("a", 64), Size: 3, MIME: "image/png"}
	b := photoBinding{Status: "prepared", ProjectID: in.ProjectID, ConsentID: id(), DeletionID: id(), ArtifactID: "vfa1_" + id(), SHA256: in.SHA256, MIME: in.MIME, Size: in.Size}
	token, upload := id(), id()
	prepares, puts, revokes := 0, 0, 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Organization-Id") != p.OrganizationID || r.Header.Get("X-User-Id") != p.SubjectID {
			t.Error("wrong actor")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/tryon/photos/prepare":
			prepares++
			var got project.PhotoTransfer
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+token || json.NewDecoder(r.Body).Decode(&got) != nil || got != in {
				t.Error("intent")
			}
			json.NewEncoder(w).Encode(b)
		case "/internal/tryon/photos/revoke":
			revokes++
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("wrong revocation credential")
			}
			io.WriteString(w, `{"status":"revoked"}`)
		case "/v2/artifacts/tryon-photos/" + b.ArtifactID + "/content":
			puts++
			data, e := io.ReadAll(r.Body)
			if e != nil || string(data) != "abc" || r.Method != "PUT" || r.Header.Get("Authorization") != "Bearer "+upload || r.Header.Get("X-Consent-Id") != b.ConsentID || r.Header.Get("X-Deletion-Id") != b.DeletionID || r.Header.Get("X-Project-Id") != in.ProjectID {
				t.Error("transfer")
			}
			json.NewEncoder(w).Encode(mediaReceipt{Status: "hit", ArtifactID: b.ArtifactID, SHA256: b.SHA256, MIME: b.MIME, Size: b.Size})
		default:
			t.Error("unexpected route")
		}
	}))
	defer server.Close()
	t.Setenv("STUDIO_TRYON_PHOTO_URL", server.URL)
	t.Setenv("STUDIO_TRYON_TOKEN", token)
	t.Setenv("STUDIO_ARTIFACT_URL", server.URL)
	t.Setenv("STUDIO_ARTIFACT_PHOTO_TOKEN", upload)
	g := NewGatewayWithClient(nil)
	g.httpClient = server.Client()
	check := func(active bool, status, wantPuts int) {
		t.Helper()
		body := strings.NewReader("abc")
		fixed, code := g.TryOnPhoto(t.Context(), p, in, body, func() bool { return active })
		if code != status || puts != wantPuts || code == 200 && fixed != b.ArtifactID || (code != 200 || b.Status == "hit") && body.Len() != 3 {
			t.Fatal(code, puts, body.Len())
		}
	}
	ordinary := id()
	t.Setenv("STUDIO_ARTIFACT_SERVICE_TOKEN", ordinary)
	for _, invalid := range []string{"", token, ordinary, upload + " "} {
		t.Setenv("STUDIO_ARTIFACT_PHOTO_TOKEN", invalid)
		check(true, 503, 0)
		if _, code := g.TryOnPhoto(t.Context(), p, in, nil, func() bool { return true }); code != 503 {
			t.Fatal("prepare", code)
		}
	}
	t.Setenv("STUDIO_ARTIFACT_PHOTO_TOKEN", upload)
	t.Setenv("STUDIO_ARTIFACT_URL", "http://artifact.invalid")
	check(true, 503, 0)
	if prepares != 0 {
		t.Fatalf("invalid configuration reached prepare %d times", prepares)
	}
	t.Setenv("STUDIO_ARTIFACT_PHOTO_TOKEN", "")
	revoke := project.PhotoTransfer{ProjectID: in.ProjectID, IntentID: id()}
	if _, code := g.TryOnPhoto(t.Context(), p, revoke, nil, func() bool { return true }); code != 200 || revokes != 1 {
		t.Fatal("revoke", code, revokes)
	}
	t.Setenv("STUDIO_ARTIFACT_URL", server.URL)
	t.Setenv("STUDIO_ARTIFACT_PHOTO_TOKEN", upload)
	check(false, 403, 0)
	check(true, 200, 1)
	b.Status = "hit"
	check(true, 200, 1)
	b.DeletionID = b.ConsentID
	check(true, 503, 1)
}
