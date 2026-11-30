package desktopoauth

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBrowserHTTPNavigationAndCookieSerializationBoundaries(t *testing.T) {
	n := BrowserNavigation{"fixture", "https://provider.example.invalid", "/login", "request_key", "state_key", BrowserNavigationQuery}
	i := BrowserIntent{browserTestID(), "fixture", "fixture-ref?next=https://spoof.example.invalid", time.Now().Add(time.Minute)}
	state := browserTestSecret()
	if _, e := n.location(i, state); e != nil {
		t.Fatal("configured fixed navigation rejected")
	}
	for _, mutate := range []func(*BrowserNavigation){
		func(n *BrowserNavigation) { n.Origin = "http://provider.example.invalid" },
		func(n *BrowserNavigation) { n.Path = "//spoof.example.invalid" },
		func(n *BrowserNavigation) { n.Path = "/login/../other" },
		func(n *BrowserNavigation) { n.Path = "/login?return_url=spoof" },
		func(n *BrowserNavigation) { n.Path = "/login%2fother" },
		func(n *BrowserNavigation) { n.StateParameter = n.RequestParameter },
		func(n *BrowserNavigation) { n.RequestParameter = "" },
	} {
		copy := n
		mutate(&copy)
		if copy.valid() {
			t.Fatal("unsafe provider navigation accepted")
		}
	}
	binding, proof, e := NewBrowserFlowSecrets()
	if e != nil {
		t.Fatal(e)
	}
	issue := BrowserCSRFIssue{BrowserCSRFProof{browserTestID(), binding, proof}, time.Now().Add(time.Minute)}
	raw, e := json.Marshal(issue)
	if e != nil || strings.Contains(string(raw), binding) || !strings.Contains(string(raw), proof) {
		t.Fatal("HttpOnly binding exposed by CSRF serialization")
	}
}

func TestBrowserHTTPClosedMethodsAndRoutesAvoidDependencyAccess(t *testing.T) {
	id := browserTestID()
	flows := &BrowserFlowService{station: id}
	sources, _ := NewSourceKeys(id, func() ([]byte, error) { return bytes.Repeat([]byte{7}, 32), nil }, nil)
	target := &browserTargetFixture{station: id}
	logs := new(bytes.Buffer)
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	config := []BrowserNavigation{{"fixture", "https://provider.example.invalid", "/login", "request_key", "state_key", BrowserNavigationQuery}}
	h, e := NewBrowserHTTPHandler("https://studio.example.invalid", flows, sources, target, config, logger)
	if e != nil {
		t.Fatal(e)
	}
	for _, test := range []struct {
		method, path string
		want         int
	}{{"GET", BrowserHTTPRoot + "prepare", 405}, {"OPTIONS", BrowserHTTPRoot + "csrf", 405}, {"GET", BrowserHTTPRoot + "callback/extra?secret=fixture-secret", 404}, {"GET", BrowserHTTPRoot + "csrf/", 404}} {
		r := httptest.NewRequest(test.method, "https://studio.example.invalid"+test.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != test.want || target.calls != 0 {
			t.Fatal("open route or method reached dependency")
		}
	}
	if strings.Contains(logs.String(), "fixture-secret") {
		t.Fatal("unknown URL query reached log")
	}
	if _, e = NewBrowserHTTPHandler("https://studio.example.invalid", flows, sources, nil, config, logger); e == nil {
		t.Fatal("missing target authority accepted")
	}
	if _, e = NewBrowserHTTPHandler("https://studio.example.invalid", flows, sources, target, nil, logger); e == nil {
		t.Fatal("implicit provider configuration accepted")
	}
}
