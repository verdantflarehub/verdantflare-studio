package desktopoauth

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

var _ DesktopMCPDispatcher = (*mcp.DiscoveringDesktop)(nil)

// No etcd service is discovered here. Only rejection/metadata are under test;
// these fixture pins are not actual released or approved service definitions.
func TestDesktopMCPHTTPDiscoveringColdRuntime(t *testing.T) {
	f := newPublicHTTPFixture(t)
	gateway := mcp.NewGatewayWithClient(nil)
	defer gateway.Close()
	consumer := f.handlers.Content.consumer
	registry, err := desktopconnection.NewUploadRegistry(consumer, gateway)
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := mcp.NewDesktopArtifact(gateway, registry, browserTestID())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUDIO_CONTENT_SERVICE_MODE", "split")
	for _, domain := range []string{"PROJECT", "WORLD", "ARTIFACT"} {
		t.Setenv("STUDIO_"+domain+"_SERVICE_TOKEN", strings.Repeat(strings.ToLower(domain[:1]), 32))
	}
	pin := mcp.DesktopDomainPolicy{Version: "0.1.0", ToolsSHA256: strings.Repeat("a", 64)}
	desktop, err := mcp.NewDiscoveringDesktop(gateway, consumer, artifact, mcp.DesktopPolicy{Project: pin, World: pin, Artifact: pin}, mcp.DesktopImagePolicy{Version: "0.7.0", ToolsSHA256: strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	f.handlers.MCP, err = NewDesktopMCPHandler(consumer.PublicOrigin(), f.handlers.Browser.flows, f.handlers.Browser.sources, desktop)
	if err != nil {
		t.Fatal(err)
	}
	f.handlers.Content, err = NewDesktopContentHandler(consumer.PublicOrigin(), f.handlers.Browser.flows, f.handlers.Browser.sources, consumer, artifact, f.handlers.Content.management)
	if err != nil {
		t.Fatal(err)
	}
	public, err := NewPublicHTTPHandler(f.handlers)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(public)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	connection := f.core.credential.reply["connection_id"].(string)
	for _, tc := range []struct {
		method, path, token, body string
		status                    int
	}{
		{"GET", DesktopResourceMetadataRoot + connection, "", "", 200},
		{"POST", DesktopMCPRoot + connection, "", `{}`, 401},
		{"POST", DesktopMCPRoot + connection, "fixture-business-token", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 503},
		{"POST", DesktopMCPRoot + connection, "fixture-business-token", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`, 503},
	} {
		r, err := http.NewRequest(tc.method, server.URL+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		r.Host = "studio.example.invalid"
		r.Header.Set("Content-Type", "application/json")
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		raw, readErr := io.ReadAll(response.Body)
		response.Body.Close()
		if readErr != nil || response.StatusCode != tc.status || response.Header.Get("Cache-Control") != "no-store" || strings.Contains(string(raw), "fixture-business-token") {
			t.Fatal("cold HTTPS composition", response.StatusCode, readErr)
		}
	}
	if *f.legacyCalls != 0 {
		t.Fatal("cold runtime fell back to management")
	}
}
