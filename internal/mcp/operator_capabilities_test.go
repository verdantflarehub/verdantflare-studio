package mcp

import (
	"encoding/json"
	"testing"
	"time"
)

func TestOperatorCapabilitiesInstalledRoutingAndStop(t *testing.T) {
	for _, domain := range []string{"image", "speech", "world", "music", "video"} {
		t.Run(domain, func(t *testing.T) {
			g := NewGatewayWithClient(nil)
			fact := InstalledAppFact{AppID: "operator", InstallationID: "installation", State: "installed", MCPService: "operator", MCPTools: []string{"operator.generate"}, MediaDomain: domain, Capabilities: []string{"operator.generate", "operator.generate", "undeclared.tool"}}
			g.UpdateInstalledFacts([]InstalledAppFact{fact})
			g.services["operator"] = ServiceRegistration{Domain: "operator", AppID: "operator", InstallationID: "installation", Endpoint: "http://operator/mcp", Tools: []ToolDefinition{{Name: "operator.generate"}}}
			got := g.OperatorCapabilities(domain)
			if len(got) != 1 || len(got[0].Capabilities) != 1 || got[0].Capabilities[0] != "operator.generate" {
				t.Fatalf("projection: %+v", got)
			}
			got[0].Capabilities[0] = "mutated"
			if g.OperatorCapabilities(domain)[0].Capabilities[0] != "operator.generate" {
				t.Fatal("projection aliased trusted facts")
			}
			g.SetAppDesiredState("operator", "stopped")
			if len(g.OperatorCapabilities(domain)) != 0 {
				t.Fatal("stopped app advertised")
			}
			g.SetAppDesiredState("operator", "running")
			fact.DesiredState = "stopped"
			g.UpdateInstalledFacts([]InstalledAppFact{fact})
			if len(g.OperatorCapabilities(domain)) != 0 {
				t.Fatal("stopped fact advertised")
			}
			fact.DesiredState = "running"
			g.UpdateInstalledFacts([]InstalledAppFact{fact})
			reg := g.services["operator"]
			reg.InstallationID = "foreign"
			g.services["operator"] = reg
			if len(g.OperatorCapabilities(domain)) != 0 {
				t.Fatal("foreign installation advertised")
			}
			reg.InstallationID = "installation"
			reg.Endpoint = "http://foreign/mcp"
			g.services["operator"] = reg
			if len(g.OperatorCapabilities(domain)) != 0 {
				t.Fatal("foreign endpoint advertised")
			}
			reg.Endpoint = "http://operator/mcp"
			g.services["operator"] = reg
			g.watchLostAt = time.Now().Add(-DefaultStaleTTL - time.Minute)
			if len(g.OperatorCapabilities(domain)) != 0 {
				t.Fatal("expired watch advertised")
			}
			g.watchLostAt = time.Time{}
			g.UpdateInstalledFacts(nil)
			if len(g.OperatorCapabilities(domain)) != 0 {
				t.Fatal("uninstalled app advertised")
			}
		})
	}
}

func TestOperatorCapabilitiesResponsePreservesFields(t *testing.T) {
	g := NewGatewayWithClient(nil)
	raw := json.RawMessage(`{"structuredContent":{"large":9007199254740993},"content":[{"type":"text","text":"{\"large\":9007199254740993}"}],"extra":null}`)
	var result map[string]json.RawMessage
	if err := json.Unmarshal(g.projectOperatorCapabilities("image.capabilities", raw), &result); err != nil {
		t.Fatal(err)
	}
	var structured map[string]json.RawMessage
	_ = json.Unmarshal(result["structuredContent"], &structured)
	if string(structured["large"]) != "9007199254740993" || string(structured["operators"]) != "[]" || string(result["extra"]) != "null" {
		t.Fatalf("lost payload: %s", result)
	}
	var content []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(result["content"], &content)
	var fallback map[string]json.RawMessage
	_ = json.Unmarshal([]byte(content[0].Text), &fallback)
	if string(fallback["operators"]) != "[]" || string(fallback["large"]) != "9007199254740993" {
		t.Fatal("text fallback differs")
	}
	for _, name := range []string{"image.create", "unknown.capabilities"} {
		if string(g.projectOperatorCapabilities(name, raw)) != string(raw) {
			t.Fatal("unrelated response modified")
		}
	}
	failure := json.RawMessage(`{"isError":true,"structuredContent":{"code":"FAILED"}}`)
	if string(g.projectOperatorCapabilities("image.capabilities", failure)) != string(failure) {
		t.Fatal("error modified")
	}
}

func TestLegacySystemOperatorDomains(t *testing.T) {
	cases := []struct{ app, tool, domain string }{
		{"indextts2", "indextts2.synthesize", "speech"},
		{"speech-indextts2", "indextts2.synthesize", "speech"},
		{"speech-cosyvoice3", "cosyvoice3.synthesize", "speech"},
		{"world-mirror", "worldmirror.reconstruct", "world"},
		{"world-3dgs", "world3dgs.reconstruct", "world"},
		{"world-dlss5", "worlddlss5.enhance", "world"},
		{"image-sr", "imagesr.upscale", "image"},
		{"music-3", "music3.generate", "music"},
		{"video-h3", "videoh3.generate", "video"},
	}
	for _, tc := range cases {
		t.Run(tc.app, func(t *testing.T) {
			g := NewGatewayWithClient(nil)
			fact := InstalledAppFact{AppID: tc.app, InstallationID: "installation", State: "installed", DesiredState: "running", MCPService: "http://" + tc.app + "-control.verdantflare-app.svc:8080/mcp", MCPTools: []string{tc.tool}, MediaDomain: "system", Capabilities: []string{tc.tool, "worldmirror.undeclared"}}
			g.UpdateInstalledFacts([]InstalledAppFact{fact})
			g.services[tc.app] = ServiceRegistration{Domain: tc.app, AppID: tc.app, InstallationID: "installation", Endpoint: fact.MCPService, Tools: []ToolDefinition{{Name: tc.tool}}}
			got := g.OperatorCapabilities(tc.domain)
			if len(got) != 1 || len(got[0].Capabilities) != 1 || got[0].Capabilities[0] != tc.tool {
				t.Fatalf("system declaration missing: %+v", got)
			}
			fact.DesiredState = "stopped"
			g.UpdateInstalledFacts([]InstalledAppFact{fact})
			if len(g.OperatorCapabilities(tc.domain)) != 0 {
				t.Fatal("stopped operator advertised")
			}
			fact.DesiredState = "running"
			g.UpdateInstalledFacts([]InstalledAppFact{fact})
			if len(g.OperatorCapabilities(tc.domain)) != 1 {
				t.Fatal("restart missing")
			}
			g.UpdateInstalledFacts(nil)
			if len(g.OperatorCapabilities(tc.domain)) != 0 {
				t.Fatal("uninstalled operator advertised")
			}
		})
	}
}

func TestOperatorDomainInference(t *testing.T) {
	for _, tc := range []struct {
		explicit, app string
		tools         []string
		want          string
	}{
		{"speech", "world-mirror", []string{"worldmirror.reconstruct"}, "speech"},
		{"", "legacy", []string{"cosyvoice3.synthesize"}, "speech"},
		{"system", "legacy", []string{"world3dgs.reconstruct"}, "world"},
		{"system", "speech-test", []string{"worldmirror.reconstruct"}, ""},
		{"system", "legacy", []string{"unknown.generate"}, ""},
		{"other", "speech-test", []string{"cosyvoice3.synthesize"}, ""},
	} {
		if got := operatorMediaDomain(tc.explicit, tc.app, tc.tools); got != tc.want {
			t.Fatalf("%+v: got %q", tc, got)
		}
	}
}

func TestOperatorDeclaredURLBinding(t *testing.T) {
	declared := "http://speech-indextts2-control.verdantflare-app.svc:8080/mcp"
	for _, endpoint := range []string{declared, "http://speech-indextts2-control.verdantflare-app.svc:8081/mcp", "http://speech-indextts2-control.verdantflare-app.svc:8080/foreign", "https://speech-indextts2-control.verdantflare-app.svc:8080/mcp", declared + "?", declared + "?token=other", declared + "#fragment", "http://user@speech-indextts2-control.verdantflare-app.svc:8080/mcp"} {
		if got := endpointMatchesDeclaredService(endpoint, declared); got != (endpoint == declared) {
			t.Fatalf("unexpected endpoint match: %s = %v", endpoint, got)
		}
	}
}

func TestOperatorDomainAllDeclaredPrefixes(t *testing.T) {
	for domain, names := range map[string][]string{
		"speech": {"indextts2.synthesize", "cosyvoice3.synthesize"},
		"world":  {"worldmirror.reconstruct", "world3dgs.reconstruct", "worlddlss5.enhance"},
		"image":  {"imagesr.upscale", "imagemoss.generate", "facefusion.swap"},
		"music":  {"music3.generate", "acestep.generate", "uvr5.separate", "rvc.convert", "yue2.generate"},
		"video":  {"videolipsync.sync", "h3charswap.swap", "h3motion.transfer", "videoh3.generate"},
	} {
		for _, name := range names {
			if got := operatorMediaDomain("system", "legacy-operator", []string{name}); got != domain {
				t.Fatalf("%s: got %s want %s", name, got, domain)
			}
		}
	}
}
