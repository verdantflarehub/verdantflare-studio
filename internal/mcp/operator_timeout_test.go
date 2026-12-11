package mcp

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type operatorTimeoutTransport func(*http.Request) (*http.Response, error)

func (f operatorTimeoutTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOperatorToolTimeouts(t *testing.T) {
	names := []string{"imagesr.upscale", "imagemoss.generate", "facefusion.swap", "indextts2.synthesize", "cosyvoice3.synthesize", "worldmirror.reconstruct", "world3dgs.reconstruct", "worlddlss5.enhance", "music3.generate", "acestep.generate", "uvr5.separate", "rvc.convert", "yue2.generate", "videolipsync.sync", "h3charswap.swap", "h3motion.transfer", "videoh3.generate", "videoh3.regenerate2k", "videoh3.interpolate", "videoh3.depth"}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			g := NewGatewayWithClient(nil)
			domain := strings.SplitN(name, ".", 2)[0]
			g.services[domain] = ServiceRegistration{Domain: domain, Endpoint: "http://operator/mcp", Tools: []ToolDefinition{{Name: name}}}
			g.httpClient.Transport = operatorTimeoutTransport(func(req *http.Request) (*http.Response, error) {
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) < 170*time.Second {
					t.Errorf("long timeout absent for %s", name)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":"req","result":{"ok":true}}`))}, nil
			})
			if _, status, err := g.CallTool(context.Background(), name, map[string]any{}, map[string]string{"X-Request-Id": "req"}); err != nil || status != 200 {
				t.Fatalf("%d %v", status, err)
			}
		})
	}
}
