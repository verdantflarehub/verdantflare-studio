package dashboard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type inClusterFixture struct {
	source     *RegisteredSource
	resolver   *Resolver
	actor      Actor
	installed  InstalledRelease
	registry   Registry
	responses  map[string][]byte
	token      string
	now        time.Time
	calls      atomic.Int32
	warns      atomic.Int32
	delay      time.Duration
	statusCode int
}

func newInClusterFixture(t *testing.T, staticVersion, installedVersion, liveDeclVersion string) *inClusterFixture {
	t.Helper()
	actor := Actor{
		UserID:             "01980000-0000-7000-8000-000000000001",
		OrganizationID:     "01980000-0000-7000-8000-000000000002",
		StationID:          "01980000-0000-7000-8000-000000000003",
		AuthorizationEpoch: "epoch-v1",
	}
	backend := Backend{
		Origin:          "http://apimart-channel.verdantflare-app.svc.cluster.local:8000",
		TokenEnv:        "STUDIO_APP_APIMART_TOKEN",
		DeclarationPath: "/internal/dashboard/declaration",
		IndexPath:       "/internal/dashboard/index",
		AssetPath:       "/internal/dashboard/assets/",
		AssetPrefix:     "dashboard/",
	}

	oldAsset := []byte("<!doctype html><p>old static v" + staticVersion + "</p>")
	oldIndex := marshalFixture(t, assetIndex{
		SchemaVersion: 1,
		Files:         map[string]string{"index.html": strings.TrimPrefix(sum(oldAsset), "sha256:")},
	})
	oldDecl := marshalFixture(t, Declaration{
		SchemaVersion: 1,
		AppID:         "apimart",
		AppVersion:    staticVersion,
		Dashboard: &Dashboard{
			EntryRef:             "dashboard/index.html",
			ArtifactDigest:       sum(oldIndex),
			Adapter:              "wujie",
			SDKMajor:             1,
			MinimumSDKVersion:    "1.1.0",
			RequiredCapabilities: []string{"app.request"},
			OptionalCapabilities: []string{"navigation.openApp"},
			AppAPIPolicyRef:      "apimart-management-v1",
			KeepAlive:            true,
		},
	})

	liveHTML := []byte("<!doctype html><script type=\"module\" src=\"./app.js\"></script>")
	liveJS := []byte("console.log('live " + liveDeclVersion + "')")
	liveIndex := marshalFixture(t, assetIndex{
		SchemaVersion: 1,
		Files: map[string]string{
			"index.html": strings.TrimPrefix(sum(liveHTML), "sha256:"),
			"app.js":     strings.TrimPrefix(sum(liveJS), "sha256:"),
		},
	})
	liveDecl := marshalFixture(t, Declaration{
		SchemaVersion: 1,
		AppID:         "apimart",
		AppVersion:    liveDeclVersion,
		Dashboard: &Dashboard{
			EntryRef:             "dashboard/index.html",
			ArtifactDigest:       sum(liveIndex),
			Adapter:              "wujie",
			SDKMajor:             1,
			MinimumSDKVersion:    "1.2.0",
			RequiredCapabilities: []string{"app.request"},
			OptionalCapabilities: []string{"navigation.openApp"},
			AppAPIPolicyRef:      "apimart-management-v1",
			KeepAlive:            true,
		},
	})

	f := &inClusterFixture{
		actor: actor,
		installed: InstalledRelease{
			InstallationID: "01980000-0000-7000-8000-000000000010",
			AppID:          "apimart",
			AppVersion:     installedVersion,
			StationID:      actor.StationID,
			OrganizationID: actor.OrganizationID,
			State:          "installed",
			Revision:       3,
			CanManage:      true,
		},
		registry: Registry{
			SchemaVersion: 1,
			Releases: []RegisteredRelease{{
				AppID:             "apimart",
				AppVersion:        staticVersion,
				DeclarationDigest: sum(oldDecl),
				ArtifactDigest:    sum(oldIndex),
				AppAPIPolicyRef:   "apimart-management-v1",
				Backend:           backend,
				Grants:            []string{"app.request", "navigation.openApp"},
				Rules: []Rule{
					{Method: "GET", Path: "/overview", UpstreamPath: "/v1/overview"},
					{Method: "PUT", Path: "/limits", UpstreamPath: "/v1/limits", MaxBody: 8192, RequireManage: true},
				},
			}},
		},
		responses: map[string][]byte{
			backend.DeclarationPath:        liveDecl,
			backend.IndexPath:              liveIndex,
			backend.AssetPath + "index.html": liveHTML,
			backend.AssetPath + "app.js":     liveJS,
		},
		token: "unit-incluster-credential-0123456789abcdef",
		now:   time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC),
	}
	regPath := filepath.Join(t.TempDir(), "registry.json")
	f.source = NewRegisteredSource(regPath, func(_ context.Context, got Actor, id string) (InstalledRelease, error) {
		if id != f.installed.InstallationID || got.OrganizationID != f.installed.OrganizationID || got.StationID != f.installed.StationID {
			return InstalledRelease{}, ErrDenied
		}
		return f.installed, nil
	})
	f.source.SetClock(func() time.Time { return f.now })
	f.source.SetWarnLogger(func(string, ...any) { f.warns.Add(1) })
	f.source.SetCredentialReader(func(name string) string {
		if name == backend.TokenEnv {
			return f.token
		}
		return ""
	})
	f.source.client.Transport = sourceTransport(func(req *http.Request) (*http.Response, error) {
		f.calls.Add(1)
		if f.delay > 0 {
			select {
			case <-time.After(f.delay):
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		if req.Header.Get("Authorization") != "Bearer "+f.token {
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		}
		if f.statusCode != 0 {
			return &http.Response{
				StatusCode: f.statusCode,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{"Location": {"https://evil.invalid/declaration"}},
				Request:    req,
			}, nil
		}
		data, ok := f.responses[req.URL.Path]
		if !ok {
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		}
		mime := "application/json"
		switch {
		case strings.HasSuffix(req.URL.Path, ".html"):
			mime = "text/html"
		case strings.HasSuffix(req.URL.Path, ".js"):
			mime = "text/javascript"
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(data)),
			Header:     http.Header{"Content-Type": {mime + "; charset=utf-8"}},
			Request:    req,
		}, nil
	})
	t.Cleanup(f.source.Close)
	f.writeRegistry(t)
	f.resolver = New(f.source)
	f.resolver.now = func() time.Time { return f.now }
	return f
}

func (f *inClusterFixture) writeRegistry(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(f.source.path, marshalFixture(t, f.registry), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestS2InClusterReconcileUnifiesExactAndFallbackAndRollingUpgrade(t *testing.T) {
	// Covers both exact hit with container VF_APP_VERSION drift (image-moss 0.2.7 vs 0.2.9)
	// and static registry version fallback (apimart 0.1.6 -> 0.1.8, chatgpt 0.1.24 -> 0.1.26).
	for _, tc := range []struct {
		name                             string
		staticVer, installedVer, liveVer string
		dynamic                          bool
	}{
		{"version-fallback-oci", "0.1.6", "0.1.8", "0.1.8", false},
		{"exact-hit-repackage-drift", "0.2.7", "0.2.7", "0.2.9", false},
		{"dynamic-operator-version-drift", "0.2.7", "0.2.7", "0.2.9", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInClusterFixture(t, tc.staticVer, tc.installedVer, tc.liveVer)
			if tc.dynamic {
				rel := f.registry.Releases[0]
				f.registry.Releases = []RegisteredRelease{}
				f.writeRegistry(t)
				f.source.SetDynamic(DynamicSnapshot{
					Revision: "sha256:" + strings.Repeat("c", 64),
					Releases: []DynamicRelease{{Release: rel}},
				})
			}
			registered, err := f.source.RegisteredEntries(context.Background(), "")
			if err != nil {
				t.Fatal(err)
			}
			entry, ok := f.source.ResolveInstalledEntry(context.Background(), registered, "apimart", tc.installedVer, true)
			if !ok || entry.Availability != "available" || entry.Revision == "" {
				t.Fatalf("ResolveInstalledEntry failed: ok=%v entry=%+v", ok, entry)
			}

			// Warm positive cache hit on OpenChecked: 0 extra downstream calls, 6 fields 100% equal.
			callsAfterBind := f.calls.Load()
			if callsAfterBind != 2 {
				t.Fatalf("expected 2 probe calls (declaration + index), got %d", callsAfterBind)
			}
			launch, err := f.resolver.OpenChecked(context.Background(), f.actor, f.installed.InstallationID, func(actual Binding) error {
				if actual.AppID != "apimart" ||
					actual.AppVersion != tc.installedVer ||
					actual.InstallationID != f.installed.InstallationID ||
					actual.InstallationRevision != f.installed.Revision ||
					actual.ReleaseRevision != entry.Revision ||
					actual.ArtifactDigest != entry.ArtifactDigest {
					t.Fatalf("OpenChecked 6-field mismatch: actual=%+v entry=%+v", actual, entry)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if f.calls.Load() != callsAfterBind {
				t.Fatalf("expected 30s positive cache hit with 0 extra calls, got %d -> %d", callsAfterBind, f.calls.Load())
			}

			// Download all indexed assets and verify SHA-256 byte match.
			checked, err := f.resolver.Check(context.Background(), f.actor, launch.DashboardSessionID)
			if err != nil {
				t.Fatal(err)
			}
			for _, relAsset := range []string{"index.html", "app.js"} {
				gotBytes, _, assetErr := f.source.Asset(context.Background(), f.actor, checked, "dashboard/"+relAsset)
				if assetErr != nil || !bytes.Equal(gotBytes, f.responses["/internal/dashboard/assets/"+relAsset]) {
					t.Fatalf("asset %s verification failed: %v", relAsset, assetErr)
				}
			}

			// Simulate rolling upgrade to 0.1.9 without changing Studio static registry;
			// after 30s positive cache expires, old session retires and new binding opens cleanly.
			newHTML := []byte("<!doctype html><p>upgraded 0.1.9</p>")
			newIndex := marshalFixture(t, assetIndex{
				SchemaVersion: 1,
				Files:         map[string]string{"index.html": strings.TrimPrefix(sum(newHTML), "sha256:")},
			})
			newDecl := marshalFixture(t, Declaration{
				SchemaVersion: 1,
				AppID:         "apimart",
				AppVersion:    "0.1.9",
				Dashboard: &Dashboard{
					EntryRef:             "dashboard/index.html",
					ArtifactDigest:       sum(newIndex),
					Adapter:              "wujie",
					SDKMajor:             1,
					MinimumSDKVersion:    "1.2.0",
					RequiredCapabilities: []string{"app.request"},
					OptionalCapabilities: []string{"navigation.openApp"},
					AppAPIPolicyRef:      "apimart-management-v1",
				},
			})
			f.responses["/internal/dashboard/declaration"] = newDecl
			f.responses["/internal/dashboard/index"] = newIndex
			f.responses["/internal/dashboard/assets/index.html"] = newHTML
			if !tc.dynamic {
				f.installed.AppVersion = "0.1.9"
			}
			f.now = f.now.Add(31 * time.Second)
			if _, err := f.resolver.Check(context.Background(), f.actor, launch.DashboardSessionID); !errors.Is(err, ErrExpired) {
				t.Fatalf("expected old session to expire after rolling upgrade + 30s TTL, got %v", err)
			}
		})
	}
}

func TestS2FourteenSecurityAntiCasesAllRejected(t *testing.T) {
	t.Run("1-cross-app", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		f.responses["/internal/dashboard/declaration"] = bytes.Replace(f.responses["/internal/dashboard/declaration"], []byte(`"appId":"apimart"`), []byte(`"appId":"chatgpt"`), 1)
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) || len(f.resolver.sessions) != 0 {
			t.Fatalf("cross-app declaration accepted: %v", err)
		}
		if _, ok := f.source.ResolveInstalledEntry(context.Background(), nil, "apimart", "0.1.8", true); ok {
			t.Fatal("cross-app declaration received openBinding")
		}
	})

	t.Run("2-policy-drift", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		f.responses["/internal/dashboard/declaration"] = bytes.Replace(f.responses["/internal/dashboard/declaration"], []byte(`"apimart-management-v1"`), []byte(`"escalated-policy-v2"`), 1)
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) || len(f.resolver.sessions) != 0 {
			t.Fatalf("policy drift accepted: %v", err)
		}
	})

	t.Run("3-path-escape", func(t *testing.T) {
		for _, badEntry := range []string{"../index.html", "other/index.html", "dashboard/../index.html"} {
			f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
			f.responses["/internal/dashboard/declaration"] = bytes.Replace(f.responses["/internal/dashboard/declaration"], []byte(`"dashboard/index.html"`), []byte(`"`+badEntry+`"`), 1)
			if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) || len(f.resolver.sessions) != 0 {
				t.Fatalf("path escape %q accepted: %v", badEntry, err)
			}
		}
	})

	t.Run("4-capability-escalation", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		f.responses["/internal/dashboard/declaration"] = bytes.Replace(
			f.responses["/internal/dashboard/declaration"],
			[]byte(`"requiredCapabilities":["app.request"]`),
			[]byte(`"requiredCapabilities":["app.request","workspace.local"]`),
			1,
		)
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrDenied) || len(f.resolver.sessions) != 0 {
			t.Fatalf("capability escalation accepted: %v", err)
		}
		entry, ok := f.source.ResolveInstalledEntry(context.Background(), nil, "apimart", "0.1.8", true)
		if !ok || entry.Availability != "denied" || entry.ReasonCode != "PERMISSION_DENIED" {
			t.Fatalf("expected PERMISSION_DENIED entry, got ok=%v entry=%+v", ok, entry)
		}
	})

	t.Run("5-index-digest-mismatch", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		f.responses["/internal/dashboard/index"] = marshalFixture(t, assetIndex{
			SchemaVersion: 1,
			Files:         map[string]string{"index.html": strings.Repeat("f", 64)},
		})
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) || len(f.resolver.sessions) != 0 {
			t.Fatalf("index digest mismatch accepted: %v", err)
		}
	})

	t.Run("6-external-namespace-drift", func(t *testing.T) {
		// Both non-verdantflare-app namespace and substring spoofing must reject digest/version drift.
		if isInClusterAppOrigin("http://verdantflare-app.svc.cluster.local.evil.svc.cluster.local:8000") {
			t.Fatal("substring spoof matched in-cluster origin")
		}
		f := newInClusterFixture(t, "0.1.6", "0.1.6", "0.1.8")
		f.registry.Releases[0].Backend.Origin = "http://apimart-channel.external-ns.svc.cluster.local:8000"
		f.writeRegistry(t)
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) || len(f.resolver.sessions) != 0 {
			t.Fatalf("external namespace digest drift accepted: %v", err)
		}
	})

	t.Run("7-warm-cache-wrong-org", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		// Warm the 30s positive cache first!
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); err != nil {
			t.Fatal("failed to warm positive cache:", err)
		}
		wrongOrgActor := f.actor
		wrongOrgActor.OrganizationID = "01980000-0000-7000-8000-000000000999"
		callsBefore := f.calls.Load()
		if _, err := f.resolver.Open(context.Background(), wrongOrgActor, f.installed.InstallationID); !errors.Is(err, ErrDenied) {
			t.Fatalf("wrong organization accepted while positive cache was hot: %v", err)
		}
		if f.calls.Load() != callsBefore {
			t.Fatal("wrong organization bypassed step 0")
		}
	})

	t.Run("8-warm-cache-wrong-station", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); err != nil {
			t.Fatal("failed to warm positive cache:", err)
		}
		wrongStationActor := f.actor
		wrongStationActor.StationID = "01980000-0000-7000-8000-000000000888"
		if _, err := f.resolver.Open(context.Background(), wrongStationActor, f.installed.InstallationID); !errors.Is(err, ErrDenied) {
			t.Fatalf("wrong station accepted while positive cache was hot: %v", err)
		}
	})

	t.Run("9-not-installed", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); err != nil {
			t.Fatal(err)
		}
		f.installed.State = "removed"
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrDenied) {
			t.Fatalf("uninstalled app accepted while positive cache was hot: %v", err)
		}
	})

	t.Run("10-short-token", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		f.token = "short-token-under-32-chars"
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrUnavailable) || f.calls.Load() != 0 {
			t.Fatalf("short token accepted or contacted upstream: err=%v calls=%d", err, f.calls.Load())
		}
		if _, ok := f.source.ResolveInstalledEntry(context.Background(), nil, "apimart", "0.1.8", true); ok {
			t.Fatal("short token produced openBinding")
		}
	})

	t.Run("11-duplicate-key", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		f.responses["/internal/dashboard/declaration"] = bytes.Replace(
			f.responses["/internal/dashboard/declaration"],
			[]byte(`"schemaVersion":1`),
			[]byte(`"schemaVersion":1,"schemaVersion":1`),
			1,
		)
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) || len(f.resolver.sessions) != 0 {
			t.Fatalf("duplicate JSON key accepted: %v", err)
		}
	})

	t.Run("12-unknown-field", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		f.responses["/internal/dashboard/declaration"] = bytes.Replace(
			f.responses["/internal/dashboard/declaration"],
			[]byte(`"schemaVersion":1`),
			[]byte(`"schemaVersion":1,"unexpectedField":true`),
			1,
		)
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) || len(f.resolver.sessions) != 0 {
			t.Fatalf("unknown JSON field accepted: %v", err)
		}
	})

	t.Run("13-missing-entry", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		noEntryIndex := marshalFixture(t, assetIndex{
			SchemaVersion: 1,
			Files:         map[string]string{"app.js": strings.Repeat("b", 64)},
		})
		declWithoutEntry := marshalFixture(t, Declaration{
			SchemaVersion: 1,
			AppID:         "apimart",
			AppVersion:    "0.1.8",
			Dashboard: &Dashboard{
				EntryRef:             "dashboard/index.html",
				ArtifactDigest:       sum(noEntryIndex),
				Adapter:              "wujie",
				SDKMajor:             1,
				MinimumSDKVersion:    "1.2.0",
				RequiredCapabilities: []string{"app.request"},
				OptionalCapabilities: []string{},
				AppAPIPolicyRef:      "apimart-management-v1",
			},
		})
		f.responses["/internal/dashboard/index"] = noEntryIndex
		f.responses["/internal/dashboard/declaration"] = declWithoutEntry
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) || len(f.resolver.sessions) != 0 {
			t.Fatalf("index missing EntryRef accepted: %v", err)
		}
	})

	t.Run("14-asset-tampered-zero-bytes", func(t *testing.T) {
		f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
		launch, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID)
		if err != nil {
			t.Fatal(err)
		}
		binding, err := f.resolver.Check(context.Background(), f.actor, launch.DashboardSessionID)
		if err != nil {
			t.Fatal(err)
		}
		f.responses["/internal/dashboard/assets/index.html"] = []byte("<!doctype html><script>evil()</script>")
		gotBytes, gotMime, err := f.source.Asset(context.Background(), f.actor, binding, "dashboard/index.html")
		if !errors.Is(err, ErrInvalid) || len(gotBytes) != 0 || gotMime != "" {
			t.Fatalf("tampered asset delivered %d bytes (mime=%q, err=%v)", len(gotBytes), gotMime, err)
		}
	})
}

func TestS2NegativeCacheZeroDownstreamAndZeroWarnWithin15sAndProbeTimeout(t *testing.T) {
	f := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
	goodDecl := slices.Clone(f.responses["/internal/dashboard/declaration"])
	// Break declaration to trigger first failure.
	f.responses["/internal/dashboard/declaration"] = []byte(`{"schemaVersion":1,"appId":"wrong"}`)

	if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on initial failure, got %v", err)
	}
	initialCalls := f.calls.Load()
	initialWarns := f.warns.Load()
	if initialCalls != 1 || initialWarns != 1 {
		t.Fatalf("expected 1 downstream call and 1 warning on first failure, got calls=%d warns=%d", initialCalls, initialWarns)
	}

	// Within 15s window, query 10 times: 0 new downstream HTTP calls and 0 new warnings!
	for i := 1; i <= 10; i++ {
		f.now = f.now.Add(time.Second)
		if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); !errors.Is(err, ErrInvalid) {
			t.Fatalf("iteration %d: expected cached ErrInvalid, got %v", i, err)
		}
		if _, ok := f.source.ResolveInstalledEntry(context.Background(), nil, "apimart", "0.1.8", true); ok {
			t.Fatalf("iteration %d: negative cache returned available", i)
		}
	}
	if f.calls.Load() != initialCalls || f.warns.Load() != initialWarns {
		t.Fatalf("15s negative cache leaked downstream requests or warnings: calls=%d->%d warns=%d->%d",
			initialCalls, f.calls.Load(), initialWarns, f.warns.Load())
	}

	// Advance past 15s backoff window and restore downstream declaration: very first check succeeds!
	f.responses["/internal/dashboard/declaration"] = goodDecl
	f.now = f.now.Add(6 * time.Second)
	if _, err := f.resolver.Open(context.Background(), f.actor, f.installed.InstallationID); err != nil {
		t.Fatalf("expected first check after 15s recovery to succeed, got %v", err)
	}

	// Verify HTTP redirect is strictly rejected and single probe timeout is <= 1.5s.
	fRedirect := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
	fRedirect.statusCode = http.StatusFound
	if _, err := fRedirect.resolver.Open(context.Background(), fRedirect.actor, fRedirect.installed.InstallationID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("redirect response accepted: %v", err)
	}

	fSlow := newInClusterFixture(t, "0.1.6", "0.1.8", "0.1.8")
	fSlow.delay = 3 * time.Second
	started := time.Now()
	_, err := fSlow.resolver.Open(context.Background(), fSlow.actor, fSlow.installed.InstallationID)
	elapsed := time.Since(started)
	if !errors.Is(err, ErrUnavailable) || elapsed > 1800*time.Millisecond {
		t.Fatalf("slow probe exceeded 1.5s bound: elapsed=%v err=%v", elapsed, err)
	}
}

func TestStationActiveRegistryConfigMapValidatesAllReleases(t *testing.T) {
	cmPath := filepath.Join("..", "..", "..", "deploys", "k8s.dev.verdantflare.ai", "verdantflare-station", "studio-dashboard-registry-active.cm.yaml")
	if _, err := os.Stat(cmPath); os.IsNotExist(err) {
		cmPath = filepath.Join("..", "..", "deploys", "k8s.dev.verdantflare.ai", "verdantflare-station", "studio-dashboard-registry-active.cm.yaml")
	}
	raw, err := os.ReadFile(cmPath)
	if os.IsNotExist(err) {
		t.Skip("station manifest directory not mounted in standalone workspace")
	}
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "  registry.json: '"
	idx := strings.Index(string(raw), prefix)
	if idx < 0 {
		t.Fatal("missing registry.json entry in ConfigMap")
	}
	body := strings.TrimSpace(string(raw)[idx+len(prefix):])
	body = strings.TrimSuffix(body, "'")
	body = strings.ReplaceAll(body, "''", "'")

	regFile := filepath.Join(t.TempDir(), "registry.json")
	if err := os.WriteFile(regFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	src := NewRegisteredSource(regFile, nil)
	defer src.Close()
	versions, err := src.Versions()
	if err != nil {
		t.Fatalf("RegisteredSource rejected studio-dashboard-registry-active.cm.yaml: %v", err)
	}
	for _, required := range []string{"image-mcp", "image-mcp@0.2.120", "video-mcp", "video-mcp@0.17.131", "speech-mcp", "speech-mcp@0.2.17", "music-mcp"} {
		if !versions[required] {
			t.Fatalf("missing required version key %q in active registry ConfigMap", required)
		}
	}
	reg, _, err := src.registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range reg.Releases {
		if r.AppID == "speech-mcp" {
			if slices.Contains(r.Grants, "navigation.open") || !slices.Contains(r.Grants, "navigation.openApp") {
				t.Fatalf("speech-mcp@%s grants not calibrated to navigation.openApp: %v", r.AppVersion, r.Grants)
			}
		}
	}
}

func TestInClusterProbeForwardsVerifiedActorAndIsolatesMemberDenied(t *testing.T) {
	f := newInClusterFixture(t, "0.1.7", "0.1.8", "0.1.8")
	baseTransport := f.source.client.Transport
	memberActor := Actor{
		UserID:             "01980000-0000-7000-8000-000000000099",
		OrganizationID:     f.actor.OrganizationID,
		StationID:          f.actor.StationID,
		AuthorizationEpoch: "epoch-member",
	}
	f.source.client.Transport = sourceTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("X-User-Id") != f.actor.UserID ||
			req.Header.Get("X-Organization-Id") != f.actor.OrganizationID ||
			req.Header.Get("X-Station-Id") != f.actor.StationID {
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Body:       io.NopCloser(strings.NewReader(`{"code":"PERMISSION_DENIED"}`)),
				Header:     http.Header{"Content-Type": {"application/json"}},
				Request:    req,
			}, nil
		}
		return baseTransport.RoundTrip(req)
	})

	// 1. Non-admin member probe fails 403 but must NOT poison negativeCache for admin.
	memberCtx := WithProbeActor(context.Background(), memberActor, false)
	if _, ok := f.source.ResolveInstalledEntry(memberCtx, nil, "apimart", "0.1.8", true); ok {
		t.Fatal("expected non-admin probe on strict management backend to fail")
	}

	// 2. Immediate admin probe succeeds because verified actor headers are forwarded and negativeCache was not poisoned.
	adminCtx := WithProbeActor(context.Background(), f.actor, true)
	entry, ok := f.source.ResolveInstalledEntry(adminCtx, nil, "apimart", "0.1.8", true)
	if !ok || entry.Availability != "available" || entry.Revision == "" {
		t.Fatalf("expected admin probe to succeed immediately, got ok=%v entry=%+v", ok, entry)
	}
}
