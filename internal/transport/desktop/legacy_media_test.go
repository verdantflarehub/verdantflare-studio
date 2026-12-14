package desktop

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
)

func desktopLegacyRequest(b *desktopLegacyMedia, method, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://wails.localhost"+path, bytes.NewReader(body))
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		r.Header.Set(key, value)
	}
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	return w
}

func TestDesktopLegacyMediaRejectsRetiredMediaAdapters(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	b := &desktopLegacyMedia{
		leases: map[string]*legacyMediaLease{},
		now:    time.Now,
		bind: func() (legacyMediaSession, error) {
			t.Fatal("retired media open must not bind a remote session")
			return nil, nil
		},
	}
	for _, entryID := range []string{"image-iframe-v1", "video-iframe-v1"} {
		body, _ := json.Marshal(appcenter.OpenRequest{
			SchemaVersion:           1,
			CardKey:                 "obs:" + strings.Repeat("b", 64),
			EntryID:                 entryID,
			ExpectedViewRevision:    digest,
			ExpectedBindingRevision: digest,
		})
		w := desktopLegacyRequest(b, "POST", legacyWorkspacePrefix, body, nil)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "APPCENTER_BINDING_CHANGED") {
			t.Fatalf("%s: got %d %s", entryID, w.Code, w.Body.String())
		}
	}
	otherBody, _ := json.Marshal(appcenter.OpenRequest{
		SchemaVersion:           1,
		CardKey:                 "obs:" + strings.Repeat("b", 64),
		EntryID:                 "blender-host-v1",
		ExpectedViewRevision:    digest,
		ExpectedBindingRevision: digest,
	})
	if w := desktopLegacyRequest(b, "POST", legacyWorkspacePrefix, otherBody, nil); w.Code != 409 {
		t.Fatalf("expected 409 on non-media workspace route, got %d", w.Code)
	}
	for _, host := range []string{"https://foreign.invalid", "http://wails.localhost@foreign.invalid", "file://wails.localhost"} {
		r := httptest.NewRequest("GET", host+"/", nil)
		if localLegacyOrigin(r) != "" {
			t.Fatal("non-host origin accepted")
		}
	}
}

func TestRewriteLegacyMediaHTMLPreservesBusinessAndForeignReferences(t *testing.T) {
	input := []byte(`<script>const text="./dashboard/frontend/dashboard.js";</script><link href="https://foreign.invalid/dashboard/frontend/dashboard.css"><script src="/apps/image/dashboard/static/dashboard.js"></script><script src="/apps/video/dashboard/frontend/dashboard.js"></script>`)
	out, err := rewriteLegacyMediaHTML(input, "video-iframe-v1", "/bound")
	if err != nil {
		t.Fatal(err)
	}
	for _, same := range []string{`const text="./dashboard/frontend/dashboard.js";`, `href="https://foreign.invalid/dashboard/frontend/dashboard.css"`, `src="/apps/image/dashboard/static/dashboard.js"`} {
		if !strings.Contains(string(out), same) {
			t.Fatal("unrelated markup rewritten")
		}
	}
	if !strings.Contains(string(out), `src="/bound/dashboard/frontend/dashboard.js"`) {
		t.Fatal("registered URL not bound")
	}
}
