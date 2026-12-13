package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
)

func commandTestApp(t *testing.T) (*AppCenter, *appcenter.Facts, *identityContext, *[]appcenter.CommandCore, *string) {
	t.Helper()
	raw, err := os.ReadFile("../appcenter/testdata/rules.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name  string          `json:"name"`
		Facts appcenter.Facts `json:"facts"`
	}
	if json.Unmarshal(raw, &fixtures) != nil {
		t.Fatal("fixtures")
	}
	var facts appcenter.Facts
	for _, f := range fixtures {
		if f.Name == "verified-candidate-install" {
			facts = f.Facts
		}
	}
	now := time.Now().UTC()
	facts.GeneratedAt = now
	facts.Items[0].Service.ObservedAt = &now
	identity := identityContext{UserID: facts.Scope.UserID, OrganizationID: facts.Scope.OrganizationID, StationID: facts.Scope.StationID,
		SessionID: "00000000-0000-7000-8000-000000000009", Username: "test-user", OrganizationName: "test-org", Roles: []string{"admin"},
		Scopes: []string{"identity:read", "app:read", "app:manage"}, IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), PolicyVersion: 1}
	calls, mode := []appcenter.CommandCore{}, ""
	s := &Station{base: "https://core.invalid", client: &http.Client{Transport: appCenterTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer test-session" {
			t.Fatal("auth")
		}
		var body []byte
		status := 200
		switch r.URL.Path {
		case "/identity/me":
			identity.RequestID = r.Header.Get("X-Request-ID")
			body, _ = json.Marshal(identity)
		case "/appcenter/v1/facts":
			if strings.HasPrefix(mode, "submit") {
				t.Fatal("submit read current facts")
			}
			facts.RequestID = r.Header.Get("X-Request-ID")
			facts.Scope.AuthorizationEpoch = dashboardActorFromIdentity(identity).AuthorizationEpoch
			body, _ = json.Marshal(facts)
		case "/appcenter/v1/commands":
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
				t.Fatal("method or media")
			}
			var in appcenter.CommandCore
			if appcenter.Decode(r.Body, "command-core", 16<<10, &in) != nil {
				t.Fatal("invalid forwarding")
			}
			calls = append(calls, in)
			if mode == "submit-lost" {
				return nil, errors.New("response lost")
			}
			status = 202
			body, _ = json.Marshal(map[string]any{"request_id": "original-trace", "operation_id": "00000000-0000-7000-8000-000000000010",
				"organization_id": in.Command.OrganizationID, "station_id": in.Command.StationID, "app_id": in.Command.AppID,
				"app_version": in.Command.AppVersion, "action": in.Command.Action, "status": "accepted", "phase": "checking",
				"download": map[string]any{"downloaded_bytes": 0, "total_bytes": nil, "percent": nil}, "error": nil, "updated_at": now})
			switch mode {
			case "submit-timed", "submit-progress", "submit-invalid-time", "submit-extra":
				var op map[string]any
				json.Unmarshal(body, &op)
				op["accepted_at"], op["deadline_at"] = now, now.Add(time.Minute)
				switch mode {
				case "submit-progress":
					op["download_progress_at"] = now
				case "submit-invalid-time":
					op["accepted_at"] = "invalid"
				case "submit-extra":
					op["unexpected"] = true
				}
				body, _ = json.Marshal(op)
			}
			if mode == "submit-foreign" {
				body = bytes.Replace(body, []byte(`"app_id":"sample"`), []byte(`"app_id":"other"`), 1)
			}
			if mode == "submit-duplicate" {
				body = bytes.Replace(body, []byte(`"status":"accepted"`), []byte(`"status":"accepted","status":"accepted"`), 1)
			}
			if mode == "submit-conflict" {
				status = 409
				body, _ = json.Marshal(map[string]string{"code": "CONFLICT", "requestId": r.Header.Get("X-Request-ID")})
			}
			if mode == "submit-force-stale" {
				status = 409
				body, _ = json.Marshal(map[string]string{"code": "FORCE_BASIS_STALE", "requestId": r.Header.Get("X-Request-ID")})
			}
		default:
			t.Fatal("unexpected path")
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}}
	a := NewAppCenter(s, "")
	a.now = func() time.Time { return now }
	return a, &facts, &identity, &calls, &mode
}

func prepareTestCommand(t *testing.T, a *AppCenter) (appcenter.CommandPrepare, appcenter.CommandCore) {
	t.Helper()
	view, _, result := a.read(context.Background(), "test-session")
	if result.Status != 200 {
		t.Fatalf("view status %d", result.Status)
	}
	in := appcenter.CommandPrepare{SchemaVersion: 1, RequestID: "client-original", IdempotencyKey: "client-fixed-key", CardKey: view.Items[0].CardKey, ActionID: "install", ExpectedBindingRevision: view.Items[0].BindingRevision}
	out := a.Prepare(context.Background(), "test-session", in)
	var prepared appcenter.CommandCore
	if out.Status != 200 || appcenter.Decode(bytes.NewReader(out.Data), "command-core", 16<<10, &prepared) != nil {
		t.Fatalf("prepare status %d: %s", out.Status, out.Data)
	}
	return in, prepared
}

func TestAppCenterPrepareSnapshotAndPermissions(t *testing.T) {
	a, facts, identity, calls, _ := commandTestApp(t)
	in, prepared := prepareTestCommand(t, a)
	if len(*calls) != 0 || prepared.Command.RequestID != in.RequestID || prepared.Command.IdempotencyKey != in.IdempotencyKey ||
		prepared.Expected.InstallationID != nil || prepared.Expected.InstallationRevision != nil || prepared.Expected.WorkloadUID != nil ||
		*prepared.Expected.ReleaseDigest != *facts.Items[0].Lifecycle.Candidates[0].ReleaseDigest {
		t.Fatal("not a read-only fixed snapshot")
	}
	facts.Items[0].Lifecycle.PolicyRevision = "sha256:" + strings.Repeat("b", 64)
	if out := a.Prepare(context.Background(), "test-session", in); out.Status != 409 {
		t.Fatalf("stale binding accepted: %d", out.Status)
	}
	identity.Scopes = []string{"identity:read", "app:read"}
	if out := a.Prepare(context.Background(), "test-session", in); out.Status != 403 {
		t.Fatal("manage permission bypassed")
	}
}

func TestAppCenterPrepareInstalledVersionAndUID(t *testing.T) {
	a, facts, _, _, _ := commandTestApp(t)
	fact := &facts.Items[0]
	fact.Installation = &appcenter.Installation{InstallationID: "00000000-0000-7000-8000-000000000099", Revision: 7, AppVersion: "1.0.0", State: "installed"}
	fact.CardKey = "installation:" + fact.Installation.InstallationID
	fact.Service.State = "stopped"
	fact.Service.WorkloadUID = appcenter.Text("00000000-0000-4000-8000-000000000088")
	var catalog map[string]any
	if json.Unmarshal(fact.Catalog, &catalog) != nil {
		t.Fatal("catalog fixture")
	}
	catalog["version"] = "2.0.0"
	fact.Catalog, _ = json.Marshal(catalog)
	fact.Lifecycle.Candidates[0].Kind = "start"
	fact.Lifecycle.Candidates[0].ExpectedWorkloadUID = fact.Service.WorkloadUID
	view, _, result := a.read(context.Background(), "test-session")
	if result.Status != 200 {
		t.Fatal("view unavailable")
	}
	if view.Items[0].CandidateVersion == nil || *view.Items[0].CandidateVersion != "2.0.0" {
		t.Fatal("newer catalog fixture absent")
	}
	out := a.Prepare(context.Background(), "test-session", appcenter.CommandPrepare{SchemaVersion: 1, RequestID: "fixed-trace", IdempotencyKey: "fixed-start-key", CardKey: fact.CardKey, ActionID: "start", ExpectedBindingRevision: view.Items[0].BindingRevision})
	var prepared appcenter.CommandCore
	if out.Status != 200 || json.Unmarshal(out.Data, &prepared) != nil {
		t.Fatalf("prepare: %d %s", out.Status, out.Data)
	}
	if prepared.Command.AppVersion != "1.0.0" || prepared.Expected.InstallationID == nil || *prepared.Expected.InstallationID != fact.Installation.InstallationID || prepared.Expected.InstallationRevision == nil || *prepared.Expected.InstallationRevision != 7 || prepared.Expected.WorkloadUID == nil || *prepared.Expected.WorkloadUID != *fact.Service.WorkloadUID {
		t.Fatal("installed version/identity not preserved")
	}
}

func TestAppCenterSubmitUpgradeReceipt(t *testing.T) {
	for _, scenario := range []string{"submit-timed", "submit-progress", "submit-invalid-time", "submit-extra", "submit-lost"} {
		t.Run(scenario, func(t *testing.T) {
			a, fact, _, calls, mode := forceUpgradeTestApp(t)
			prep, _ := prepareForce(t, a, fact, "upgrade")
			var prepared appcenter.CommandCore
			if prep.Status != 200 || json.Unmarshal(prep.Data, &prepared) != nil {
				t.Fatalf("prepare: %s", prep.Data)
			}
			*mode = scenario
			out := a.Submit(context.Background(), "test-session", appcenter.CommandSubmit{SchemaVersion: 1, Prepared: prepared})
			if len(*calls) != 1 {
				t.Fatalf("submitted %d times", len(*calls))
			}
			if scenario == "submit-timed" || scenario == "submit-progress" {
				var op map[string]any
				if out.Status != 202 || appcenter.Decode(bytes.NewReader(out.Data), "command-operation", 16<<10, &op) != nil || op["operation_id"] != "00000000-0000-7000-8000-000000000010" {
					t.Fatalf("receipt: %d %s", out.Status, out.Data)
				}
				return
			}
			want := 502
			if scenario == "submit-lost" {
				want = 503
			}
			var failure map[string]string
			if out.Status != want || json.Unmarshal(out.Data, &failure) != nil || failure["code"] != "APPCENTER_SUBMISSION_UNKNOWN" || failure["idempotencyKey"] != prepared.Command.IdempotencyKey || failure["requestId"] != out.RequestID {
				t.Fatalf("unknown: %d %s", out.Status, out.Data)
			}
		})
	}
}

func TestAppCenterSubmitFixedReplayBoundary(t *testing.T) {
	for _, scenario := range []string{"submit", "submit-lost", "submit-foreign", "submit-duplicate", "submit-conflict", "scope", "permission"} {
		t.Run(scenario, func(t *testing.T) {
			a, _, identity, calls, mode := commandTestApp(t)
			_, prepared := prepareTestCommand(t, a)
			*mode = scenario
			// Invalid presentation cannot prevent submission/recovery.
			a.presentationPath = "missing-presentation.json"
			if scenario == "scope" {
				identity.OrganizationID = "00000000-0000-7000-8000-000000000077"
			}
			if scenario == "permission" {
				identity.Scopes = []string{"identity:read", "app:read"}
			}
			out := a.Submit(context.Background(), "test-session", appcenter.CommandSubmit{SchemaVersion: 1, Prepared: prepared})
			want := map[string]int{"submit": 202, "submit-lost": 503, "submit-foreign": 502, "submit-duplicate": 502, "submit-conflict": 409, "scope": 403, "permission": 403}[scenario]
			if out.Status != want {
				t.Fatalf("status %d want %d: %s", out.Status, want, out.Data)
			}
			if want == 403 {
				if len(*calls) != 0 {
					t.Fatal("scope escaped")
				}
				return
			}
			if len(*calls) != 1 || !reflect.DeepEqual((*calls)[0], prepared) {
				t.Fatal("fixed input changed")
			}
			if scenario == "submit" && !bytes.Contains(out.Data, []byte(`"request_id":"original-trace"`)) {
				t.Fatal("original trace lost")
			}
			if scenario == "submit-lost" {
				*mode = "submit"
				replay := a.Submit(context.Background(), "test-session", appcenter.CommandSubmit{SchemaVersion: 1, Prepared: prepared})
				if replay.Status != 202 || len(*calls) != 2 || !reflect.DeepEqual((*calls)[0], (*calls)[1]) {
					t.Fatal("replay changed original input")
				}
			}
		})
	}
}

func forceUpgradeTestApp(t *testing.T) (*AppCenter, *appcenter.Fact, *identityContext, *[]appcenter.CommandCore, *string) {
	t.Helper()
	a, facts, identity, calls, mode := commandTestApp(t)
	fact := &facts.Items[0]
	fact.Installation = &appcenter.Installation{InstallationID: "00000000-0000-7000-8000-000000000099", Revision: 7, AppVersion: "1.0.0", State: "installed"}
	fact.CardKey = "installation:" + fact.Installation.InstallationID
	var catalog map[string]any
	if json.Unmarshal(fact.Catalog, &catalog) != nil {
		t.Fatal("catalog fixture")
	}
	catalog["version"] = "2.0.0"
	fact.Catalog, _ = json.Marshal(catalog)
	upgrade := fact.Lifecycle.Candidates[0]
	upgrade.Kind, upgrade.AppVersion = "upgrade", "2.0.0"
	force := upgrade
	failedAt, inFlight := time.Date(2026, 12, 5, 14, 10, 0, 0, time.UTC), 1
	force.Kind = "force_upgrade"
	force.ForceUpgradeFacts = &appcenter.ForceUpgradeFacts{ForceBasisOperationID: "00000000-0000-7000-8000-0000000000f1", FailedAt: failedAt, InFlightCalls: &inFlight}
	fact.Lifecycle.Candidates = []appcenter.Candidate{upgrade, force}
	return a, fact, identity, calls, mode
}

func prepareForce(t *testing.T, a *AppCenter, fact *appcenter.Fact, actionID string) (Result, appcenter.View) {
	t.Helper()
	view, _, result := a.read(context.Background(), "test-session")
	if result.Status != 200 {
		t.Fatalf("view status %d: %s", result.Status, result.Data)
	}
	return a.Prepare(context.Background(), "test-session", appcenter.CommandPrepare{SchemaVersion: 1, RequestID: "force-trace", IdempotencyKey: "force-key",
		CardKey: fact.CardKey, ActionID: actionID, ExpectedBindingRevision: view.Items[0].BindingRevision}), view
}

func TestAppCenterPrepareForceUpgrade(t *testing.T) {
	a, fact, _, calls, _ := forceUpgradeTestApp(t)
	out, view := prepareForce(t, a, fact, "force_upgrade")
	card := view.Items[0]
	if card.UpgradeBlocked == nil || card.UpgradeBlocked.ForceBasisOperationID != "00000000-0000-7000-8000-0000000000f1" || card.UpgradeBlocked.AppVersion != "2.0.0" ||
		card.UpgradeBlocked.InFlight == nil || *card.UpgradeBlocked.InFlight != 1 {
		t.Fatalf("blocked upgrade not projected: %+v", card.UpgradeBlocked)
	}
	var kinds []string
	for _, action := range card.Actions {
		if action.Enabled {
			kinds = append(kinds, action.ID)
		}
	}
	if !strings.Contains(strings.Join(kinds, ","), "upgrade,force_upgrade") {
		t.Fatalf("retry and force actions expected: %v", kinds)
	}
	var prepared appcenter.CommandCore
	if out.Status != 200 || appcenter.Decode(bytes.NewReader(out.Data), "command-core", 16<<10, &prepared) != nil {
		t.Fatalf("prepare: %d %s", out.Status, out.Data)
	}
	if prepared.Command.Action != "upgrade" || prepared.Command.AppVersion != "2.0.0" || prepared.Expected.ForceBasisOperationID == nil ||
		*prepared.Expected.ForceBasisOperationID != "00000000-0000-7000-8000-0000000000f1" || len(*calls) != 0 {
		t.Fatalf("force upgrade command: %+v", prepared)
	}
	// Submit forwards the force basis unchanged.
	if res := a.Submit(context.Background(), "test-session", appcenter.CommandSubmit{SchemaVersion: 1, Prepared: prepared}); res.Status != 202 ||
		len(*calls) != 1 || !reflect.DeepEqual((*calls)[0], prepared) {
		t.Fatalf("submit: %d %s", res.Status, res.Data)
	}
	// An ordinary upgrade never carries the force basis.
	out, _ = prepareForce(t, a, fact, "upgrade")
	var plain appcenter.CommandCore
	if out.Status != 200 || json.Unmarshal(out.Data, &plain) != nil || plain.Expected.ForceBasisOperationID != nil || bytes.Contains(out.Data, []byte("forceBasisOperationId")) {
		t.Fatalf("plain upgrade: %d %s", out.Status, out.Data)
	}
}

func TestAppCenterPrepareForceUpgradeMissingCandidate(t *testing.T) {
	a, fact, _, _, _ := forceUpgradeTestApp(t)
	fact.Lifecycle.Candidates = fact.Lifecycle.Candidates[:1]
	out, view := prepareForce(t, a, fact, "force_upgrade")
	if out.Status != 409 || view.Items[0].UpgradeBlocked != nil {
		t.Fatalf("missing candidate accepted: %d %s", out.Status, out.Data)
	}
	for _, action := range view.Items[0].Actions {
		if action.ID == "force_upgrade" {
			t.Fatal("force action without candidate")
		}
	}
}

func TestAppCenterPrepareForceUpgradePermission(t *testing.T) {
	a, fact, identity, _, _ := forceUpgradeTestApp(t)
	identity.Scopes = []string{"identity:read", "app:read"}
	view, _, result := a.read(context.Background(), "test-session")
	if result.Status != 200 {
		t.Fatalf("view status %d", result.Status)
	}
	card := view.Items[0]
	if card.UpgradeBlocked == nil {
		t.Fatal("blocked upgrade hidden from reader")
	}
	for _, action := range card.Actions {
		if action.ID == "force_upgrade" {
			t.Fatal("force action shown without app:manage")
		}
	}
	out := a.Prepare(context.Background(), "test-session", appcenter.CommandPrepare{SchemaVersion: 1, RequestID: "force-trace", IdempotencyKey: "force-key",
		CardKey: fact.CardKey, ActionID: "force_upgrade", ExpectedBindingRevision: card.BindingRevision})
	if out.Status != 403 {
		t.Fatalf("force upgrade without app:manage: %d", out.Status)
	}
}

func TestAppCenterSubmitForceBasisStale(t *testing.T) {
	a, fact, _, _, mode := forceUpgradeTestApp(t)
	out, _ := prepareForce(t, a, fact, "force_upgrade")
	var prepared appcenter.CommandCore
	if out.Status != 200 || json.Unmarshal(out.Data, &prepared) != nil {
		t.Fatalf("prepare: %d", out.Status)
	}
	*mode = "submit-force-stale"
	if res := a.Submit(context.Background(), "test-session", appcenter.CommandSubmit{SchemaVersion: 1, Prepared: prepared}); res.Status != 409 || !bytes.Contains(res.Data, []byte("FORCE_BASIS_STALE")) {
		t.Fatalf("stale basis not passed through: %d %s", res.Status, res.Data)
	}
}

func TestAppCenterForceUpgradeFactsShape(t *testing.T) {
	a, fact, _, _, _ := forceUpgradeTestApp(t)
	fact.Lifecycle.Candidates[1].InFlightCalls = nil
	raw, _ := json.Marshal(fact.Lifecycle.Candidates[1])
	if !bytes.Contains(raw, []byte(`"inFlightCalls":null`)) || bytes.Contains(mustJSON(t, fact.Lifecycle.Candidates[0]), []byte("inFlightCalls")) {
		t.Fatalf("force fields must be present on force_upgrade only: %s", raw)
	}
	view, _, result := a.read(context.Background(), "test-session")
	if result.Status != 200 || view.Items[0].UpgradeBlocked == nil || view.Items[0].UpgradeBlocked.InFlight != nil {
		t.Fatalf("unknown in-flight count: %d %s", result.Status, result.Data)
	}
	// Force fields on another kind violate the central facts schema.
	fact.Lifecycle.Candidates[0].ForceUpgradeFacts = fact.Lifecycle.Candidates[1].ForceUpgradeFacts
	if _, _, result := a.read(context.Background(), "test-session"); result.Status != 502 {
		t.Fatalf("force fields accepted on upgrade candidate: %d", result.Status)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
