package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/verdantflarehub/verdantflare-studio/internal/appcenter"
	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// Studio owns entry bindings; Core lifecycle snapshots never contain host routes.
type appCenterV2Binding struct {
	InstallationID       string `json:"installationId"`
	AppVersion           string `json:"appVersion"`
	EntryID              string `json:"entryId"`
	Transport            string `json:"transport"`
	BindingRevision      string `json:"bindingRevision"`
	InstallationRevision int64  `json:"installationRevision"`
	ReleaseRevision      string `json:"releaseRevision"`
	ArtifactDigest       string `json:"artifactDigest"`
}

type appCenterV2OpenRequest struct {
	SchemaVersion           int    `json:"schemaVersion"`
	CardKey                 string `json:"cardKey"`
	ExpectedBindingRevision string `json:"expectedBindingRevision"`
}

// bindV2 joins only exact installation/version identities in the same scope.
// Missing, ambiguous and unavailable registrations never receive an open target.
func (a *AppCenter) bindV2(ctx context.Context, token string, out Result) Result {
	if out.Status != 200 {
		return out
	}
	var view struct {
		SchemaVersion int                          `json:"schemaVersion"`
		RequestID     string                       `json:"requestId"`
		Scope         appcenter.Scope              `json:"scope"`
		Items         []map[string]json.RawMessage `json:"items"`
	}
	var envelope map[string]json.RawMessage
	checked, err := strictjson.ReadValue(bytes.NewReader(out.Data), 4<<20)
	if err != nil || json.Unmarshal(checked, &view) != nil || json.Unmarshal(checked, &envelope) != nil || view.SchemaVersion != 2 || view.RequestID != out.RequestID || view.Items == nil {
		return appCenterError(502, "APPCENTER_INVALID_FACTS", out.RequestID)
	}
	identity, status := a.station.sessionIdentity(ctx, token, out.RequestID)
	if status != 200 {
		code := "APPCENTER_DEPENDENCY_UNAVAILABLE"
		if status == 401 {
			code = "UNAUTHENTICATED"
		}
		if status == 403 {
			code = "PERMISSION_DENIED"
		}
		return appCenterError(status, code, out.RequestID)
	}
	actor := dashboardActorFromIdentity(identity)
	scope := appcenter.Scope{UserID: actor.UserID, OrganizationID: actor.OrganizationID, StationID: actor.StationID, AuthorizationEpoch: actor.AuthorizationEpoch}
	if scope != view.Scope || !slices.Contains(identity.Roles, "admin") || !slices.Contains(identity.Scopes, "app:read") {
		return appCenterError(403, "PERMISSION_DENIED", out.RequestID)
	}
	installationFacts, result := a.loadV2BindingFacts(ctx, token, out.RequestID, scope)
	if result.Status != 200 {
		return result
	}
	registered := map[string]dashboard.RegisteredEntry{}
	if a.dashboards != nil {
		var err error
		registered, err = a.dashboards.source.RegisteredEntries(ctx, a.declarationsDir)
		if err != nil {
			return appCenterError(503, "APPCENTER_DEPENDENCY_UNAVAILABLE", out.RequestID)
		}
	}
	facts := map[string][]appcenter.Fact{}
	factsByApp := map[string][]appcenter.Fact{}
	for _, fact := range installationFacts.Items {
		facts[fact.CardKey] = append(facts[fact.CardKey], fact)
		factsByApp[fact.AppID] = append(factsByApp[fact.AppID], fact)
	}
	seen := map[string]bool{}
	for _, card := range view.Items {
		var key, appID, state, version string
		if json.Unmarshal(card["cardKey"], &key) != nil || key == "" || seen[key] || json.Unmarshal(card["appId"], &appID) != nil || appID == "" || json.Unmarshal(card["state"], &state) != nil || !slices.Contains([]string{"not_installed", "running", "stopped", "abnormal", "processing"}, state) || json.Unmarshal(card["installedVersion"], &version) != nil {
			return appCenterError(502, "APPCENTER_INVALID_FACTS", out.RequestID)
		}
		seen[key] = true
		card["openBinding"] = json.RawMessage("null")
		matches := facts[key]
		if len(matches) == 0 && key == appID {
			matches = factsByApp[appID]
		}
		if len(matches) != 1 || state == "not_installed" || appcenter.IsConflictReason(matches[0].Service.ReasonCode) {
			continue
		}
		fact := matches[0]
		entry, exists := registered[appID+"@"+version]
		if fact.AppID != appID || fact.Installation == nil || fact.Installation.State != "installed" || fact.Installation.AppVersion != version || !exists || entry.Availability != "available" || entry.Revision == "" {
			continue
		}
		binding := appCenterV2Binding{InstallationID: fact.Installation.InstallationID, AppVersion: version, EntryID: "dashboard", Transport: "dashboard", InstallationRevision: fact.Installation.Revision, ReleaseRevision: entry.Revision, ArtifactDigest: entry.ArtifactDigest}
		binding.BindingRevision = appcenter.Digest([]any{scope, key, appID, binding})
		card["openBinding"], _ = json.Marshal(binding)
	}
	envelope["items"], _ = json.Marshal(view.Items)
	out.Data, _ = json.Marshal(envelope)
	if len(out.Data) > 4<<20 {
		return appCenterError(503, "APPCENTER_LIMIT_EXCEEDED", out.RequestID)
	}
	return out
}

// Installation/registration facts are read directly, without invoking the old
// v1 card projection, presentation registry or legacy-adapter policy.
func (a *AppCenter) loadV2BindingFacts(ctx context.Context, token, id string, scope appcenter.Scope) (appcenter.Facts, Result) {
	var facts appcenter.Facts
	fail := func(status int, code string) (appcenter.Facts, Result) {
		return facts, appCenterError(status, code, id)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.station.base+"/appcenter/v1/facts", nil)
	if err != nil {
		return fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Request-ID", id)
	req.Header.Set("Accept", "application/json")
	resp, err := a.station.client.Do(req)
	if err != nil {
		return fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 {
		return fail(401, "UNAUTHENTICATED")
	}
	if resp.StatusCode == 403 {
		return fail(403, "PERMISSION_DENIED")
	}
	if resp.StatusCode != 200 {
		return fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
	}
	if appcenter.Decode(resp.Body, "facts", 4<<20, &facts) != nil || facts.Scope != scope || facts.RequestID != id {
		return fail(502, "APPCENTER_INVALID_FACTS")
	}
	a.syncDynamicRegistries(facts)
	return facts, Result{Status: 200, RequestID: id}
}

func (a *AppCenter) OpenV2(ctx context.Context, token string, raw []byte) Result {
	id := ID()
	fail := func(status int, code string) Result { return appCenterError(status, code, id) }
	var request appCenterV2OpenRequest
	if appcenter.Decode(bytes.NewReader(raw), "open-v2", 4096, &request) != nil {
		return fail(400, "INVALID_APPCENTER_REQUEST")
	}
	out := a.GetV2(ctx, token)
	if out.Status != 200 {
		return out
	}
	id = out.RequestID
	var view struct {
		Scope appcenter.Scope `json:"scope"`
		Stale bool            `json:"stale"`
		Items []struct {
			CardKey     string              `json:"cardKey"`
			AppID       string              `json:"appId"`
			State       string              `json:"state"`
			OpenBinding *appCenterV2Binding `json:"openBinding"`
			Actions     []struct {
				Kind    string `json:"kind"`
				Enabled bool   `json:"enabled"`
			} `json:"actions"`
		} `json:"items"`
	}
	if json.Unmarshal(out.Data, &view) != nil {
		return fail(502, "APPCENTER_INVALID_FACTS")
	}
	for _, card := range view.Items {
		if card.CardKey != request.CardKey {
			continue
		}
		binding := card.OpenBinding
		if binding == nil || binding.BindingRevision != request.ExpectedBindingRevision {
			return fail(409, "APPCENTER_BINDING_CHANGED")
		}
		if view.Stale || card.State != "running" {
			return fail(409, "APPCENTER_OPEN_UNAVAILABLE")
		}
		enabled := false
		for _, action := range card.Actions {
			if action.Kind == "open" && action.Enabled {
				enabled = true
			}
		}
		if !enabled {
			return fail(403, "PERMISSION_DENIED")
		}
		if a.dashboards == nil {
			return fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
		}
		ctx, actor, auth := a.dashboards.begin(ctx, token)
		if auth.Status != 200 {
			return auth
		}
		if (appcenter.Scope{UserID: actor.UserID, OrganizationID: actor.OrganizationID, StationID: actor.StationID, AuthorizationEpoch: actor.AuthorizationEpoch}) != view.Scope {
			return fail(409, "APPCENTER_BINDING_CHANGED")
		}
		launch, err := a.dashboards.resolver.OpenChecked(ctx, actor, binding.InstallationID, func(actual dashboard.Binding) error {
			if actual.AppID != card.AppID || actual.AppVersion != binding.AppVersion || actual.InstallationID != binding.InstallationID || actual.InstallationRevision != binding.InstallationRevision || actual.ReleaseRevision != binding.ReleaseRevision || actual.ArtifactDigest != binding.ArtifactDigest {
				return errAppCenterBindingChanged
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, errAppCenterBindingChanged) {
				return fail(409, "APPCENTER_BINDING_CHANGED")
			}
			return dashboardError(err, id)
		}
		data, _ := json.Marshal(struct {
			SchemaVersion int             `json:"schemaVersion"`
			Transport     string          `json:"transport"`
			Opened        json.RawMessage `json:"opened"`
		}{2, "dashboard", dashboardOpened(actor, launch)})
		return Result{Status: 200, Data: data, RequestID: id}
	}
	return fail(409, "APPCENTER_BINDING_CHANGED")
}
