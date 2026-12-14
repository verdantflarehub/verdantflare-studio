package application

import (
	"encoding/json"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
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

func TestDynamicRegistryIsolatesCrossOrganizationReads(t *testing.T) {
	gateway := mcp.NewGatewayWithClient(nil)
	dashSource := dashboard.NewRegisteredSource("", nil)
	t.Cleanup(dashSource.Close)
	app := (&AppCenter{
		dashboards: &Dashboards{source: dashSource},
	}).WithMCPGateway(gateway)

	orgAScope := appcenter.Scope{
		UserID:             "01a0fbf9-0a33-7c2f-a2d5-b9a1e01dacf5",
		OrganizationID:     "01a0fbf9-0a33-7c31-90d0-a51e3b0a9781",
		StationID:          "01a0fae2-dbb6-700e-bcf7-99a39c757706",
		AuthorizationEpoch: "epoch-a",
	}
	orgBScope := appcenter.Scope{
		UserID:             "01a0fbf9-0a33-7c2f-a2d5-000000000002",
		OrganizationID:     "01a0fbf9-0a33-7c31-90d0-000000000002",
		StationID:          "01a0fae2-dbb6-700e-bcf7-99a39c757706",
		AuthorizationEpoch: "epoch-b",
	}

	dashJSON, _ := json.Marshal(dashboard.RegisteredRelease{
		AppID:             "music-ace-step",
		AppVersion:        "0.1.3",
		DeclarationDigest: "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		ArtifactDigest:    "sha256:2222222222222222222222222222222222222222222222222222222222222222",
		AppAPIPolicyRef:   "default",
		Backend: dashboard.Backend{
			Origin:          "http://music-ace-step-control.verdantflare-app.svc.cluster.local:8091",
			TokenEnv:        "STUDIO_APP_MUSIC_ACE_STEP_TOKEN",
			DeclarationPath: "/internal/dashboard/declaration",
			IndexPath:       "/internal/dashboard/index",
			AssetPath:       "/internal/dashboard/assets/",
			AssetPrefix:     "dashboard/",
		},
		Grants: []string{"app.request"},
		Rules: []dashboard.Rule{{
			Method:       "GET",
			Path:         "/api/v1/tasks",
			UpstreamPath: "/api/v1/tasks",
		}},
	})
	orgAFacts := appcenter.Facts{
		Revision: "sha256:org-a-facts",
		Scope:    orgAScope,
		Items: []appcenter.Fact{{
			AppID:        "music-ace-step",
			Installation: &appcenter.Installation{InstallationID: "01a25bc9-1a48-7cf4-9995-bd6cf70b2954", AppVersion: "0.1.3", State: "installed", DesiredState: "stopped"},
			Catalog:      json.RawMessage(`{"group_id":"music","capabilities":["music.ace_step"]}`),
			Studio: &appcenter.FactStudio{
				SchemaVersion: 1,
				Dashboard:     dashJSON,
				MCP:           &appcenter.FactStudioMCP{Service: "music-ace-step", Tools: []string{"music.ace_step"}},
			},
		}},
	}
	app.syncDynamicRegistries(orgAFacts)
	revBefore := dashSource.DynamicRevision()
	if revBefore == "" {
		t.Fatal("expected non-empty dynamic dashboard revision for Org A")
	}
	versionsBefore, err := dashSource.Versions()
	if err != nil || !versionsBefore["music-ace-step@0.1.3"] {
		t.Fatalf("expected music-ace-step@0.1.3 in dynamic versions before Org B read, got err=%v versions=%v", err, versionsBefore)
	}

	// Org B has zero installed apps; reading AppCenter as Org B must NOT wipe Org A's dynamic releases or change DynamicRevision.
	app.syncDynamicRegistries(appcenter.Facts{
		Revision: "sha256:org-b-empty-facts",
		Scope:    orgBScope,
		Items: []appcenter.Fact{{
			AppID:        "music-ace-step",
			Installation: nil,
		}},
	})
	if revAfter := dashSource.DynamicRevision(); revAfter != revBefore {
		t.Fatalf("cross-org empty read mutated dynamic revision: before=%q after=%q", revBefore, revAfter)
	}
	versionsAfter, err := dashSource.Versions()
	if err != nil || !versionsAfter["music-ace-step@0.1.3"] {
		t.Fatalf("cross-org empty read wiped Org A dynamic release: err=%v versions=%v", err, versionsAfter)
	}
	if !gateway.IsAppStopped("music-ace-step") {
		t.Fatal("cross-org empty read wiped Org A MCP installed app facts")
	}
}
