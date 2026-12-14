package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"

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
	if scope != view.Scope || !canReadAppCenterV2(identity) {
		return appCenterError(403, "PERMISSION_DENIED", out.RequestID)
	}
	load := a.loadV2BindingFacts
	if isDashboardMember(identity) {
		load = a.station.fetchBindingFacts
	}
	installationFacts, result := load(ctx, token, out.RequestID, scope)
	if result.Status != 200 {
		return result
	}
	probeCtx := dashboard.WithProbeActor(ctx, actor, slices.Contains(identity.Roles, "admin"))
	registered := map[string]dashboard.RegisteredEntry{}
	if a.dashboards != nil {
		var err error
		registered, err = a.dashboards.source.RegisteredEntries(probeCtx, a.declarationsDir)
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
		if fact.AppID != appID || fact.Installation == nil || fact.Installation.State != "installed" || fact.Installation.AppVersion != version {
			continue
		}
		var entry dashboard.RegisteredEntry
		var exists bool
		if a.dashboards != nil && a.dashboards.source != nil {
			entry, exists = a.dashboards.source.ResolveInstalledEntry(probeCtx, registered, appID, version, true)
		} else {
			entry, exists = registered[appID+"@"+version]
		}
		if !exists || entry.Availability != "available" || entry.Revision == "" {
			continue
		}
		binding := appCenterV2Binding{InstallationID: fact.Installation.InstallationID, AppVersion: version, EntryID: "dashboard", Transport: "dashboard", InstallationRevision: fact.Installation.Revision, ReleaseRevision: entry.Revision, ArtifactDigest: entry.ArtifactDigest}
		binding.BindingRevision = appcenter.Digest([]any{scope, key, appID, binding})
		card["openBinding"], _ = json.Marshal(binding)
	}
	groups, ok := a.presentV2(ctx, installationFacts, facts, factsByApp, envelope["groups"], view.Items)
	if !ok {
		return appCenterError(502, "APPCENTER_INVALID_FACTS", out.RequestID)
	}
	envelope["groups"], _ = json.Marshal(groups)
	envelope["items"], _ = json.Marshal(view.Items)
	out.Data, _ = json.Marshal(envelope)
	if len(out.Data) > 4<<20 {
		return appCenterError(503, "APPCENTER_LIMIT_EXCEEDED", out.RequestID)
	}
	return out
}

// presentV2 merges catalog and presentation metadata into the Core v2 view:
// canonical group labels/order, card icon/description/publisher, and directory
// ordering. It never touches card revisions, actions, state or openBinding, so
// expectedRevision for Core commands stays exact. A missing or unreadable
// presentation registry degrades to catalog metadata instead of failing.
func (a *AppCenter) presentV2(ctx context.Context, all appcenter.Facts, byKey, byApp map[string][]appcenter.Fact, rawGroups json.RawMessage, items []map[string]json.RawMessage) ([]appcenter.Group, bool) {
	var upstream []appcenter.Group
	if len(rawGroups) > 0 && string(rawGroups) != "null" && json.Unmarshal(rawGroups, &upstream) != nil {
		return nil, false
	}
	presentationGroups, metadata, _, err := appcenter.LoadPresentation(ctx, a.presentationPath, all)
	if err != nil {
		presentationGroups, metadata = nil, map[string]appcenter.Metadata{}
	}
	presentationLabels := map[string]string{}
	for _, g := range presentationGroups {
		presentationLabels[g.ID] = g.Label
	}
	groups := []appcenter.Group{}
	groupOrder := map[string]int{}
	addGroup := func(g appcenter.Group) {
		if _, exists := groupOrder[g.ID]; exists {
			return
		}
		groupOrder[g.ID] = g.Order
		groups = append(groups, g)
	}
	for _, g := range upstream {
		if std, ok := appcenter.CanonicalGroups[g.ID]; ok {
			addGroup(std)
			continue
		}
		if g.Label == "" || g.Label == g.ID {
			if label := presentationLabels[g.ID]; label != "" {
				g.Label = label
			}
		}
		g.Order = appcenter.NonCanonicalGroupOrder(g.Order)
		addGroup(g)
	}
	type sortKey struct {
		group, name, key string
		order            int
	}
	keys := make([]sortKey, len(items))
	for i, card := range items {
		var key, appID string
		_ = json.Unmarshal(card["cardKey"], &key)
		_ = json.Unmarshal(card["appId"], &appID)
		var display map[string]json.RawMessage
		if card["display"] == nil || json.Unmarshal(card["display"], &display) != nil || display == nil {
			// Shape validation belongs to the contract; never invent a display.
			keys[i] = sortKey{key: key, order: 1000}
			continue
		}
		var name, groupID, description string
		var iconRef, publisherID *string
		_ = json.Unmarshal(display["name"], &name)
		_ = json.Unmarshal(display["groupId"], &groupID)
		_ = json.Unmarshal(display["description"], &description)
		_ = json.Unmarshal(display["iconRef"], &iconRef)
		_ = json.Unmarshal(display["publisherId"], &publisherID)
		// Installation facts carry the installed release; catalog facts the
		// listed one. Either supplies the same registered market copy.
		candidates := slices.Clone(byKey[key])
		for _, f := range byApp[appID] {
			if !slices.ContainsFunc(candidates, func(c appcenter.Fact) bool { return c.CardKey == f.CardKey }) {
				candidates = append(candidates, f)
			}
		}
		slices.SortStableFunc(candidates, func(x, y appcenter.Fact) int {
			return boolRank(x.Installation == nil) - boolRank(y.Installation == nil)
		})
		var descriptions, icons, publishers []string
		order := 1000
		ordered := false
		for _, f := range candidates {
			catalog, sortOrder, market := appcenter.CatalogV2Details(f)
			meta := metadata[f.CardKey]
			if market {
				descriptions = append(descriptions, catalog.Description)
				icons = append(icons, deref(catalog.IconRef))
			}
			publishers = append(publishers, deref(catalog.PublisherID))
			if meta.Display != nil {
				descriptions = append(descriptions, meta.Display.Description)
				icons = append(icons, deref(meta.Display.IconRef))
				publishers = append(publishers, deref(meta.Display.PublisherID))
			}
			if !ordered {
				// Hub sort_order is explicit catalog data even without market copy.
				if sortOrder != nil {
					order, ordered = *sortOrder, true
				} else if meta.Ordering != nil && meta.Ordering.Order != nil {
					order, ordered = *meta.Ordering.Order, true
				}
			}
		}
		if d := firstValid(descriptions, appcenter.ValidV2Description); d != "" {
			description = d
		}
		if publisherID == nil || *publisherID == "" {
			if p := firstValid(publishers, appcenter.ValidV2IconRef); p != "" {
				publisherID = &p
			}
		}
		iconRef = appcenter.ResolveIconRef(appID, publisherID, append([]string{deref(iconRef)}, icons...)...)
		display["description"], _ = json.Marshal(description)
		display["iconRef"], _ = json.Marshal(iconRef)
		display["publisherId"], _ = json.Marshal(publisherID)
		card["display"], _ = json.Marshal(display)
		if _, exists := groupOrder[groupID]; !exists && groupID != "" {
			if std, ok := appcenter.CanonicalGroups[groupID]; ok {
				addGroup(std)
			}
		}
		keys[i] = sortKey{group: groupID, name: name, key: key, order: order}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].Order != groups[j].Order {
			return groups[i].Order < groups[j].Order
		}
		return groups[i].ID < groups[j].ID
	})
	index := make([]int, len(items))
	for i := range index {
		index[i] = i
	}
	rank := func(id string) int {
		if n, ok := groupOrder[id]; ok {
			return n
		}
		return 1000001
	}
	sort.SliceStable(index, func(i, j int) bool {
		x, y := keys[index[i]], keys[index[j]]
		if rank(x.group) != rank(y.group) {
			return rank(x.group) < rank(y.group)
		}
		if x.group != y.group {
			return x.group < y.group
		}
		if x.order != y.order {
			return x.order < y.order
		}
		if x.name != y.name {
			return x.name < y.name
		}
		return x.key < y.key
	})
	sorted := make([]map[string]json.RawMessage, len(items))
	for i, n := range index {
		sorted[i] = items[n]
	}
	copy(items, sorted)
	return groups, true
}

// canReadAppCenterV2 admits administrators with app:read and same-organization
// native members to the read-only v2 view, events and open resolution. Members
// never gain lifecycle authority: Core projects canManage=false and rejects
// their commands. Dashboard sessions additionally check the content app list.
func canReadAppCenterV2(identity identityContext) bool {
	if slices.Contains(identity.Roles, "admin") {
		return slices.Contains(identity.Scopes, "app:read")
	}
	return isDashboardMember(identity)
}

func hasCatalogOCIRef(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var parsed struct {
		Helm *struct {
			OCIRef string `json:"oci_ref"`
		} `json:"helm"`
	}
	return json.Unmarshal(raw, &parsed) == nil && parsed.Helm != nil && strings.TrimSpace(parsed.Helm.OCIRef) != ""
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func firstValid(values []string, valid func(string) bool) string {
	for _, v := range values {
		if valid(v) {
			return v
		}
	}
	return ""
}

// Installation/registration facts are read directly, without invoking the old
// v1 card projection, presentation registry or legacy-adapter policy.
func (a *AppCenter) loadV2BindingFacts(ctx context.Context, token, id string, scope appcenter.Scope) (appcenter.Facts, Result) {
	facts, result := a.station.fetchBindingFacts(ctx, token, id, scope)
	if result.Status == 200 {
		a.syncDynamicRegistries(facts)
	}
	return facts, result
}
func (s *Station) fetchBindingFacts(ctx context.Context, token, id string, scope appcenter.Scope) (appcenter.Facts, Result) {
	var facts appcenter.Facts
	fail := func(status int, code string) (appcenter.Facts, Result) {
		return facts, appCenterError(status, code, id)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/appcenter/v1/facts", nil)
	if err != nil {
		return fail(503, "APPCENTER_DEPENDENCY_UNAVAILABLE")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Request-ID", id)
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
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
		if view.Stale || (card.State != "running" && card.State != "abnormal") {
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
		if !ctx.Value(dashboardCredentialsKey{}).(dashboardCredentials).admin && !memberContentApp(card.AppID) {
			return fail(403, "DASHBOARD_DENIED")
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
