package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
)

func TestAppCenterV2BindingAndOpen(t *testing.T) {
	for _, scenario := range []string{"valid", "app-key", "stopped", "not-installed", "wrong-version", "stale", "stale-binding", "installation-race", "release-race", "scope-race", "open-denied", "loader-denied"} {
		t.Run(scenario, func(t *testing.T) {
			raw, err := os.ReadFile("../appcenter/testdata/rules.generated.json")
			if err != nil {
				t.Fatal(err)
			}
			var fixtures []struct {
				Facts appcenter.Facts `json:"facts"`
			}
			if json.Unmarshal(raw, &fixtures) != nil {
				t.Fatal("fixture")
			}
			facts := fixtures[0].Facts
			now := time.Now().UTC()
			facts.GeneratedAt = now
			facts.Items[0].Service.ObservedAt = &now
			identity := identityContext{UserID: facts.Scope.UserID, OrganizationID: facts.Scope.OrganizationID, StationID: facts.Scope.StationID, SessionID: "00000000-0000-7000-8000-000000000009", Username: "test-user", OrganizationName: "test-org", Roles: []string{"admin"}, Scopes: []string{"identity:read", "app:read"}, IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), PolicyVersion: 1}
			facts.Scope.AuthorizationEpoch = dashboardActorFromIdentity(identity).AuthorizationEpoch
			identityCalls := 0
			station := &Station{base: "https://core.invalid", client: &http.Client{Transport: appCenterTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-session" {
					t.Fatal("unexpected side effect or credential")
				}
				var data []byte
				switch r.URL.Path {
				case "/identity/me":
					identityCalls++
					if scenario == "scope-race" && identityCalls == 3 {
						identity.PolicyVersion++
					}
					identity.RequestID = r.Header.Get("X-Request-ID")
					data, _ = json.Marshal(identity)
				case "/appcenter/v2/view":
					state := "running"
					if scenario == "stopped" {
						state = "stopped"
					}
					if scenario == "not-installed" {
						state = "not_installed"
					}
					version := "1.0.0"
					if scenario == "wrong-version" {
						version = "2.0.0"
					}
					cardKey := facts.Items[0].CardKey
					if scenario == "app-key" {
						cardKey = "sample"
					}
					data, _ = json.Marshal(map[string]any{"schemaVersion": 2, "requestId": r.Header.Get("X-Request-ID"), "scope": facts.Scope, "stale": scenario == "stale", "items": []any{map[string]any{"cardKey": cardKey, "appId": "sample", "state": state, "installedVersion": version, "actions": []any{map[string]any{"kind": "open", "enabled": scenario != "open-denied"}}}}})
				case "/appcenter/v1/facts":
					facts.RequestID = r.Header.Get("X-Request-ID")
					data, _ = json.Marshal(facts)
				default:
					t.Fatal("uncontrolled path")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
			})}}
			digest := "sha256:" + strings.Repeat("a", 64)
			declaration := dashboard.Declaration{SchemaVersion: 1, AppID: "sample", AppVersion: "1.0.0", Dashboard: &dashboard.Dashboard{EntryRef: "dashboard/index.html", ArtifactDigest: digest, Adapter: "wujie", SDKMajor: 1, MinimumSDKVersion: "1.0.0", RequiredCapabilities: []string{}, OptionalCapabilities: []string{}, AppAPIPolicyRef: "sample-v1"}}
			data, _ := json.Marshal(declaration)
			hash := sha256.Sum256(data)
			declarationDigest := "sha256:" + hex.EncodeToString(hash[:])
			dir := t.TempDir()
			registryPath := filepath.Join(dir, "registry.json")
			if err := os.WriteFile(filepath.Join(dir, hex.EncodeToString(hash[:])+".json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			release := dashboard.RegisteredRelease{AppID: "sample", AppVersion: "1.0.0", DeclarationDigest: declarationDigest, ArtifactDigest: digest, AppAPIPolicyRef: "sample-v1", Grants: []string{}, Rules: []dashboard.Rule{}, Backend: dashboard.Backend{Origin: "http://sample.apps.svc.cluster.local", TokenEnv: "STUDIO_APP_SAMPLE_TOKEN", DeclarationPath: "/declaration", IndexPath: "/index", AssetPath: "/assets/", AssetPrefix: "dashboard/"}}
			data, _ = json.Marshal(dashboard.Registry{SchemaVersion: 1, Releases: []dashboard.RegisteredRelease{release}})
			if err := os.WriteFile(registryPath, data, 0600); err != nil {
				t.Fatal(err)
			}
			d := NewDashboards(station, registryPath)
			defer d.Shutdown()
			lookupCalls := 0
			d.resolver = dashboard.New(appCenterDashboardLookup(func(_ context.Context, actor dashboard.Actor, id string) (dashboard.Binding, error) {
				lookupCalls++
				i := facts.Items[0].Installation
				binding := dashboard.Binding{InstallationID: id, AppID: "sample", AppVersion: "1.0.0", StationID: actor.StationID, OrganizationID: actor.OrganizationID, ArtifactDigest: digest, Revision: digest, Declaration: declaration, Trusted: true, Grants: []string{}, Rules: []dashboard.Rule{}, InstallationRevision: i.Revision, ReleaseRevision: appcenter.Digest(release)}
				if scenario == "installation-race" {
					binding.InstallationRevision++
				}
				if scenario == "release-race" {
					binding.ReleaseRevision = "sha256:" + strings.Repeat("b", 64)
				}
				if scenario == "loader-denied" {
					return dashboard.Binding{}, dashboard.ErrDenied
				}
				return binding, nil
			}))
			a := NewAppCenter(station, "").WithDashboards(d, dir)

			out := a.GetV2(context.Background(), "test-session")
			if out.Status != 200 {
				t.Fatalf("view: %d %s", out.Status, out.Data)
			}
			var view struct {
				Items []struct {
					CardKey     string              `json:"cardKey"`
					OpenBinding *appCenterV2Binding `json:"openBinding"`
				} `json:"items"`
			}
			if err := json.Unmarshal(out.Data, &view); err != nil {
				t.Fatal(err)
			}
			if scenario == "not-installed" || scenario == "wrong-version" {
				if view.Items[0].OpenBinding != nil {
					t.Fatal("unmatched installation received a binding")
				}
				return
			}
			binding := view.Items[0].OpenBinding
			if binding == nil {
				t.Fatal("missing verified binding")
			}
			expected := binding.BindingRevision
			if scenario == "stale-binding" {
				expected = "sha256:" + strings.Repeat("b", 64)
			}
			raw, _ = json.Marshal(appCenterV2OpenRequest{SchemaVersion: 2, CardKey: view.Items[0].CardKey, ExpectedBindingRevision: expected})
			opened := a.OpenV2(context.Background(), "test-session", raw)
			if scenario == "valid" || scenario == "app-key" {
				if opened.Status != 200 || lookupCalls == 0 {
					t.Fatalf("open: %d %s", opened.Status, opened.Data)
				}
			} else if opened.Status == 200 {
				t.Fatalf("unsafe open: %s", opened.Data)
			}
		})
	}
}

func TestAppCenterV2OpenRejectsMalformedRequests(t *testing.T) {
	a := NewAppCenter(nil, "")
	for _, raw := range []string{`{}`, `{"schemaVersion":2,"cardKey":"x","expectedBindingRevision":"r","extra":true}`, `{"schemaVersion":2,"schemaVersion":2,"cardKey":"x","expectedBindingRevision":"r"}`} {
		if got := a.OpenV2(context.Background(), "token", []byte(raw)); got.Status != 400 {
			t.Fatalf("status %d", got.Status)
		}
	}
}
