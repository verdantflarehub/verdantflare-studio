package appcenter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"
)

// Metadata is supplied by the platform's verified registry reader, never by
// the browser or a running App. EntryRevision binds the exact trusted material.
type Metadata struct {
	Display        *Display
	Ordering       *AppOrdering
	Entry          *Entry
	EntryRevision  string
	ArtifactDigest string
	Legacy         *LegacyBinding
	Preinstalled   bool
}
type Input struct {
	Facts    Facts
	Scope    Scope
	Now      time.Time
	Groups   []Group
	Metadata map[string]Metadata
	Sources  []Source
	// Manage reports the app:manage scope of the viewer. It only gates the
	// force_upgrade action; Core still decides every command.
	Manage bool
}

func Text(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
func Digest(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Sorting is platform presentation policy. It never participates in entry
// binding or action permissions, and is not exposed in the public View.
func orderingValue(ordering *AppOrdering) int {
	if ordering != nil && ordering.Order != nil {
		return *ordering.Order
	}
	return 1000
}
func catalogDisplay(f Fact) (Display, *string) {
	d, v, _, _, _ := catalogDetails(f)
	return d, v
}

func catalogDetails(f Fact) (Display, *string, *Helm, *int, bool) {
	d := Display{Name: f.AppID, GroupID: "other", ResourceTags: []ResourceTag{}}
	var data struct {
		Name           string   `json:"display_name"`
		Group          string   `json:"group_id"`
		Brand          string   `json:"brand"`
		Version        string   `json:"version"`
		SortOrder      *int     `json:"sort_order"`
		IconRef        string   `json:"icon_ref"`
		Description    string   `json:"description"`
		Models         []string `json:"models"`
		Capabilities   []string `json:"capabilities"`
		DisabledReason string   `json:"disabled_reason"`
		Helm           *struct {
			OCIRef           string `json:"oci_ref"`
			ChartName        string `json:"chart_name"`
			ChartVersion     string `json:"chart_version"`
			ManifestDigest   string `json:"manifest_digest"`
			PackageDigest    string `json:"package_digest"`
			PackageSizeBytes int64  `json:"package_size_bytes"`
			TargetNamespace  string `json:"target_namespace"`
			ReleaseName      string `json:"release_name"`
			ValuesSource     string `json:"values_source"`
		} `json:"helm"`
	}
	if json.Unmarshal(f.Catalog, &data) != nil || data.Name == "" {
		return d, nil, nil, nil, false
	}
	d.Name, d.GroupID, d.PublisherID = data.Name, data.Group, Text(data.Brand)
	hasMarketMeta := data.IconRef != "" || data.Description != "" || data.DisabledReason != "" || data.Helm != nil
	var helm *Helm
	if hasMarketMeta {
		d.Description = data.Description
		d.IconRef = Text(data.IconRef)
		d.DisabledReason = Text(data.DisabledReason)
		if data.Models != nil {
			models := slices.Clone(data.Models)
			d.Models = &models
		}
		if data.Capabilities != nil {
			caps := slices.Clone(data.Capabilities)
			d.Capabilities = &caps
		}
		if data.Helm != nil {
			helm = &Helm{
				OCIRef:           data.Helm.OCIRef,
				ChartName:        data.Helm.ChartName,
				ChartVersion:     data.Helm.ChartVersion,
				ManifestDigest:   data.Helm.ManifestDigest,
				PackageDigest:    data.Helm.PackageDigest,
				PackageSizeBytes: data.Helm.PackageSizeBytes,
				TargetNamespace:  data.Helm.TargetNamespace,
				ReleaseName:      data.Helm.ReleaseName,
				ValuesSource:     data.Helm.ValuesSource,
			}
		}
	}
	// An observation's labels are never an install candidate. The Core reader
	// emits registered catalog metadata only; it may still accompany an orphan.
	if f.Installation == nil && strings.HasPrefix(f.CardKey, "obs:") {
		return d, nil, helm, data.SortOrder, hasMarketMeta
	}
	return d, Text(data.Version), helm, data.SortOrder, hasMarketMeta
}
func action(kind string, enabled bool, reason string) Action {
	a := Action{ID: kind, Kind: kind, Enabled: enabled, Confirmation: "none"}
	if !enabled {
		a.ReasonCode = Text(reason)
	}
	switch kind {
	case "stop":
		a.Confirmation = "service-stop"
	case "restart":
		a.Confirmation = "service-restart"
	case "delete":
		a.Confirmation = "installation-delete"
	}
	return a
}
func IsConflictReason(code *string) bool {
	return code != nil && slices.Contains([]string{
		"WORKLOAD_BINDING_CONFLICT",
		"MULTIPLE_WORKLOAD_BINDINGS",
		"MULTIPLE_INSTALLATIONS",
		"FOREIGN_WORKLOAD",
		"OPERATION_CONFLICT",
		"BINDING_CONFLICT",
	}, *code)
}

func IsOperationActive(f Fact) bool {
	if f.Operation.CanRead && f.Operation.Status != nil && *f.Operation.Status != "succeeded" && *f.Operation.Status != "failed" {
		return true
	}
	return len(f.Lifecycle.Candidates) > 0 && slices.ContainsFunc(f.Lifecycle.Candidates, func(c Candidate) bool {
		return !c.Enabled && c.ReasonCode != nil && *c.ReasonCode == "OPERATION_IN_PROGRESS"
	})
}

// forceUpgrade projects the Core force_upgrade candidate (force-upgrade design
// 4.1 and 10.3). Every viewer sees why the upgrade is blocked; only a viewer
// with app:manage receives the action. Its preconditions match upgrade.
func forceUpgrade(f Fact, candidateVersion *string, denied string, manage bool) (*UpgradeBlocked, *Action) {
	for _, candidate := range f.Lifecycle.Candidates {
		force := candidate.ForceUpgradeFacts
		if candidate.Kind != "force_upgrade" || force == nil || candidate.AppVersion == "" || f.Installation == nil {
			continue
		}
		blocked := &UpgradeBlocked{ForceBasisOperationID: force.ForceBasisOperationID, FailedAt: force.FailedAt.UTC(), AppVersion: candidate.AppVersion, InFlight: force.InFlightCalls}
		if !manage {
			return blocked, nil
		}
		reason := denied
		if reason == "" && !candidate.Enabled {
			reason = "ACTION_UNSUPPORTED"
			if candidate.ReasonCode != nil {
				reason = *candidate.ReasonCode
			}
		}
		if reason == "" && (f.Installation.State != "installed" || candidateVersion == nil || *candidateVersion != candidate.AppVersion || f.Installation.AppVersion == candidate.AppVersion) {
			reason = "INSTALLATION_STATE_CONFLICT"
		}
		a := action("force_upgrade", reason == "", reason)
		return blocked, &a
	}
	return nil, nil
}
func state(f Fact) string {
	if IsConflictReason(f.Service.ReasonCode) {
		return "BINDING_CONFLICT"
	}
	if IsOperationActive(f) {
		return "OPERATION_IN_PROGRESS"
	}
	if f.Installation == nil {
		if f.Service.State == "unknown" {
			return "STATE_UNKNOWN"
		}
		if strings.HasPrefix(f.CardKey, "obs:") {
			return "OBSERVED_DEPLOYMENT"
		}
		return "NOT_INSTALLED"
	}
	switch f.Installation.State {
	case "pending":
		return "INSTALLATION_PENDING"
	case "failed":
		return "INSTALLATION_FAILED"
	case "removed":
		return "INSTALLATION_REMOVED"
	}
	switch f.Service.State {
	case "ready":
		return "READY"
	case "stopped":
		return "STOPPED"
	case "starting":
		return "STARTING"
	case "stopping":
		return "STOPPING"
	case "degraded":
		return "DEGRADED"
	case "absent":
		return "SERVICE_ABSENT"
	default:
		return "STATE_UNKNOWN"
	}
}
func unsafeReason(f Fact) string {
	if IsConflictReason(f.Service.ReasonCode) {
		return "BINDING_CONFLICT"
	}
	if f.Service.State == "unknown" {
		return "FACTS_UNAVAILABLE"
	}
	if IsOperationActive(f) {
		return "OPERATION_IN_PROGRESS"
	}
	return ""
}

// staticOpenReason ignores service observations and operations on purpose.
func staticOpenReason(f Fact) string {
	if IsConflictReason(f.Service.ReasonCode) {
		return "BINDING_CONFLICT"
	}
	return ""
}

func project(f Fact, meta Metadata, scope Scope, manage bool) Card {
	display, candidateVersion, helm, _, hasMarketMeta := catalogDetails(f)
	if meta.Display != nil {
		if hasMarketMeta {
			if len(meta.Display.ResourceTags) > 0 {
				display.ResourceTags = slices.Clone(meta.Display.ResourceTags)
			}
			if display.Description == "" {
				display.Description = meta.Display.Description
			}
			if display.IconRef == nil {
				display.IconRef = meta.Display.IconRef
			}
		} else {
			display = *meta.Display
		}
	}
	c := Card{CardKey: f.CardKey, AppID: f.AppID, Display: display, CandidateVersion: candidateVersion, Installation: f.Installation, Service: f.Service.Service, Operation: f.Operation, Entry: meta.Entry, StatusCode: state(f), PrimaryActionID: "detail", Preinstalled: meta.Preinstalled, Helm: helm, Actions: []Action{action("detail", true, ""), action("refresh", true, "")}}
	if f.Installation != nil {
		c.InstalledVersion = Text(f.Installation.AppVersion)
	}
	c.BindingRevision = Digest(struct {
		Scope                 Scope
		Key, App              string
		Installation          *Installation
		WorkloadUID           *string
		Policy, EntryRevision string
		Entry                 *Entry
	}{scope, f.CardKey, f.AppID, f.Installation, f.Service.WorkloadUID, f.Lifecycle.PolicyRevision, meta.EntryRevision, meta.Entry})
	denied := unsafeReason(f)
	if c.StatusCode == "BINDING_CONFLICT" || c.StatusCode == "STATE_UNKNOWN" {
		c.PrimaryActionID = "refresh"
	}
	if f.Operation.CanRead && f.Operation.OperationID != nil {
		c.Actions = append(c.Actions, action("progress", true, ""))
		if denied != "BINDING_CONFLICT" && (IsOperationActive(f) || (f.Installation != nil && f.Installation.State == "failed")) {
			c.PrimaryActionID = "progress"
		}
	}
	for _, candidate := range f.Lifecycle.Candidates {
		if !slices.Contains([]string{"install", "upgrade", "start", "stop", "restart", "delete"}, candidate.Kind) {
			continue
		}
		reason := denied
		if reason == "" && !candidate.Enabled {
			reason = "ACTION_UNSUPPORTED"
			if candidate.ReasonCode != nil {
				reason = *candidate.ReasonCode
			}
		}
		if reason == "" {
			if candidate.Kind == "install" {
				if f.Installation != nil || !strings.HasPrefix(f.CardKey, "catalog:") || f.Service.State != "absent" || candidateVersion == nil || *candidateVersion != candidate.AppVersion {
					reason = "INSTALLATION_STATE_CONFLICT"
				}
			} else if candidate.Kind == "upgrade" {
				if f.Installation == nil || f.Installation.State != "installed" || candidateVersion == nil || *candidateVersion != candidate.AppVersion || f.Installation.AppVersion == candidate.AppVersion {
					reason = "INSTALLATION_STATE_CONFLICT"
				}
			} else if f.Installation == nil || f.Installation.State != "installed" || f.Installation.AppVersion != candidate.AppVersion {
				reason = "INSTALLATION_STATE_CONFLICT"
			}
		}
		a := action(candidate.Kind, reason == "", reason)
		c.Actions = append(c.Actions, a)
		// Installation remains the primary intent even when admission denies it.
		// Keep the denial and its reason visible rather than falling back to detail.
		if (a.Kind == "install" && c.StatusCode == "NOT_INSTALLED") || (a.Enabled && a.Kind == "start" && c.StatusCode == "STOPPED") {
			c.PrimaryActionID = a.ID
		}
	}
	var force *Action
	c.UpgradeBlocked, force = forceUpgrade(f, candidateVersion, denied, manage)
	if force != nil {
		c.Actions = append(c.Actions, *force)
	}
	if meta.Entry != nil {
		e := meta.Entry
		// Opening depends only on static facts: permission, a confirmed
		// installation and a verified entry. Runtime state and pending
		// operations are shown in the App page, never used to refuse entry.
		reason := staticOpenReason(f)
		if reason == "" && (e.Availability != "available" || meta.EntryRevision == "") {
			reason = "ENTRY_UNAVAILABLE"
			if e.ReasonCode != nil {
				reason = *e.ReasonCode
			}
		}
		if reason == "" && (f.Installation == nil || f.Installation.State != "installed") && !(f.Installation == nil && strings.HasPrefix(f.CardKey, "obs:") && e.Transport == "legacy") {
			reason = "INSTALLATION_NOT_CONFIRMED"
		}
		a := action("open", reason == "", reason)
		a.EntryID = Text(e.EntryID)
		c.Actions = append(c.Actions, a)
		// Open stays enabled for a stopped App, but the directory keeps its
		// lifecycle action (such as start) as the primary intent.
		if a.Enabled && denied == "" && (!e.RequiresServiceReady || f.Service.State == "ready") {
			c.PrimaryActionID = a.ID
		}
	}
	return c
}

// Resolve is the only card/action rule projection. It accepts one validated
// scope and preserves partial observations instead of inventing ready states.
func Resolve(in Input) (View, error) {
	var empty View
	f := in.Facts
	if validate("facts", f) != nil || f.Scope != in.Scope || in.Now.IsZero() || f.GeneratedAt.After(in.Now.Add(2*time.Second)) {
		return empty, ErrInvalid
	}
	validUntil := f.GeneratedAt.Add(15 * time.Second)
	if !in.Now.Before(validUntil) {
		return empty, ErrUnavailable
	}
	sources := map[string]bool{}
	for _, s := range f.Sources {
		if sources[s.Source] {
			return empty, ErrInvalid
		}
		sources[s.Source] = true
		if s.Source != "observations" && s.ReasonCode != nil {
			return empty, ErrUnavailable
		}
	}
	for _, name := range []string{"catalog", "installations", "observations", "operations"} {
		if !sources[name] {
			return empty, ErrInvalid
		}
	}
	out := View{SchemaVersion: 1, RequestID: f.RequestID, Scope: f.Scope, GeneratedAt: in.Now.UTC(), ValidUntil: validUntil, Sources: append(slices.Clone(f.Sources), in.Sources...), Groups: slices.Clone(in.Groups), Items: []Card{}}
	if out.Groups == nil {
		out.Groups = []Group{}
	}
	seen := map[string]bool{}
	for _, item := range f.Items {
		isInst := strings.HasPrefix(item.CardKey, "installation:")
		isCat := strings.HasPrefix(item.CardKey, "catalog:")
		isObs := strings.HasPrefix(item.CardKey, "obs:")
		if seen[item.CardKey] || (!isInst && !isCat && !isObs) || isInst != (item.Installation != nil) {
			return empty, ErrInvalid
		}
		seen[item.CardKey] = true
		if isInst && item.CardKey != "installation:"+item.Installation.InstallationID {
			return empty, ErrInvalid
		}
		if isCat && item.CardKey != "catalog:"+item.AppID {
			return empty, ErrInvalid
		}
		if isObs && (item.Service.ObservationKey == nil || item.CardKey != *item.Service.ObservationKey || item.Service.WorkloadUID == nil) {
			return empty, ErrInvalid
		}
		if string(item.Catalog) != "null" {
			var catalog struct {
				AppID string `json:"app_id"`
			}
			if json.Unmarshal(item.Catalog, &catalog) != nil || catalog.AppID != item.AppID {
				return empty, ErrInvalid
			}
		}
		kinds := map[string]bool{}
		for _, c := range item.Lifecycle.Candidates {
			if kinds[c.Kind] {
				return empty, ErrInvalid
			}
			kinds[c.Kind] = true
		}
		if item.Service.State != "unknown" && !IsConflictReason(item.Service.ReasonCode) {
			at := item.Service.ObservedAt
			if at == nil || at.After(in.Now.Add(2*time.Second)) || !in.Now.Before(at.Add(15*time.Second)) {
				item.Service.State, item.Service.ReasonCode = "unknown", Text("OBSERVATION_EXPIRED")
			} else if at.Add(15 * time.Second).Before(out.ValidUntil) {
				out.ValidUntil = at.Add(15 * time.Second)
			}
		}
		_, hasMeta := in.Metadata[item.CardKey]
		_, _, _, _, hasMarketMeta := catalogDetails(item)
		card := project(item, in.Metadata[item.CardKey], f.Scope, in.Manage)
		if card.Service.State == "unknown" || IsConflictReason(card.Service.ReasonCode) || (!hasMeta && !hasMarketMeta) || (card.Entry != nil && card.Entry.Availability != "available") {
			out.Partial = true
		}
		out.Items = append(out.Items, card)
	}
	for _, source := range out.Sources {
		if source.ReasonCode != nil {
			out.Partial = true
		}
	}
	groupOrder := map[string]int{}
	for _, group := range out.Groups {
		if _, ok := groupOrder[group.ID]; ok {
			return empty, ErrInvalid
		}
		groupOrder[group.ID] = group.Order
	}
	sort.Slice(out.Groups, func(i, j int) bool {
		a, b := out.Groups[i], out.Groups[j]
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		return a.ID < b.ID
	})
	sort.Slice(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		order := func(id string) int {
			if n, ok := groupOrder[id]; ok {
				return n
			}
			return 1000001
		}
		if order(a.Display.GroupID) != order(b.Display.GroupID) {
			return order(a.Display.GroupID) < order(b.Display.GroupID)
		}
		if a.Display.GroupID != b.Display.GroupID {
			return a.Display.GroupID < b.Display.GroupID
		}
		ao := orderingValue(in.Metadata[a.CardKey].Ordering)
		bo := orderingValue(in.Metadata[b.CardKey].Ordering)
		if ao != bo {
			return ao < bo
		}
		if a.Display.Name != b.Display.Name {
			return a.Display.Name < b.Display.Name
		}
		return a.CardKey < b.CardKey
	})
	// Poll time is not a semantic revision. A status, binding or permission
	// change remains in the digest and immediately invalidates stale actions.
	copy := out
	copy.GeneratedAt = time.Time{}
	copy.ValidUntil = time.Time{}
	copy.RequestID = ""
	copy.Sources = slices.Clone(out.Sources)
	copy.Items = slices.Clone(out.Items)
	for i := range copy.Sources {
		copy.Sources[i].ObservedAt = nil
	}
	for i := range copy.Items {
		copy.Items[i].Service.ObservedAt = nil
		copy.Items[i].Operation.UpdatedAt = nil
	}
	out.Revision = Digest(copy)
	if validate("view", out) != nil {
		return empty, ErrInvalid
	}
	return out, nil
}
