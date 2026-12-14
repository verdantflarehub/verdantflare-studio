package desktop

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/studioremote"
)

func TestDesktopLegacyMediaGatewayHTTPRejectsRetiredAdaptersWithoutForwarding(t *testing.T) {
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(500)
	}))
	defer server.Close()
	remote, err := studioremote.New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	service := NewRemote(remote)
	handler := RemoteAssetHandler(service, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("legacy path fell back to shell")
		w.WriteHeader(500)
	}))
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, entryID := range []string{"image-iframe-v1", "video-iframe-v1"} {
		body, _ := json.Marshal(appcenter.OpenRequest{
			SchemaVersion:           1,
			CardKey:                 "obs:" + strings.Repeat("b", 64),
			EntryID:                 entryID,
			ExpectedViewRevision:    digest,
			ExpectedBindingRevision: digest,
		})
		r := httptest.NewRequest("POST", "http://wails.localhost"+legacyWorkspacePrefix, strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "APPCENTER_BINDING_CHANGED") || upstreamCalls.Load() != 0 {
			t.Fatalf("%s: got %d %s calls=%d", entryID, w.Code, w.Body.String(), upstreamCalls.Load())
		}
	}
}
