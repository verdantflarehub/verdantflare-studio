package application

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/navigation"
)

func TestDynamicRegistryColdCacheRecoveryAndPerItemNavigationFaultS4(t *testing.T) {
	const (
		stationID = "01950000-0000-7000-8000-000000000001"
		orgID     = "01950000-0000-7000-8000-000000000002"
		userID    = "01950000-0000-7000-8000-000000000003"
		instGood  = "01950000-0000-7000-8000-000000000010"
		instDyn   = "01950000-0000-7000-8000-000000000011"
		instBad   = "01950000-0000-7000-8000-000000000012"
	)

	now := time.Now().UTC()
	ident := identityContext{
		UserID: userID, OrganizationID: orgID, StationID: stationID,
		SessionID: "00000000-0000-7000-8000-000000000009", Username: "test-user", OrganizationName: "test-org",
		Roles: []string{"admin"}, Scopes: []string{"identity:read", "app:read"},
		IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), PolicyVersion: 1,
	}
	scope := appcenter.Scope{
		UserID: userID, OrganizationID: orgID, StationID: stationID,
		AuthorizationEpoch: dashboardActorFromIdentity(ident).AuthorizationEpoch,
	}

	// Build static good app ("project") + static broken app ("badnav")
	goodArtifact := "sha256:" + strings.Repeat("1", 64)
	goodDashDecl := dashboard.Declaration{SchemaVersion: 1, AppID: "project", AppVersion: "1.0.0", Dashboard: &dashboard.Dashboard{
		EntryRef: "dashboard/index.html", ArtifactDigest: goodArtifact, Adapter: "wujie", SDKMajor: 1, MinimumSDKVersion: "1.0.0",
		RequiredCapabilities: []string{}, OptionalCapabilities: []string{}, AppAPIPolicyRef: "project-v1",
	}}
	goodDashRaw, _ := json.Marshal(goodDashDecl)
	goodDashDigest := appcenter.Digest(goodDashDecl)

	badArtifactDash := "sha256:" + strings.Repeat("2", 64)
	badArtifactNav := "sha256:" + strings.Repeat("3", 64)
	badDashDecl := dashboard.Declaration{SchemaVersion: 1, AppID: "badnav", AppVersion: "1.0.0", Dashboard: &dashboard.Dashboard{
		EntryRef: "dashboard/index.html", ArtifactDigest: badArtifactDash, Adapter: "wujie", SDKMajor: 1, MinimumSDKVersion: "1.0.0",
		RequiredCapabilities: []string{}, OptionalCapabilities: []string{}, AppAPIPolicyRef: "badnav-v1",
	}}
	badDashRaw, _ := json.Marshal(badDashDecl)
	badDashDigest := appcenter.Digest(badDashDecl)

	// Dynamic app ("world") delivered via Core facts studio block
	dynArtifact := "sha256:" + strings.Repeat("4", 64)
	dynDashDecl := dashboard.Declaration{SchemaVersion: 1, AppID: "world", AppVersion: "0.1.78", Dashboard: &dashboard.Dashboard{
		EntryRef: "dashboard/index.html", ArtifactDigest: dynArtifact, Adapter: "wujie", SDKMajor: 1, MinimumSDKVersion: "1.0.0",
		RequiredCapabilities: []string{}, OptionalCapabilities: []string{}, AppAPIPolicyRef: "world-v1",
	}}
	dynDashRaw, _ := json.Marshal(dynDashDecl)
	dynDashDigest := appcenter.Digest(dynDashDecl)
	dynDashReg := dashboard.RegisteredRelease{
		AppID: "world", AppVersion: "0.1.78", DeclarationDigest: dynDashDigest, ArtifactDigest: dynArtifact,
		AppAPIPolicyRef: "world-v1", Grants: []string{"app.request"}, Rules: []dashboard.Rule{},
		Backend: dashboard.Backend{Origin: "https://app-world.verdantflare-app.svc.cluster.local:8443", TokenEnv: "STUDIO_APP_WORLD_TOKEN", DeclarationPath: "/declaration", IndexPath: "/index", AssetPath: "/assets/", AssetPrefix: "dashboard/"},
	}
	dynDashRegRaw, _ := json.Marshal(dynDashReg)

	dynNavDecl := navigation.Declaration{SchemaVersion: 1, AppID: "world", AppVersion: "0.1.78", ArtifactDigest: dynArtifact, Entry: navigation.DeclarationEntry{
		EntryID: "main", Title: "数字世界", IconRef: "globe", Route: "/", AccessRuleRef: "app-read",
	}}
	dynNavRaw, _ := json.Marshal(dynNavDecl)
	dynNavPayload, _ := json.Marshal(map[string]any{
		"appId":             "world",
		"appVersion":        "0.1.78",
		"artifactDigest":    dynArtifact,
		"declarationDigest": appcenter.Digest(dynNavDecl),
		"declaration":       json.RawMessage(dynNavRaw),
	})

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, strings.TrimPrefix(goodDashDigest, "sha256:")+".json"), goodDashRaw, 0o600)
	_ = os.WriteFile(filepath.Join(dir, strings.TrimPrefix(badDashDigest, "sha256:")+".json"), badDashRaw, 0o600)

	dashRegPath := filepath.Join(dir, "dashboards.json")
	staticDashReg, _ := json.Marshal(dashboard.Registry{SchemaVersion: 1, Releases: []dashboard.RegisteredRelease{
		{AppID: "project", AppVersion: "1.0.0", DeclarationDigest: goodDashDigest, ArtifactDigest: goodArtifact, AppAPIPolicyRef: "project-v1", Grants: []string{}, Rules: []dashboard.Rule{}, Backend: dashboard.Backend{Origin: "http://app-project.verdantflare-app.svc.cluster.local", TokenEnv: "STUDIO_APP_PROJECT_TOKEN", DeclarationPath: "/declaration", IndexPath: "/index", AssetPath: "/assets/", AssetPrefix: "dashboard/"}},
		{AppID: "badnav", AppVersion: "1.0.0", DeclarationDigest: badDashDigest, ArtifactDigest: badArtifactDash, AppAPIPolicyRef: "badnav-v1", Grants: []string{}, Rules: []dashboard.Rule{}, Backend: dashboard.Backend{Origin: "http://badnav.verdantflare-app.svc.cluster.local", TokenEnv: "STUDIO_APP_BADNAV_TOKEN", DeclarationPath: "/declaration", IndexPath: "/index", AssetPath: "/assets/", AssetPrefix: "dashboard/"}},
	}})
	_ = os.WriteFile(dashRegPath, staticDashReg, 0o600)

	// Static navigation registry with project (healthy) and badnav (digest mismatch intentionally triggered via catalog override)
	goodNavDecl := navigation.Declaration{SchemaVersion: 1, AppID: "project", AppVersion: "1.0.0", ArtifactDigest: goodArtifact, Entry: navigation.DeclarationEntry{EntryID: "main", Title: "项目", IconRef: "folder", Route: "/", AccessRuleRef: "app-read"}}
	goodNavRaw, _ := json.Marshal(goodNavDecl)
	_ = os.WriteFile(filepath.Join(dir, "project.nav.json"), goodNavRaw, 0o600)

	navRegPath := filepath.Join(dir, "navigation.json")
	staticNavReg, _ := json.Marshal(map[string]any{
		"schemaVersion": 1,
		"mode":          "preinstalled",
		"releases": []map[string]any{
			{"appId": "project", "appVersion": "1.0.0", "artifactDigest": goodArtifact, "declarationDigest": appcenter.Digest(goodNavDecl), "declarationRef": "project.nav.json"},
		},
		"rules": map[string]any{
			"app-read": map[string]any{"roles": []string{"admin"}, "scopes": []string{"app:read"}},
		},
		"defaults": []map[string]any{
			{"appId": "project", "entryId": "main", "group": "applications", "order": 1, "pinned": true},
			{"appId": "world", "entryId": "main", "group": "applications", "order": 2, "pinned": true},
			{"appId": "badnav", "entryId": "main", "group": "applications", "order": 3, "pinned": true},
		},
	})
	_ = os.WriteFile(navRegPath, staticNavReg, 0o600)

	worldUnavailable := true
	badNavInFacts := true

	makeFacts := func(reqID string) appcenter.Facts {
		policyRev := appcenter.Digest("policy-v1")
		items := []appcenter.Fact{
			{
				CardKey: "installation:" + instGood, AppID: "project", Origin: "installation",
				Installation: &appcenter.Installation{InstallationID: instGood, Revision: 1, AppVersion: "1.0.0", State: "installed"},
				InstallationQuality: "known",
				Service: appcenter.CoreService{Service: appcenter.Service{Quality: "known", State: "ready", ObservedAt: &now}},
				Operation: appcenter.Operation{Quality: "known"},
				Lifecycle: appcenter.Lifecycle{PolicyRevision: policyRev, Candidates: []appcenter.Candidate{}},
				StudioSource: "static",
			},
		}
		worldFact := appcenter.Fact{
			CardKey: "installation:" + instDyn, AppID: "world", Origin: "installation",
			Installation: &appcenter.Installation{InstallationID: instDyn, Revision: 1, AppVersion: "0.1.78", State: "installed"},
			InstallationQuality: "known",
			Service: appcenter.CoreService{Service: appcenter.Service{Quality: "known", State: "ready", ObservedAt: &now}},
			Operation: appcenter.Operation{Quality: "known"},
			Lifecycle: appcenter.Lifecycle{PolicyRevision: policyRev, Candidates: []appcenter.Candidate{}},
			StudioSource: "market",
		}
		if worldUnavailable {
			worldFact.StudioReasonCode = appcenter.Text("STUDIO_UNAVAILABLE")
		} else {
			worldFact.Studio = &appcenter.FactStudio{
				SchemaVersion:        1,
				Dashboard:            dynDashRegRaw,
				DashboardDeclaration: dynDashRaw,
				Navigation:           dynNavPayload,
				Digest:               appcenter.Digest(dynDashRegRaw),
			}
		}
		items = append(items, worldFact)
		if badNavInFacts {
			items = append(items, appcenter.Fact{
				CardKey: "installation:" + instBad, AppID: "badnav", Origin: "installation",
				Installation: &appcenter.Installation{InstallationID: instBad, Revision: 1, AppVersion: "1.0.0", State: "installed"},
				InstallationQuality: "known",
				Service: appcenter.CoreService{Service: appcenter.Service{Quality: "known", State: "ready", ObservedAt: &now}},
				Operation: appcenter.Operation{Quality: "known"},
				Lifecycle: appcenter.Lifecycle{PolicyRevision: policyRev, Candidates: []appcenter.Candidate{}},
				StudioSource: "market",
				StudioReasonCode: appcenter.Text("STUDIO_DIGEST_MISMATCH"),
			})
		}
		revSeed := "rev-down"
		if !worldUnavailable {
			revSeed = "rev-up"
		}
		rev := appcenter.Digest(revSeed)
		return appcenter.Facts{
			SchemaVersion: 1, RequestID: reqID, Scope: scope, Revision: rev, GeneratedAt: now,
			Sources: []appcenter.Source{
				{Source: "catalog", Quality: "known", Revision: appcenter.Text(rev), ObservedAt: &now},
				{Source: "installations", Quality: "known", Revision: appcenter.Text(rev), ObservedAt: &now},
				{Source: "observations", Quality: "known", Revision: appcenter.Text(rev), ObservedAt: &now},
				{Source: "operations", Quality: "known", Revision: appcenter.Text(rev), ObservedAt: &now},
			},
			Items: items,
		}
	}

	station := &Station{base: "https://core.invalid", client: &http.Client{Transport: appCenterTransport(func(r *http.Request) (*http.Response, error) {
		var body []byte
		switch r.URL.Path {
		case "/identity/me":
			ic := ident
			ic.RequestID = r.Header.Get("X-Request-ID")
			body, _ = json.Marshal(ic)
		case "/appcenter/v1/facts":
			body, _ = json.Marshal(makeFacts(r.Header.Get("X-Request-ID")))
		default:
			t.Fatalf("unexpected Core path %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}}

	d := NewDashboards(station, dashRegPath)
	defer d.Shutdown()
	a := NewAppCenter(station, "").WithDashboards(d, dir)
	store := &navigationPreferencesStub{values: map[string]navigation.Preferences{}, revision: "0"}
	n := NewNavigation(station, navRegPath, dashRegPath, store).WithDashboards(d).WithAppCenter(a)
	defer n.Shutdown()
	a.WithNavigation(n)

	// Phase 1: Market cold-cache failure for world + STUDIO_DIGEST_MISMATCH for badnav.
	// Healthy "project" must remain intact, while world is skipped with STUDIO_UNAVAILABLE.
	out1 := n.Get(context.Background(), "test-session")
	if out1.Status != 200 {
		t.Fatalf("phase 1 status = %d, body = %s", out1.Status, string(out1.Data))
	}
	v1 := navigationView(t, out1)
	if len(v1.Projection.Entries) != 1 || v1.Projection.Entries[0].AppID != "project" {
		t.Fatalf("expected only healthy project in phase 1, got %+v", v1.Projection.Entries)
	}
	if len(v1.Diagnostics) != 1 || v1.Diagnostics[0] != (NavigationDiagnostic{AppID: "world", Code: "STUDIO_UNAVAILABLE"}) {
		t.Fatalf("expected STUDIO_UNAVAILABLE diagnostic for world, got %+v", v1.Diagnostics)
	}

	// Phase 2: Market recovers and Core facts revision changes -> world appears dynamically with zero restart!
	worldUnavailable = false
	badNavInFacts = false
	_ = badArtifactNav
	out2 := n.Get(context.Background(), "test-session")
	if out2.Status != 200 {
		t.Fatalf("phase 2 status = %d, body = %s", out2.Status, string(out2.Data))
	}
	v2 := navigationView(t, out2)
	if len(v2.Projection.Entries) != 2 {
		t.Fatalf("expected project + dynamically recovered world in phase 2, got %+v (diag=%+v)", v2.Projection.Entries, v2.Diagnostics)
	}
	if v2.Projection.Entries[0].AppID != "project" || v2.Projection.Entries[1].AppID != "world" {
		t.Fatalf("unexpected recovered entries: %+v", v2.Projection.Entries)
	}
	if len(v2.Diagnostics) != 0 {
		t.Fatalf("expected zero diagnostics after recovery, got %+v", v2.Diagnostics)
	}
}
