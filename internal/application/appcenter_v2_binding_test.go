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
	for _, scenario := range []string{"valid", "app-key", "oci-version-fallback", "abnormal", "abnormal-install-incomplete", "stopped", "not-installed", "wrong-version", "stale", "stale-binding", "installation-race", "release-race", "scope-race", "open-denied", "loader-denied", "member-stopped", "member-running", "member-abnormal", "member-viewer", "member-world", "member-project"} {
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
			appID := "sample"
			if scenario == "member-viewer" || scenario == "member-world" || scenario == "member-project" {
				appID = strings.TrimPrefix(scenario, "member-")
				facts.Items[0].AppID = appID
			}
			now := time.Now().UTC()
			facts.GeneratedAt = now
			facts.Items[0].Service.ObservedAt = &now
			if scenario == "oci-version-fallback" && facts.Items[0].Installation != nil {
				facts.Items[0].Installation.AppVersion = "2.0.0"
				obsAt := now.Format(time.RFC3339)
				facts.Items[0].Catalog = json.RawMessage(`{"app_id":"sample","display_name":"Sample","group_id":"channel","brand":"vf","models":[],"source":"market","namespace":"verdantflare-app","workload_name":"sample","version":"2.0.0","images":[{"component":"app","image":"registry.verdantflare.ai/sample:2.0.0"}],"model_status":"not_required","deployment":{"state":"ready","reason":"replicas_ready","observed_at":"` + obsAt + `","desired_replicas":1,"ready_replicas":1,"images":[{"component":"app","image":"registry.verdantflare.ai/sample:2.0.0"}]},"helm":{"oci_ref":"oci://registry.verdantflare.ai/charts/sample","chart_name":"sample","chart_version":"2.0.0","manifest_digest":"sha256:` + strings.Repeat("e", 64) + `","package_digest":"sha256:` + strings.Repeat("f", 64) + `","package_size_bytes":1024,"target_namespace":"verdantflare-app","release_name":"sample","values_source":"market"}}`)
			}
			identity := identityContext{UserID: facts.Scope.UserID, OrganizationID: facts.Scope.OrganizationID, StationID: facts.Scope.StationID, SessionID: "00000000-0000-7000-8000-000000000009", Username: "test-user", OrganizationName: "test-org", Roles: []string{"admin"}, Scopes: []string{"identity:read", "app:read"}, IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), PolicyVersion: 1}
			member := strings.HasPrefix(scenario, "member-")
			if member {
				identity.Roles, identity.Scopes = []string{"member"}, []string{"identity:read"}
			}
			facts.Scope.AuthorizationEpoch = dashboardActorFromIdentity(identity).AuthorizationEpoch
			identityCalls := 0
			station := &Station{base: "https://core.invalid", client: &http.Client{Transport: appCenterTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-session" {
					t.Fatal("unexpected side effect or credential")
				}
				var data []byte
				switch r.URL.Path {
				case "/identity/me", "/identity/business-me":
					if member && r.URL.Path == "/identity/me" {
						return &http.Response{StatusCode: 403, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"code":"PERMISSION_DENIED"}`))}, nil
					}
					if !member && r.URL.Path == "/identity/business-me" {
						t.Fatal("administrator must resolve through /identity/me")
					}
					identityCalls++
					if scenario == "scope-race" && identityCalls == 3 {
						identity.PolicyVersion++
					}
					identity.RequestID = r.Header.Get("X-Request-ID")
					data, _ = json.Marshal(identity)
				case "/appcenter/v2/view":
					state := "running"
					if scenario == "stopped" || scenario == "member-stopped" {
						state = "stopped"
					}
					if scenario == "abnormal" || scenario == "abnormal-install-incomplete" || scenario == "member-abnormal" {
						state = "abnormal"
					}
					if scenario == "not-installed" {
						state = "not_installed"
					}
					version := "1.0.0"
					if scenario == "wrong-version" || scenario == "oci-version-fallback" {
						version = "2.0.0"
					}
					cardKey := facts.Items[0].CardKey
					if scenario == "app-key" || scenario == "oci-version-fallback" {
						cardKey = "sample"
					}
					openEnabled := scenario != "open-denied" && scenario != "abnormal-install-incomplete"
					data, _ = json.Marshal(map[string]any{"schemaVersion": 2, "requestId": r.Header.Get("X-Request-ID"), "scope": facts.Scope, "stale": scenario == "stale", "items": []any{map[string]any{"cardKey": cardKey, "appId": appID, "state": state, "installedVersion": version, "actions": []any{map[string]any{"kind": "open", "enabled": openEnabled}}}}})
				case "/appcenter/v1/facts":
					facts.RequestID = r.Header.Get("X-Request-ID")
					data, _ = json.Marshal(facts)
				default:
					t.Fatal("uncontrolled path")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
			})}}
			digest := "sha256:" + strings.Repeat("a", 64)
			declaration := dashboard.Declaration{SchemaVersion: 1, AppID: appID, AppVersion: "1.0.0", Dashboard: &dashboard.Dashboard{EntryRef: "dashboard/index.html", ArtifactDigest: digest, Adapter: "wujie", SDKMajor: 1, MinimumSDKVersion: "1.0.0", RequiredCapabilities: []string{}, OptionalCapabilities: []string{}, AppAPIPolicyRef: "sample-v1"}}
			data, _ := json.Marshal(declaration)
			hash := sha256.Sum256(data)
			declarationDigest := "sha256:" + hex.EncodeToString(hash[:])
			dir := t.TempDir()
			registryPath := filepath.Join(dir, "registry.json")
			if err := os.WriteFile(filepath.Join(dir, hex.EncodeToString(hash[:])+".json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			origin := "http://sample.apps.svc.cluster.local"
			if scenario == "oci-version-fallback" {
				origin = "http://sample.verdantflare-app.svc.cluster.local"
			}
			release := dashboard.RegisteredRelease{AppID: appID, AppVersion: "1.0.0", DeclarationDigest: declarationDigest, ArtifactDigest: digest, AppAPIPolicyRef: "sample-v1", Grants: []string{}, Rules: []dashboard.Rule{}, Backend: dashboard.Backend{Origin: origin, TokenEnv: "STUDIO_APP_SAMPLE_TOKEN", DeclarationPath: "/declaration", IndexPath: "/index", AssetPath: "/assets/", AssetPrefix: "dashboard/"}}
			data, _ = json.Marshal(dashboard.Registry{SchemaVersion: 1, Releases: []dashboard.RegisteredRelease{release}})
			if err := os.WriteFile(registryPath, data, 0600); err != nil {
				t.Fatal(err)
			}
			d := NewDashboards(station, registryPath)
			defer d.Shutdown()
			lookupCalls := 0
			if scenario == "oci-version-fallback" {
				liveHTML := []byte("<!doctype html><p>v2.0.0</p>")
				liveIndex, _ := json.Marshal(map[string]any{
					"schemaVersion": 1,
					"files":         map[string]string{"index.html": func() string { h := sha256.Sum256(liveHTML); return hex.EncodeToString(h[:]) }()},
				})
				liveIdxHash := sha256.Sum256(liveIndex)
				liveArtifactDigest := "sha256:" + hex.EncodeToString(liveIdxHash[:])
				liveDecl, _ := json.Marshal(dashboard.Declaration{
					SchemaVersion: 1,
					AppID:         "sample",
					AppVersion:    "2.0.0",
					Dashboard: &dashboard.Dashboard{
						EntryRef:             "dashboard/index.html",
						ArtifactDigest:       liveArtifactDigest,
						Adapter:              "wujie",
						SDKMajor:             1,
						MinimumSDKVersion:    "1.0.0",
						RequiredCapabilities: []string{},
						OptionalCapabilities: []string{},
						AppAPIPolicyRef:      "sample-v1",
					},
				})
				d.source.SetCredentialReader(func(name string) string {
					if name == "STUDIO_APP_SAMPLE_TOKEN" {
						return "unit-incluster-credential-0123456789abcdef"
					}
					return ""
				})
				d.source.SetHTTPClient(&http.Client{
					Timeout: 1500 * time.Millisecond,
					Transport: appCenterTransport(func(req *http.Request) (*http.Response, error) {
						switch req.URL.Path {
						case "/declaration":
							return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(liveDecl)))}, nil
						case "/index":
							return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(liveIndex)))}, nil
						default:
							return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
						}
					}),
				})
				d.resolver = dashboard.New(appCenterDashboardLookup(func(ctx context.Context, actor dashboard.Actor, id string) (dashboard.Binding, error) {
					lookupCalls++
					// Exercise real RegisteredSource reconciliation via a local reader backed by facts.
					realSource := dashboard.NewRegisteredSource(registryPath, func(_ context.Context, got dashboard.Actor, gotID string) (dashboard.InstalledRelease, error) {
						i := facts.Items[0].Installation
						return dashboard.InstalledRelease{
							InstallationID: gotID,
							AppID:          "sample",
							AppVersion:     i.AppVersion,
							StationID:      got.StationID,
							OrganizationID: got.OrganizationID,
							State:          i.State,
							Revision:       i.Revision,
							CanManage:      true,
						}, nil
					})
					defer realSource.Close()
					realSource.SetCredentialReader(func(string) string { return "unit-incluster-credential-0123456789abcdef" })
					realSource.SetHTTPClient(&http.Client{
						Timeout: 1500 * time.Millisecond,
						Transport: appCenterTransport(func(req *http.Request) (*http.Response, error) {
							switch req.URL.Path {
							case "/declaration":
								return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(liveDecl)))}, nil
							case "/index":
								return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(liveIndex)))}, nil
							default:
								return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
							}
						}),
					})
					return realSource.Lookup(ctx, actor, id)
				}))
			} else {
				d.resolver = dashboard.New(appCenterDashboardLookup(func(_ context.Context, actor dashboard.Actor, id string) (dashboard.Binding, error) {
					lookupCalls++
					i := facts.Items[0].Installation
					binding := dashboard.Binding{InstallationID: id, AppID: appID, AppVersion: i.AppVersion, StationID: actor.StationID, OrganizationID: actor.OrganizationID, ArtifactDigest: digest, Revision: digest, Declaration: declaration, Trusted: true, Grants: []string{}, Rules: []dashboard.Rule{}, InstallationRevision: i.Revision, ReleaseRevision: appcenter.Digest(release)}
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
			}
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
			if member && appID != "sample" {
				if opened.Status != 200 || lookupCalls == 0 {
					t.Fatalf("member content open failed: status %d lookups %d", opened.Status, lookupCalls)
				}
				return
			}
			if member {
				// B5: members resolve the view and binding read-only; a stopped
				// app stays on the host interstitial and never opens or starts,
				// and Dashboard sessions keep their administrator gate.
				if opened.Status == 200 || lookupCalls != 0 {
					t.Fatalf("member open must stay read-only: %d %s lookups=%d", opened.Status, opened.Data, lookupCalls)
				}
				if scenario == "member-stopped" && opened.Status != 409 {
					t.Fatalf("member stopped open must be 409 unavailable, got %d %s", opened.Status, opened.Data)
				}
				if scenario == "member-abnormal" && opened.Status != 403 {
					t.Fatalf("member abnormal dashboard open must stay 403 DASHBOARD_DENIED while host shell shows notice, got %d %s", opened.Status, opened.Data)
				}
				return
			}
			if scenario == "valid" || scenario == "app-key" || scenario == "abnormal" || scenario == "oci-version-fallback" {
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

// presentV2 restores canonical Chinese groups, catalog/presentation icons and
// copy, and directory order, while leaving every Core card revision intact.
func TestAppCenterV2PresentationMerge(t *testing.T) {
	fact := func(key, app, catalog string, installed bool) appcenter.Fact {
		f := appcenter.Fact{CardKey: key, AppID: app, Catalog: json.RawMessage(catalog)}
		if installed {
			f.Installation = &appcenter.Installation{InstallationID: strings.TrimPrefix(key, "installation:"), AppVersion: "1.0.0", State: "installed"}
		}
		return f
	}
	all := appcenter.Facts{Items: []appcenter.Fact{
		fact("installation:i1", "image-mcp", `{"app_id":"image-mcp","display_name":"Image MCP","group_id":"image","brand":"vf","sort_order":0,"icon_ref":"brand:vf","description":"生成图像、编辑画面与局部重绘。"}`, true),
		fact("catalog:higgsfield", "higgsfield", `{"app_id":"higgsfield","display_name":"Higgsfield","group_id":"channel","brand":"vf","sort_order":10,"description":"会员视频渠道。"}`, false),
		fact("catalog:apimart", "apimart", `{"app_id":"apimart","display_name":"APIMart","group_id":"channel","brand":"vf","sort_order":16}`, false),
		fact("catalog:midjourney", "midjourney", `{"app_id":"midjourney","display_name":"Midjourney","group_id":"channel","brand":"vf","sort_order":17,"icon_ref":"brand:vf","description":"会员账号。"}`, false),
		fact("catalog:lipsync", "video-lipsync", `{"app_id":"video-lipsync","display_name":"Lipsync","group_id":"video","brand":"vf","icon_ref":"brand:bytedance","description":"口型同步。"}`, false),
		fact("catalog:face", "image-face-fusion", `{"app_id":"image-face-fusion","display_name":"Face Fusion","group_id":"image","brand":"github","sort_order":5,"description":"本地换脸。"}`, false),
	}}
	byKey, byApp := map[string][]appcenter.Fact{}, map[string][]appcenter.Fact{}
	for _, f := range all.Items {
		byKey[f.CardKey] = append(byKey[f.CardKey], f)
		byApp[f.AppID] = append(byApp[f.AppID], f)
	}
	card := func(key, name, group, publisher string) map[string]json.RawMessage {
		display, _ := json.Marshal(map[string]any{"name": name, "description": name, "groupId": group, "publisherId": publisher, "iconRef": nil, "resourceTags": []any{}})
		rev, _ := json.Marshal("sha256:" + strings.Repeat(key[:1], 64))
		k, _ := json.Marshal(key)
		return map[string]json.RawMessage{"cardKey": k, "appId": k, "revision": rev, "display": display}
	}
	items := []map[string]json.RawMessage{
		card("midjourney", "Midjourney", "channel", "vf"),
		card("apimart", "APIMart", "channel", "vf"),
		card("higgsfield", "Higgsfield", "channel", "vf"),
		card("image-mcp", "Image MCP", "image", "vf"),
		card("image-face-fusion", "Face Fusion", "image", "github"),
		card("blender", "Blender", "desktop", "blender"),
		card("video-lipsync", "Lipsync", "video", "vf"),
		card("orphan", "Orphan", "apps", "verdantflare"),
	}
	revisions := map[string]string{}
	for _, item := range items {
		revisions[string(item["cardKey"])] = string(item["revision"])
	}
	upstream, _ := json.Marshal([]appcenter.Group{{ID: "apps", Label: "apps", Order: 1}, {ID: "channel", Label: "channel", Order: 2}, {ID: "desktop", Label: "desktop", Order: 3}, {ID: "image", Label: "image", Order: 4}})
	// A missing presentation file degrades to catalog metadata.
	a := NewAppCenter(nil, filepath.Join(t.TempDir(), "missing.json"))
	groups, ok := a.presentV2(context.Background(), all, byKey, byApp, upstream, items)
	if !ok {
		t.Fatal("merge failed")
	}
	var labels []string
	for _, g := range groups {
		labels = append(labels, g.ID+"="+g.Label)
	}
	if got := strings.Join(labels, ","); got != "image=图像,video=视频,channel=渠道管理,desktop=创作工具,apps=apps" {
		t.Fatalf("groups: %s", got)
	}
	var order, icons []string
	descriptions := map[string]string{}
	for _, item := range items {
		var key string
		var display struct {
			Description string  `json:"description"`
			IconRef     *string `json:"iconRef"`
		}
		_ = json.Unmarshal(item["cardKey"], &key)
		_ = json.Unmarshal(item["display"], &display)
		if display.IconRef == nil {
			t.Fatalf("%s lost its icon", key)
		}
		if string(item["revision"]) != revisions[string(item["cardKey"])] {
			t.Fatalf("%s revision changed", key)
		}
		order = append(order, key)
		icons = append(icons, key+"="+*display.IconRef)
		descriptions[key] = display.Description
	}
	if got := strings.Join(order, ","); got != "image-mcp,image-face-fusion,video-lipsync,higgsfield,apimart,midjourney,blender,orphan" {
		t.Fatalf("order: %s", got)
	}
	if got := strings.Join(icons, ","); got != "image-mcp=brand:vf,image-face-fusion=brand:github,video-lipsync=brand:vf,higgsfield=brand:higgsfield,apimart=brand:apimart,midjourney=brand:midjourney,blender=brand:blender,orphan=brand:vf" {
		t.Fatalf("icons: %s", got)
	}
	if descriptions["image-mcp"] != "生成图像、编辑画面与局部重绘。" || descriptions["higgsfield"] != "会员视频渠道。" || descriptions["midjourney"] != "会员账号。" {
		t.Fatalf("descriptions: %v", descriptions)
	}

	// The historical mounted registry (with retired display.quality) loads and
	// supplies presentation copy for Apps whose catalog lacks market metadata.
	a = NewAppCenter(nil, "../appcenter/testdata/presentation-retired-keys.json")
	items = []map[string]json.RawMessage{card("apimart", "APIMart", "channel", "vf")}
	bare := appcenter.Facts{Items: []appcenter.Fact{fact("catalog:apimart", "apimart", `{"app_id":"apimart","display_name":"APIMart","group_id":"channel","brand":"vf"}`, false)}}
	byKey = map[string][]appcenter.Fact{"catalog:apimart": bare.Items}
	byApp = map[string][]appcenter.Fact{"apimart": bare.Items}
	if _, ok := a.presentV2(context.Background(), bare, byKey, byApp, nil, items); !ok {
		t.Fatal("merge with presentation failed")
	}
	var display struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal(items[0]["display"], &display)
	if !strings.Contains(display.Description, "Midjourney") {
		t.Fatalf("presentation description not merged: %q", display.Description)
	}
}
