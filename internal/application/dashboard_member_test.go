package application

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/navigation"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMemberReadOnlyBindings(t *testing.T) {
	for _, app := range []string{"project", "world", "viewer"} {
		t.Run(app, func(t *testing.T) { testMemberReadOnlyBinding(t, app) })
	}
}

func testMemberReadOnlyBinding(t *testing.T, app string) {
	f := dashboardListFixtureForApp(t, app)
	f.identity.Roles = []string{"member"}
	f.identity.Scopes = []string{"identity:read"}
	ctx, actor, res := f.service.begin(context.Background(), "test-session")
	if res.Status != 200 {
		t.Fatal(res.Status)
	}
	raw, err := os.ReadFile("../appcenter/testdata/rules.generated.json")
	var fixtures []struct {
		Facts appcenter.Facts `json:"facts"`
	}
	if err != nil || json.Unmarshal(raw, &fixtures) != nil {
		t.Fatal("fixture")
	}
	facts := fixtures[0].Facts
	facts.Scope = appcenter.Scope{UserID: actor.UserID, StationID: actor.StationID, OrganizationID: actor.OrganizationID, AuthorizationEpoch: actor.AuthorizationEpoch}
	now := time.Now().UTC()
	facts.GeneratedAt = now
	item := &facts.Items[0]
	item.AppID = app
	item.Service.ObservedAt = &now
	id := item.Installation.InstallationID
	previous := f.service.station.client.Transport
	f.service.station.client.Transport = dashboardIdentityTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/identity/me" {
			return previous.RoundTrip(r)
		}
		if r.Method != "GET" || r.URL.Path != "/appcenter/v1/facts" || r.Header.Get("Authorization") != "Bearer test-session" {
			t.Fatal("unexpected administrative access")
		}
		facts.RequestID = r.Header.Get("X-Request-ID")
		data, _ := json.Marshal(facts)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})
	list := func(want int) {
		t.Helper()
		res := f.service.Installations(context.Background(), "test-session")
		var payload struct {
			Items []DashboardInstallation `json:"items"`
		}
		if res.Status != 200 || json.Unmarshal(res.Data, &payload) != nil || payload.Items == nil || len(payload.Items) != want {
			t.Fatalf("installation list status %d count %d", res.Status, len(payload.Items))
		}
		if want > 0 && (payload.Items[0].AppID != item.AppID || payload.Items[0].InstallationID != id) {
			t.Fatal("wrong organization entry")
		}
	}
	list(1)
	{
		got, e := f.service.readInstallation(ctx, actor, id)
		if e != nil || got.AppID != app || got.CanManage || got.InstallationID != id || got.Revision != item.Installation.Revision {
			t.Fatalf("member binding %s: %v", app, e)
		}
		cat := navigation.Catalog{Releases: map[string]navigation.Binding{app + "@1.0.0": {AppID: app, AppVersion: "1.0.0"}}}
		b := memberNavigation(cat, []dashboard.InstalledRelease{got})
		if len(b) != 1 || b[0].InstallationID != id || b[0].OrganizationID != actor.OrganizationID {
			t.Fatal("lost navigation binding")
		}
	}
	denied := func() {
		t.Helper()
		if _, e := f.service.readInstallation(ctx, actor, id); e == nil {
			t.Fatal("unexpected member access")
		}
	}
	item.AppID = "sample"
	list(0)
	denied()
	item.AppID = app
	item.Installation.DesiredState = "stopped"
	list(1)
	item.Installation.DesiredState = "running"
	old := now.Add(-time.Minute)
	item.Service.ObservedAt = &old
	list(1)
	if _, err := f.service.readInstallation(ctx, actor, id); err != nil {
		t.Fatal("heartbeat affected registered access", err)
	}
	item.Service.ObservedAt = &now
	facts.GeneratedAt = old
	denied()
	facts.GeneratedAt = now
	facts.Scope.OrganizationID = uuid.Must(uuid.NewV7()).String()
	denied()
	facts.Scope.OrganizationID = actor.OrganizationID
	facts.Scope.AuthorizationEpoch = "changed"
	denied()
	facts.Scope.AuthorizationEpoch = actor.AuthorizationEpoch
	facts.Items = append(facts.Items, *item)
	if _, e := memberReleasesFromFacts(facts, now); !errors.Is(e, dashboard.ErrInvalid) {
		t.Fatal("accepted duplicate")
	}
	if f.installationCalls != 0 {
		t.Fatal("member used administrator installation API")
	}
}
