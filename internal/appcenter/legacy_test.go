package appcenter

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyRoutesAreFiniteAndCanonical(t *testing.T) {
	for _, route := range []string{
		"/market?image=%2Fdashboard%23tasks",
		"/market?video=%2Fdashboard%2Ftasks%2Fsample",
		"/market?image=%2Fdashboard#",
		"/market?image=%2Fdash\tboard",
		"/market?blender=blender123&operation=00000000-0000-7000-0000-000000000001&panel=overview",
	} {
		if _, _, err := LegacyRoute(route); err == nil {
			t.Fatalf("retired or ambiguous route accepted: %s", route)
		}
	}
	for _, adapter := range []string{"image-iframe-v1", "video-iframe-v1"} {
		if got := LegacyBackendRevision(adapter, "http://sample.invalid:8000"); got != "" {
			t.Fatalf("retired media adapter %s produced backend revision %q", adapter, got)
		}
	}
	for _, route := range []string{"/market?blender=instances", "/market?blender=blender123&panel=overview"} {
		adapter, canonical, err := LegacyRoute(route)
		if err != nil || adapter != "blender-host-v1" || canonical != route {
			t.Fatal("valid Blender route rejected", route, adapter, err)
		}
	}
	for _, route := range []string{
		"https://other.invalid/market?blender=instances",
		"//other.invalid/market?blender=instances",
		"/market?image=%2Fdashboard&video=%2Fdashboard",
		"/market?blender=instances&panel=overview",
		"/market?blender=blender123&panel=invalid",
		"/market?blender=blender123&operation=invalid",
		"/market?blender=instances#script",
	} {
		if _, _, err := LegacyRoute(route); err == nil {
			t.Fatal("unsafe route accepted", route)
		}
	}
}

func TestLegacyRegistryNeverCreatesInstallationsOrCrossScopeEntries(t *testing.T) {
	for _, scenario := range []string{"valid", "empty", "installed", "other-scope", "other-app", "duplicate-binding", "duplicate-object", "route-adapter-mismatch", "retired-media-record", "unknown-field", "nil-uuid", "canceled", "missing", "oversized"} {
		t.Run(scenario, func(t *testing.T) {
			scope := Scope{OrganizationID: "00000000-0000-7000-8000-000000000002", StationID: "00000000-0000-7000-8000-000000000003"}
			key := "obs:" + strings.Repeat("b", 64)
			binding := LegacyBinding{
				BindingID:       "legacy-blender-v1",
				AppID:           "blender",
				OrganizationID:  scope.OrganizationID,
				StationID:       scope.StationID,
				ObservationKey:  key,
				WorkloadUID:     "00000000-0000-4000-8000-000000000005",
				AdapterID:       "blender-host-v1",
				BackendRevision: LegacyBackendRevision("blender-host-v1", "http://blender.invalid:8000"),
				Route:           "/market?blender=instances",
			}
			facts := Facts{Scope: scope, Items: []Fact{{AppID: "blender", CardKey: key}}}
			registry := LegacyRegistry{SchemaVersion: 1, Revision: "sha256:" + strings.Repeat("a", 64), Records: []LegacyBinding{binding}}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch scenario {
			case "empty":
				facts.Items = nil
			case "installed":
				facts.Items[0].CardKey = "installation:original"
				facts.Items[0].Installation = &Installation{State: "installed"}
			case "other-scope":
				registry.Records[0].OrganizationID = "00000000-0000-7000-8000-000000000099"
			case "other-app":
				registry.Records[0].AppID = "another"
			case "duplicate-binding":
				other := binding
				other.ObservationKey = "obs:" + strings.Repeat("c", 64)
				registry.Records = append(registry.Records, other)
			case "duplicate-object":
				other := binding
				other.BindingID = "other"
				registry.Records = append(registry.Records, other)
			case "route-adapter-mismatch":
				registry.Records[0].AdapterID = "video-iframe-v1"
			case "retired-media-record":
				registry.Records[0].AdapterID = "image-iframe-v1"
				registry.Records[0].Route = "/market?image=%2Fdashboard%23tasks"
			case "nil-uuid":
				registry.Records[0].WorkloadUID = "00000000-0000-0000-0000-000000000000"
			case "canceled":
				cancel()
			}
			raw, _ := json.Marshal(registry)
			if scenario == "unknown-field" {
				raw = []byte(strings.Replace(string(raw), `"schemaVersion":1`, `"schemaVersion":1,"trusted":true`, 1))
			}
			if scenario == "oversized" {
				raw = make([]byte, (1<<20)+1)
			}
			path := filepath.Join(t.TempDir(), "legacy.json")
			if scenario != "missing" {
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			bindings, revision, err := LoadLegacy(ctx, path, facts, map[string]string{binding.AdapterID: binding.BackendRevision})
			switch scenario {
			case "valid":
				if err != nil || len(bindings) != 1 || revision == "" {
					t.Fatal("missing legacy binding", err)
				}
			case "empty", "installed", "other-scope", "other-app":
				if err != nil || len(bindings) != 0 {
					t.Fatal("fabricated legacy object", err)
				}
			default:
				if err == nil {
					t.Fatal("invalid config accepted")
				}
			}
		})
	}
}

func TestLegacyRegistryRequiresExactInstalledResource(t *testing.T) {
	for _, scenario := range []string{"same-resource", "missing-uid", "other-uid", "missing-key", "other-key", "unknown", "conflict", "pending", "failed", "removed", "other-app", "other-scope"} {
		t.Run(scenario, func(t *testing.T) {
			scope := Scope{OrganizationID: "00000000-0000-7000-8000-000000000002", StationID: "00000000-0000-7000-8000-000000000003"}
			binding := LegacyBinding{
				BindingID:       "legacy-blender-v1",
				AppID:           "blender",
				OrganizationID:  scope.OrganizationID,
				StationID:       scope.StationID,
				ObservationKey:  "obs:" + strings.Repeat("b", 64),
				WorkloadUID:     "00000000-0000-4000-8000-000000000005",
				AdapterID:       "blender-host-v1",
				BackendRevision: LegacyBackendRevision("blender-host-v1", "http://blender.invalid:8000"),
				Route:           "/market?blender=instances",
			}
			fact := Fact{AppID: "blender", CardKey: "installation:original", Installation: &Installation{State: "installed"}, Service: CoreService{Service: Service{ObservationKey: Text(binding.ObservationKey)}, WorkloadUID: Text(binding.WorkloadUID)}}
			switch scenario {
			case "missing-uid":
				fact.Service.WorkloadUID = nil
			case "other-uid":
				fact.Service.WorkloadUID = Text("00000000-0000-4000-8000-000000000099")
			case "missing-key":
				fact.Service.ObservationKey = nil
			case "other-key":
				fact.Service.ObservationKey = Text("obs:" + strings.Repeat("c", 64))
			case "unknown", "conflict":
				fact.Service.ReasonCode = Text("MULTIPLE_INSTALLATIONS")
			case "pending", "failed", "removed":
				fact.Installation.State = scenario
			case "other-app":
				fact.AppID = "other"
			case "other-scope":
				scope.OrganizationID = "00000000-0000-7000-8000-000000000099"
			}
			registry := LegacyRegistry{SchemaVersion: 1, Revision: "sha256:" + strings.Repeat("a", 64), Records: []LegacyBinding{binding}}
			raw, _ := json.Marshal(registry)
			path := filepath.Join(t.TempDir(), "legacy.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			bindings, _, err := LoadLegacy(context.Background(), path, Facts{Scope: scope, Items: []Fact{fact}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, matched := bindings[fact.CardKey]
			if matched != (scenario == "same-resource") {
				t.Fatal("installed resource binding mismatch")
			}
		})
	}
}

func TestStationActiveLegacyConfigMapRetiresMediaIframes(t *testing.T) {
	cmPath := filepath.Join("..", "..", "..", "deploys", "k8s.dev.verdantflare.ai", "verdantflare-station", "studio-appcenter-legacy.cm.yaml")
	if _, err := os.Stat(cmPath); os.IsNotExist(err) {
		cmPath = filepath.Join("..", "..", "deploys", "k8s.dev.verdantflare.ai", "verdantflare-station", "studio-appcenter-legacy.cm.yaml")
	}
	raw, err := os.ReadFile(cmPath)
	if os.IsNotExist(err) {
		t.Skip("station manifest directory not mounted in standalone workspace")
	}
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	var jsonLines []string
	inBlock := false
	for _, line := range lines {
		if strings.HasPrefix(line, "  legacy.json: |") {
			inBlock = true
			continue
		}
		if inBlock && strings.HasPrefix(line, "    ") {
			jsonLines = append(jsonLines, strings.TrimPrefix(line, "    "))
		}
	}
	legacyFile := filepath.Join(t.TempDir(), "legacy.json")
	if err := os.WriteFile(legacyFile, []byte(strings.Join(jsonLines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	scope := Scope{
		OrganizationID: "01a0fbf9-0a33-7c31-90d0-a51e3b0a9781",
		StationID:      "01a0fae2-dbb6-700e-bcf7-99a39c757706",
	}
	blenderFact := Fact{
		AppID:        "blender",
		CardKey:      "installation:blender",
		Installation: &Installation{State: "installed"},
		Service: CoreService{
			Service:     Service{ObservationKey: Text("obs:789c6ef18637d48ae17396dac3ac5a14678df3a4bdad319c1891851997776d5f")},
			WorkloadUID: Text("219bcc6f-2538-4280-a22d-f672d481df9d"),
		},
	}
	bindings, _, err := LoadLegacy(context.Background(), legacyFile, Facts{Scope: scope, Items: []Fact{blenderFact}}, nil)
	if err != nil {
		t.Fatalf("LoadLegacy rejected studio-appcenter-legacy.cm.yaml: %v", err)
	}
	if len(bindings) != 1 || bindings["installation:blender"].AdapterID != "blender-host-v1" {
		t.Fatalf("expected only blender-host-v1 in legacy ConfigMap, got %+v", bindings)
	}
}
