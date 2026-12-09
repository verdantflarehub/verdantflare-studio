package application

import (
	"encoding/json"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

func TestDynamicRegistryProjectsDesiredState(t *testing.T) {
	gateway := mcp.NewGatewayWithClient(nil)
	app := (&AppCenter{}).WithMCPGateway(gateway)
	facts := appcenter.Facts{Items: []appcenter.Fact{{
		AppID:        "image-sr",
		Installation: &appcenter.Installation{InstallationID: "installed", State: "installed", DesiredState: "stopped"},
		Catalog:      json.RawMessage(`{"group_id":"image","capabilities":["imagesr.upscale"]}`),
		Studio:       &appcenter.FactStudio{SchemaVersion: 1, MCP: &appcenter.FactStudioMCP{Service: "image-sr", Tools: []string{"imagesr.upscale"}}},
	}}}
	app.syncDynamicRegistries(facts)
	if !gateway.IsAppStopped("image-sr") {
		t.Fatal("Core stopped state was not projected")
	}
	facts.Items[0].Installation.DesiredState = "running"
	app.syncDynamicRegistries(facts)
	if gateway.IsAppStopped("image-sr") {
		t.Fatal("running state did not replace stopped state")
	}
	app.syncDynamicRegistries(appcenter.Facts{})
	if gateway.IsAppStopped("image-sr") || len(gateway.OperatorCapabilities("image")) != 0 {
		t.Fatal("uninstalled state retained")
	}
}
