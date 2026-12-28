package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
	clientv3 "go.etcd.io/etcd/client/v3"
)

const ServicesPrefix = "/verdantflare/mcp/services/"
const DefaultTimeout = 30 * time.Second

// Image face fusion is synchronous and defaults to a 150-second execution
// window. Keep this exception local to that tool and honor request cancellation.
const ImageFaceSwapTimeout = 3 * time.Minute

// Image long-poll wait (image.wait and optional wait_seconds on create/edit/inpaint)
// caps server-side wait at 120 seconds; allow headroom for transport and serialization.
const ImageWaitTimeout = 3 * time.Minute

type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}
type ServiceRegistration struct {
	Domain              string           `json:"domain"`
	AppID               string           `json:"app_id,omitempty"`
	AppIDCamel          string           `json:"appId,omitempty"`
	InstallationID      string           `json:"installation_id,omitempty"`
	InstallationIDCamel string           `json:"installationId,omitempty"`
	Endpoint            string           `json:"endpoint"`
	HealthEndpoint      string           `json:"health_endpoint"`
	Version             string           `json:"version"`
	UpdatedAt           string           `json:"updated_at"`
	Tools               []ToolDefinition `json:"tools"`
}

// ErrAppStopped is returned when the owning application has desired_state=stopped.
var ErrAppStopped = errors.New("APP_STOPPED")

type Gateway struct {
	client               *clientv3.Client
	httpClient           *http.Client
	mu                   sync.RWMutex
	services             map[string]ServiceRegistration
	installedFacts       map[string]InstalledAppFact
	knownReleaseApps     map[string]bool
	knownReleaseServices map[string]string
	knownDeclaredOwners  map[string]string
	knownExplicitApps    map[string]bool
	stoppedApps          map[string]bool
	toolTombstones       map[string]string
	watchLostAt          time.Time
	staleTTL             time.Duration
	now                  func() time.Time
	diagnosticLogger     *slog.Logger
}

// SetAppDesiredState updates the gateway's stop gate for appID.
func (g *Gateway) SetAppDesiredState(appID, desiredState string) {
	if g == nil || appID == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stoppedApps == nil {
		g.stoppedApps = map[string]bool{}
	}
	if desiredState == "stopped" {
		g.stoppedApps[appID] = true
	} else {
		delete(g.stoppedApps, appID)
	}
}

// IsAppStopped reports whether appID is excluded from active routing due to desired_state=stopped.
func (g *Gateway) IsAppStopped(appID string) bool {
	if g == nil || appID == "" {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.stoppedApps[appID] || g.installedFacts[appID].DesiredState == "stopped"
}

// RecordToolOwnership records a tombstone mapping toolName -> appID so stopped apps
// still return APP_STOPPED even after their Pod/etcd registration disappears.
func (g *Gateway) RecordToolOwnership(toolName, appID string) {
	if g == nil || toolName == "" || appID == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.toolTombstones == nil {
		g.toolTombstones = map[string]string{}
	}
	g.toolTombstones[toolName] = appID
}

func NewGateway(endpoints []string) (*Gateway, error) {
	config, e := registryClientConfig(endpoints, os.Getenv)
	if e != nil {
		return nil, e
	}
	cli, e := clientv3.New(config)
	if e != nil {
		return nil, errors.New("invalid registry configuration")
	}
	return NewGatewayWithClient(cli), nil
}
func NewGatewayWithClient(cli *clientv3.Client) *Gateway {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Gateway{client: cli, httpClient: &http.Client{Transport: transport, Timeout: 120 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, services: map[string]ServiceRegistration{}}
}

var domainPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
var toolPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
var versionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+.*$`)

func endpointValid(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}
func validRegistration(key string, r ServiceRegistration) bool {
	// Release-bound apps (e.g. world-mcp registering world.reconstruct) include
	// explicit appId + installationId; final tool eligibility is always enforced
	// by the three-way intersection in resolveToolTableLocked.
	releaseBound := r.resolvedInstallationID() != "" && (strings.TrimSpace(r.AppID) != "" || strings.TrimSpace(r.AppIDCamel) != "")
	return validRegistrationForKey(key, r, releaseBound)
}
func (g *Gateway) snapshot(ctx context.Context) (int64, error) {
	resp, e := g.client.Get(ctx, ServicesPrefix, clientv3.WithPrefix())
	if e != nil {
		return 0, e
	}
	next := map[string]ServiceRegistration{}
	for _, kv := range resp.Kvs {
		var r ServiceRegistration
		if json.Unmarshal(kv.Value, &r) == nil && validRegistration(string(kv.Key), r) {
			next[r.Domain] = r
		}
	}
	g.mu.Lock()
	g.services = next
	g.clearWatchLostLocked()
	g.mu.Unlock()
	return resp.Header.Revision, nil
}
func (g *Gateway) StartDiscovery(ctx context.Context) error {
	if g.client == nil {
		return errors.New("registry unavailable")
	}
	initial, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rev, e := g.snapshot(initial)
	if e != nil {
		return errors.New("registry unavailable")
	}
	go g.watch(ctx, rev+1)
	return nil
}
func (g *Gateway) watch(ctx context.Context, revision int64) {
	for ctx.Err() == nil {
		watchCtx, cancel := context.WithCancel(ctx)
		stream := g.client.Watch(watchCtx, ServicesPrefix, clientv3.WithPrefix(), clientv3.WithRev(revision))
		for response := range stream {
			if response.Err() != nil || response.Canceled {
				break
			}
			for _, event := range response.Events {
				key := string(event.Kv.Key)
				domain := strings.TrimPrefix(key, ServicesPrefix)
				g.mu.Lock()
				if event.Type == clientv3.EventTypeDelete {
					delete(g.services, domain)
				} else {
					var r ServiceRegistration
					if json.Unmarshal(event.Kv.Value, &r) == nil && validRegistration(key, r) {
						g.services[domain] = r
					} else {
						delete(g.services, domain)
					}
				}
				g.mu.Unlock()
			}
			revision = response.Header.Revision + 1
		}
		cancel()
		// Keep the last complete tool table while watch is disconnected up to
		// the registration lease TTL; never reset watchLostAt across retries.
		g.mu.Lock()
		g.markWatchLostLocked()
		g.mu.Unlock()
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			snapshotCtx, stop := context.WithTimeout(ctx, 5*time.Second)
			rev, e := g.snapshot(snapshotCtx)
			stop()
			if e == nil {
				revision = rev + 1
				break
			}
		}
	}
}
func Managed(name string) bool {
	domain := strings.SplitN(name, ".", 2)[0]
	return mediaBudgetTool(name) || domain == "project" || domain == "world" || domain == "artifact" || domain == "speech"
}
func (g *Gateway) ListTools() []ToolDefinition {
	g.mu.Lock()
	routes := g.resolveToolTableLocked()
	out := make([]ToolDefinition, 0, len(routes))
	for _, route := range routes {
		tool := route.tool
		if publicTelaTool(tool.Name) {
			tool = telaDefinition(tool)
		}
		tool.InputSchema = explicitComposedObjectDefault(tool.InputSchema)
		if hint := generatedMediaHint(tool.Name); hint != "" {
			tool.Description = hint + " " + tool.Description
		}
		if archiveGuidanceDomain(route.service.Domain) {
			tool.Description += "\n\n" + projectArchiveToolHint
		}
		out = append(out, tool)
	}
	g.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ServiceEndpoint returns only endpoints from the validated discovery snapshot.
// Instance aliases are resolved by the application, never by caller-supplied URLs.
func (g *Gateway) ServiceEndpoint(domain string) (string, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	r, ok := g.services[domain]
	return r.Endpoint, ok
}
func (g *Gateway) CallTool(ctx context.Context, name string, args map[string]any, headers map[string]string) (any, int, error) {
	if Managed(name) || videoOperatorTool(name) || HasMediaScope(name, args) || photoDomainTool(name) {
		return nil, 403, errors.New("verified identity required")
	}
	return g.call(ctx, name, args, headers)
}

// videoOperatorPrefixes lists the video-operator domains. Their engines reject
// any call whose X-Project-Id differs from the project_id argument, so the
// Studio default project must never be substituted for them.
var videoOperatorPrefixes = []string{"tela.", "videoh3.", "h3charswap.", "h3motion.", "videolipsync."}

// videoOperatorSubmitTools create GPU tasks and require a verified write grant
// on the requested project before the engine sees the request.
var videoOperatorSubmitTools = map[string]bool{
	"videoh3.generate": true, "videoh3.regenerate2k": true, "videoh3.interpolate": true, "videoh3.depth": true,
	"tela.render": true, "h3charswap.swap": true, "h3motion.transfer": true, "videolipsync.sync": true,
}

func videoOperatorTool(name string) bool {
	for _, prefix := range videoOperatorPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// videoOperatorProject resolves the engine project scope from the tool
// arguments. Submit tools must name a project the caller can write; other
// tools forward the named project (or the caller header) and leave read ACLs
// to the engine. It never falls back to the Studio default project.
func (g *Gateway) videoOperatorProject(ctx context.Context, name string, args map[string]any, p project.Principal, projectHeader string) (string, int, error) {
	raw, present := args["project_id"]
	id, _ := raw.(string)
	if !present && !videoOperatorSubmitTools[name] {
		return projectHeader, http.StatusOK, nil
	}
	if !project.ValidID(id) || (projectHeader != "" && projectHeader != id) {
		return "", http.StatusBadRequest, errors.New("project scope mismatch")
	}
	if !videoOperatorSubmitTools[name] {
		return id, http.StatusOK, nil
	}
	return g.writableProject(ctx, p, id)
}

// writableProject checks the current grant without creating a revision.
func (g *Gateway) writableProject(ctx context.Context, p project.Principal, id string) (string, int, error) {
	snapshot, err := g.projectWriteSnapshot(ctx, p, id)
	if err != nil {
		switch {
		case errors.Is(err, project.ErrForbidden):
			return "", http.StatusForbidden, err
		case errors.Is(err, project.ErrNotReady):
			return "", http.StatusConflict, err
		default:
			return "", http.StatusServiceUnavailable, err
		}
	}
	return snapshot.ProjectID, http.StatusOK, nil
}

type projectAdminKey struct{}

func needsProjectAuthority(name string) bool {
	switch name {
	case "project.budget", "project.list", "project.open", "project.create", "project.delete", "project.restore", "project.lifecycle_status":
		return true
	}
	return false
}

// Bind an administrator decision to a single freshly verified caller and request.
// Opaque device credentials never carry administrative roles.
func WithProjectAuthority(ctx context.Context, p project.Principal, admin bool) context.Context {
	if !admin {
		p = project.Principal{}
	}
	return context.WithValue(ctx, projectAdminKey{}, p)
}

// These receipts are checked against the project supplied by the caller.
// A task lookup without a project resolves its scope at the owning service.
func usesReceiptProject(name string, args map[string]any) bool {
	switch {
	case photoDomainTool(name), name == "image.import", name == "image.result", musicTaskRead(name):
		return true
	case name == "video.preflight", shotDeliveryTool(name):
		return hasVideoField(args, "project_id")
	case name == "image.wait", name == "image.status" && args["task_id"] != nil:
		return true
	case name == "image.status" && args["idempotency_key"] != nil,
		name == "video.status" && hasVideoField(args, "idempotency_key"):
		// Submission recovery uses the original project, never the default.
		return true
	case name == "video.status", videoFileTool(name):
		return videoResultTask(args) != ""
	}
	return false
}

func (g *Gateway) CallVerified(ctx context.Context, name string, args map[string]any, p project.Principal, projectHeader string) (any, int, error) {
	if !p.Valid() {
		return nil, 403, errors.New("verified identity required")
	}
	if privateTelaTool(name) {
		return nil, 404, errors.New("tool not registered")
	}
	// Native desktop calls can enter here without going through the HTTP
	// envelope checks. Reject controls before project or media lookups.
	if field := BudgetControlField(name, args); field != "" {
		return nil, 400, UnsupportedControl(field)
	}
	args = canonicalBudgetArgs(name, args)
	if !validProjectArguments(name, args) {
		return nil, 400, errors.New("invalid project media arguments")
	}
	if !validWorldMediaArguments(name, args) {
		return nil, 400, errors.New("invalid World media arguments")
	}
	if !validSpeechArguments(name, args) {
		return nil, 400, errors.New("invalid Speech media arguments")
	}
	if legacyMusicImport(name) || legacyVideoImport(name) || legacyImageImport(name) {
		return nil, 404, errors.New("tool not registered")
	}
	if !validImageArguments(name, args) {
		return nil, 400, errors.New("invalid Image media arguments")
	}
	if !validVideoArguments(name, args) {
		return nil, 400, errors.New("invalid Video media arguments")
	}
	if !validMusicArguments(name, args) {
		return nil, 400, errors.New("invalid Music media arguments")
	}
	if !validPhotoArguments(name, args) {
		return nil, 400, errors.New("invalid photo media arguments")
	}
	if publicTelaTool(name) && !validTelaArguments(name, args) {
		return nil, 400, errors.New("invalid Tela arguments")
	}
	projectID := projectHeader
	if name == "artifact.budget" {
		return g.callArtifactBudget(ctx, p, args, projectHeader)
	}
	if isMediaArtifactCall(name, args) {
		return g.callMediaArtifact(ctx, p, name, args, projectHeader, nil)
	}
	if name == "project.creation_space" {
		if !validCreationSpaceArguments(name, args, projectHeader) {
			return nil, http.StatusBadRequest, errors.New("invalid creation space request")
		}
	} else if HasMediaScope(name, args) {
		if projectHeader != "" || !validPersonalMediaCall(name, args) {
			return nil, http.StatusBadRequest, errors.New("invalid personal media scope")
		}
		// An explicit personal request must never enter the legacy project fallback.
		projectID = ""
	} else if name == "music.audio.bind" {
		value, ok := args["project_id"].(string)
		if !ok || !project.ValidID(value) || (projectHeader != "" && projectHeader != value) {
			return nil, 400, project.ErrInvalid
		}
		projectID = value
	} else if videoOperatorTool(name) && !operatorBudgetTool(name) {
		id, status, err := g.videoOperatorProject(ctx, name, args, p, projectHeader)
		if err != nil {
			return nil, status, err
		}
		projectID = id
	} else if mediaBudgetTool(name) || name == "world.budget" {
		// Keep the supplied scope until both routes are resolved from one snapshot.
		projectID = projectHeader
	} else if usesReceiptProject(name, args) {
		if pid, exists := args["project_id"]; exists {
			value, ok := pid.(string)
			if !ok || !project.ValidID(value) || projectHeader != "" && projectHeader != value {
				return nil, 400, project.ErrInvalid
			}
			projectID = value
		}
	} else if name == "speech.budget" {
		// Scope follows the quoted operation, but only the read-only budget
		// endpoint is dispatched. Never flatten or execute the nested arguments.
		var err error
		projectID, err = speechBudgetProject(args, projectHeader)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
	} else if strings.HasPrefix(name, "speech.") {
		projectID = ""
		if name != "speech.capabilities" {
			value, ok := args["project_id"].(string)
			_, hasProject := args["project_id"]
			if name == "speech.list" && !hasProject {
				// List supports the verified subject's tasks without a project filter.
				// A header alone must not silently introduce a different filter.
				if projectHeader != "" {
					return nil, 400, errors.New("unexpected project scope")
				}
			} else if !ok || !project.ValidID(value) || (projectHeader != "" && projectHeader != value) {
				return nil, 400, errors.New("project scope mismatch")
			} else {
				projectID = value
			}
		} else if projectHeader != "" {
			return nil, 400, errors.New("unexpected project scope")
		}
	} else if Managed(name) {
		if strings.HasPrefix(name, "artifact.") {
			projectID = ""
			if name == "artifact.write" {
				if source, ok := args["source"].(map[string]any); ok {
					projectID, _ = source["project_id"].(string)
					if draft, ok := source["world_draft_id"].(string); ok && args["mode"] == "prepare" {
						if projectHeader != "" || projectID != "" {
							return nil, 400, project.ErrInvalid
						}
						return g.callDraftArtifact(ctx, p, project.Access{WorldDraftID: draft}, nil, name, args, "", "")
					}
				}
			}
			if name == "artifact.read" {
				var access project.Access
				var ref project.ContentRef
				if _, ok := args["access"]; !ok {
					return nil, 403, project.ErrForbidden
				}
				if decodeReadScope(args["access"], &access) != nil || decodeReadScope(args["content_ref"], &ref) != nil || (projectHeader != "" && projectHeader != access.ProjectID) {
					return nil, 400, project.ErrInvalid
				}
				if access.WorldDraftID != "" && access.ProjectID == "" {
					return g.callDraftArtifact(ctx, p, access, &ref, name, args, "", "")
				}
				if status, err := g.checkReadAccess(ctx, p, access, ref); err != nil {
					return nil, status, err
				}
				projectID = access.ProjectID
			}
			if name != "artifact.import" && projectHeader != "" && (projectID == "" || projectID != projectHeader) {
				return nil, 400, errors.New("project scope mismatch")
			}
		}
		if name == "artifact.write" && args["mode"] == "text" && args["mime"] == "application/json" {
			raw, _ := args["text"].(string)
			bound, err := g.bindVoiceDraft(ctx, p, nil, nil, projectID, "application/json", raw)
			if err != nil {
				status, _ := desktopArtifactHTTPError(err)
				return nil, status, err
			}
			if bound != raw {
				copyArgs := make(map[string]any, len(args))
				for k, v := range args {
					copyArgs[k] = v
				}
				copyArgs["text"] = bound
				args = copyArgs
			}
		}
		key := ""
		nestedReview := name == "project.review_open" || name == "project.review_append"
		if name == "artifact.import" {
			key = "project_id"
		} else if nestedReview {
			locator, ok := args["target_locator"].(map[string]any)
			value, valid := locator["project_id"].(string)
			_, topLevel := args["project_id"]
			if !ok || !valid || locator["kind"] != "project" || !project.ValidID(value) || topLevel || (projectHeader != "" && projectHeader != value) {
				return nil, 400, errors.New("project scope mismatch")
			}
			projectID = value
		} else if strings.HasPrefix(name, "project.") && name != "project.create" && name != "project.list" {
			key = "project_id"
		}
		if name == "world.register" {
			if draft, exists := args["source_draft_id"]; exists {
				id, ok := draft.(string)
				_, hasProject := args["source_project_id"]
				if !ok || !project.ValidID(id) || hasProject || projectHeader != "" {
					return nil, 400, errors.New("invalid World draft source scope")
				}
				projectID = ""
			} else {
				key = "source_project_id"
			}
		}
		if key != "" {
			value, ok := args[key].(string)
			if !ok || !project.ValidID(value) || (projectHeader != "" && projectHeader != value) {
				return nil, 400, errors.New("project scope mismatch")
			}
			projectID = value
			if name == "artifact.import" {
				if status, err := g.checkImport(ctx, p, value, args, false); err != nil {
					return nil, status, err
				}
			}
		} else if !nestedReview && name != "artifact.read" && name != "artifact.write" && projectHeader != "" {
			return nil, 400, errors.New("unexpected project scope")
		}
	} else if projectID == "" && ctx.Value(siteOAuthKey{}) == nil {
		projectID = "prj_studio_default"
	}
	headers := map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID, "X-Project-Id": projectID}
	if needsProjectAuthority(name) && ctx.Value(projectAdminKey{}) == p {
		headers["X-VF-Group-Admin"] = "1"
	}
	return g.call(ctx, name, args, headers)
}
func (g *Gateway) call(ctx context.Context, name string, args map[string]any, headers map[string]string) (any, int, error) {
	return g.callVersion(ctx, name, args, headers, "")
}
func (g *Gateway) callVersion(ctx context.Context, name string, args map[string]any, headers map[string]string, expectedVersion string) (any, int, error) {
	return g.callPinned(ctx, name, args, headers, expectedVersion, "")
}
func (g *Gateway) callPinned(ctx context.Context, name string, args map[string]any, headers map[string]string, expectedVersion, expectedDefinition string) (any, int, error) {
	return g.callPinnedCredential(ctx, name, args, headers, expectedVersion, expectedDefinition, "")
}

// credential is supplied only by the verified multi-domain Music consumer.
// It is never taken from tool parameters or caller headers.
func (g *Gateway) callPinnedCredential(ctx context.Context, name string, args map[string]any, headers map[string]string, expectedVersion, expectedDefinition, credential string) (any, int, error) {
	if field := BudgetControlField(name, args); field != "" {
		return nil, 400, UnsupportedControl(field)
	}
	args = canonicalBudgetArgs(name, args)
	if !validCreationSpaceArguments(name, args, headers["X-Project-Id"]) {
		return nil, 400, errors.New("invalid creation space request")
	}
	if !validProjectArguments(name, args) {
		return nil, 400, errors.New("invalid project media arguments")
	}
	if !validWorldMediaArguments(name, args) {
		return nil, 400, errors.New("invalid World media arguments")
	}
	if !validSpeechArguments(name, args) {
		return nil, 400, errors.New("invalid Speech media arguments")
	}
	if legacyMusicImport(name) || legacyVideoImport(name) || legacyImageImport(name) {
		return nil, 404, errors.New("tool not registered")
	}
	if !validImageArguments(name, args) {
		return nil, 400, errors.New("invalid Image media arguments")
	}
	if !validVideoArguments(name, args) {
		return nil, 400, errors.New("invalid Video media arguments")
	}
	if !validMusicArguments(name, args) {
		return nil, 400, errors.New("invalid Music media arguments")
	}
	if !validPhotoArguments(name, args) {
		return nil, 400, errors.New("invalid photo media arguments")
	}
	if publicTelaTool(name) && !validTelaArguments(name, args) {
		return nil, 400, errors.New("invalid Tela arguments")
	}
	if !toolPattern.MatchString(name) {
		return nil, 400, errors.New("invalid tool name")
	}
	domain := strings.SplitN(name, ".", 2)[0]
	g.mu.Lock()
	routes := g.resolveToolTableLocked()
	route, ok := routes[name]
	ownerAppID := ""
	if ok {
		ownerAppID = route.service.AppID
		if ownerAppID == "" {
			ownerAppID = route.service.AppIDCamel
		}
		if ownerAppID == "" {
			ownerAppID = route.ownerKey
		}
	} else if g.toolTombstones != nil {
		ownerAppID = g.toolTombstones[name]
	}
	if ownerAppID == "" {
		ownerAppID = g.knownDeclaredOwners[name]
	}
	stopped := ownerAppID != "" && (g.stoppedApps[ownerAppID] || g.installedFacts[ownerAppID].DesiredState == "stopped")
	g.mu.Unlock()
	if stopped {
		return nil, 409, ErrAppStopped
	}
	if !ok {
		return nil, 404, errors.New("tool not registered")
	}
	svc := route.service
	if !validVideoProject(route.tool, args, headers["X-Project-Id"]) {
		return nil, 400, project.ErrInvalid
	}
	var steps tryonSteps
	originalTarget, _ := args["tool"].(string)
	if tryonImageTarget(name, originalTarget) {
		if expectedVersion != "" && svc.Version != expectedVersion || expectedDefinition != "" && imageDefinitionSHA(route.tool) != expectedDefinition {
			return nil, 409, project.ErrInvalid
		}
		edit, exists := routes["image.edit"]
		if !exists || edit.ownerKey != route.ownerKey || edit.service.Endpoint != svc.Endpoint {
			return nil, 404, project.ErrNotFound
		}
		resolved, code, err := g.resolveTryonSteps(ctx, routes, args, headers)
		if err != nil {
			return nil, code, err
		}
		steps = resolved
		args = steps.edit()
	}
	if name == "artifact.budget" || name == "speech.budget" {
		target, _ := args["tool"].(string)
		op, exists := routes[target]
		if !exists || target == name || !strings.HasPrefix(target, domain+".") || op.ownerKey != route.ownerKey || op.service.Endpoint != svc.Endpoint {
			return nil, 404, project.ErrNotFound
		}
	}
	if name == "world.budget" {
		pid, status, err := worldBudgetProject(routes, route, args, headers["X-Project-Id"])
		if err != nil {
			return nil, status, err
		}
		if headers == nil {
			return nil, 403, project.ErrForbidden
		}
		headers["X-Project-Id"] = pid
	} else if mediaBudgetTool(name) {
		pid, status, err := mediaBudgetProject(routes, route, name, args, headers["X-Project-Id"])
		if err != nil {
			return nil, status, err
		}
		if headers == nil {
			return nil, 403, project.ErrForbidden
		}
		if operatorBudgetTool(name) && pid != "" {
			target, _ := args["tool"].(string)
			if !videoOperatorTool(target) || videoOperatorSubmitTools[target] {
				caller := project.Principal{SubjectID: headers["X-User-Id"], OrganizationID: headers["X-Organization-Id"], RequestID: headers["X-Request-Id"]}
				if !caller.Valid() {
					return nil, 403, project.ErrForbidden
				}
				if code, err := g.budgetWriteAccess(ctx, caller, pid); err != nil {
					return nil, code, err
				}
			}
		}
		headers["X-Project-Id"] = pid
	}
	personal := HasMediaScope(name, args)
	if personal && expectedDefinition != "" {
		return nil, http.StatusForbidden, errors.New("personal media unavailable on pinned clients")
	}
	// Check the definition from this dispatch, not an earlier tools/list.
	if personal && !declaresPersonalScope(route.tool.InputSchema, args) {
		return nil, http.StatusConflict, errors.New("personal media scope not supported")
	}
	if expectedVersion != "" && svc.Version != expectedVersion {
		return nil, 409, errors.New("approved service version changed")
	}
	if expectedDefinition != "" && imageDefinitionSHA(route.tool) != expectedDefinition {
		return nil, 409, errors.New("approved tool schema changed")
	}
	if !endpointValid(svc.Endpoint) {
		return nil, 503, errors.New("invalid registered endpoint")
	}
	token := g.resolveToken(route.ownerKey)
	if token == "" && route.ownerKey != domain {
		token = g.resolveToken(domain)
	}
	if credential != "" {
		token = credential
	}
	if expectedDefinition != "" && (len(token) < 32 || strings.ContainsAny(token, " \t\r\n")) {
		return nil, 503, errors.New("internal service credential unavailable")
	}
	if (Managed(name) || personal || photoDomainTool(name)) && token == "" {
		return nil, 503, errors.New("internal service credential unavailable")
	}
	payload := map[string]any{"jsonrpc": "2.0", "id": headers["X-Request-Id"], "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}
	b, e := json.Marshal(payload)
	if e != nil || len(b) > 5<<20 {
		return nil, 400, errors.New("invalid tool arguments")
	}
	req, e := http.NewRequestWithContext(ctx, "POST", svc.Endpoint, bytes.NewReader(b))
	if e != nil {
		return nil, 503, errors.New("service unavailable")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if strings.HasPrefix(name, "artifact.") {
		req.Header.Set("X-Studio-Client", "1")
	}
	if photoCraftImageTarget(name, originalTarget) {
		req.Header.Set("X-PhotoCraft-Version", routes[originalTarget].service.Version)
	}
	// MCP calls must never expose or forward X-VF-Include-NSFW.
	req.Header.Del("X-VF-Include-NSFW")
	if needsProjectAuthority(name) && headers["X-VF-Group-Admin"] == "1" {
		req.Header.Set("X-VF-Group-Admin", "1")
	}
	for _, key := range []string{"X-User-Id", "X-Organization-Id", "X-Project-Id", "X-World-Draft-Id", "X-Request-Id"} {
		if headers[key] != "" {
			req.Header.Set(key, headers[key])
		}
	}
	if name == "project.review_open" || name == "project.review_append" || name == "project.review_status" ||
		name == "world.review_open" || name == "world.review_append" || name == "world.review_status" {
		// MCP is always an agent channel, including callers with valid user
		// identity. Never forward a caller-supplied interactive origin.
		req.Header.Set("X-Review-Origin", "agent")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := g.httpClient
	if name == "music.generate" || name == "music3.generate" || name == "acestep.generate" || name == "uvr5.separate" || name == "rvc.convert" || name == "yue2.generate" || name == "worldmirror.reconstruct" || name == "world3dgs.reconstruct" || name == "worlddlss5.enhance" || name == "videolipsync.sync" || name == "tela.render" || name == "h3charswap.swap" || name == "h3motion.transfer" || name == "videoh3.generate" || name == "videoh3.regenerate2k" || name == "videoh3.interpolate" || name == "videoh3.depth" {
		copy := *client
		copy.Timeout = MusicGenerateTimeout
		client = &copy
	} else if name == "image.faceswap" || name == "facefusion.swap" {
		copy := *client
		copy.Timeout = ImageFaceSwapTimeout
		client = &copy
	} else if name == "image.wait" || name == "image.create" || name == "image.generate" || name == "image.edit" || name == "image.inpaint" || name == "image.upscale" || name == "imagesr.upscale" || name == "imagemoss.generate" || name == "indextts2.synthesize" || name == "cosyvoice3.synthesize" {
		copy := *client
		copy.Timeout = ImageWaitTimeout
		client = &copy
	}
	if expectedDefinition != "" {
		copy := *client
		copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &copy
	}
	started := time.Now()
	fail := func(message, stage, reason string, status int) (any, int, error) {
		g.recordCallFailure(ctx, headers["X-Request-Id"], name, stage, reason, status, started)
		return nil, 502, errors.New(message)
	}
	resp, e := client.Do(req)
	if e != nil {
		return fail("downstream unavailable", "transport", transportFailureReason(e), 0)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fail("downstream redirect rejected", "protocol", "redirect", resp.StatusCode)
	}
	responseLimit := 12 << 20
	if domain == "artifact" {
		// A 1 MiB UTF-8 text can require six bytes per escaped character,
		// and MCP carries both structuredContent and its text fallback.
		responseLimit = 16 << 20
	}
	b, e = io.ReadAll(io.LimitReader(resp.Body, int64(responseLimit)+1))
	if e != nil {
		return fail("invalid downstream response", "read", transportFailureReason(e), resp.StatusCode)
	}
	if len(b) > responseLimit {
		return fail("invalid downstream response", "read", "response_too_large", resp.StatusCode)
	}
	if target, _ := args["tool"].(string); strings.HasSuffix(name, ".budget") && !BudgetReplyFor(b, target) {
		return fail("invalid budget response", "protocol", "invalid_receipt", resp.StatusCode)
	}
	if publicTelaTool(name) {
		out, ok := telaResult(b, args, headers["X-Project-Id"], headers["X-Request-Id"], resp.StatusCode)
		if !ok {
			return fail("invalid Tela response", "protocol", "invalid_receipt", resp.StatusCode)
		}
		return out, resp.StatusCode, nil
	}
	if domain == "tryon" && resp.StatusCode != http.StatusOK {
		return fail("invalid TryOn response", "protocol", "invalid_status", resp.StatusCode)
	}
	mediaTool := businessMediaTool(name)
	if !strings.HasSuffix(name, ".budget") && (expectedDefinition != "" || domain == "speech" || mediaTool) {
		if _, err := strictjson.ReadValue(bytes.NewReader(b), int64(responseLimit)); err != nil {
			return fail("invalid downstream response", "protocol", "invalid_json", resp.StatusCode)
		}
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(b, &envelope) != nil {
		if Managed(name) || expectedVersion != "" || mediaTool {
			return fail("invalid downstream response", "protocol", "invalid_json", resp.StatusCode)
		}
		return map[string]any{"content": []map[string]string{{"type": "text", "text": string(b)}}}, resp.StatusCode, nil
	}
	if failure, ok := envelope["error"]; ok && string(failure) != "null" {
		return fail("downstream protocol error", "protocol", "rpc_error", resp.StatusCode)
	}
	if result, ok := envelope["result"]; ok {
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			result = g.projectOperatorCapabilities(name, result)
			if operatorBudgetTool(name) {
				result = operatorBudgetResult(result)
			}
		}
		if Managed(name) || expectedVersion != "" || photoDomainTool(name) {
			var version, id string
			if json.Unmarshal(envelope["jsonrpc"], &version) != nil || version != "2.0" || json.Unmarshal(envelope["id"], &id) != nil || id != headers["X-Request-Id"] {
				return fail("downstream response identity mismatch", "protocol", "identity_mismatch", resp.StatusCode)
			}
		}
		if steps.Edits != 0 {
			if resp.StatusCode != http.StatusOK {
				return nil, 503, project.ErrDependency
			}
			total := steps.total(originalTarget, result)
			if total == nil {
				return nil, 503, project.ErrDependency
			}
			return total, 200, nil
		}
		if name == "project.creation_space" {
			out, ok := creationSpaceReply(result, headers["X-Request-Id"], resp.StatusCode)
			raw, err := json.Marshal(out)
			if !ok || err != nil {
				return fail("invalid creation space response", "protocol", "invalid_receipt", resp.StatusCode)
			}
			return json.RawMessage(raw), resp.StatusCode, nil
		}
		if imageReceiptTool(name) {
			projected, ok := imageReadResult(name, args, headers["X-Project-Id"], result)
			if !ok {
				return fail("invalid Image response", "protocol", "invalid_receipt", resp.StatusCode)
			}
			return projected, resp.StatusCode, nil
		}
		if videoReadTool(name) {
			projected, ok := videoReadResult(name, args, headers["X-Project-Id"], result)
			if !ok {
				return fail("invalid Video response", "protocol", "invalid_receipt", resp.StatusCode)
			}
			return projected, resp.StatusCode, nil
		}
		if domain == "speech" {
			projected, ok := speechResult(name, args, result)
			if !ok {
				return fail("invalid Speech response", "protocol", "invalid_receipt", resp.StatusCode)
			}
			return projected, resp.StatusCode, nil
		}
		if mediaTool {
			if domain == "tryon" {
				out, ok := tryonReply(result, name, args, headers["X-Project-Id"])
				if !ok {
					return fail("invalid TryOn response", "protocol", "invalid_receipt", resp.StatusCode)
				}
				return out, resp.StatusCode, nil
			}
			projected, ok := businessMediaReply(result, name, args)
			if domain == "photocraft" && ok {
				ok = photoScopeMatches(projected, headers["X-Project-Id"], resp.StatusCode)
			}
			if !ok || operatorTaskTool(name) && !operatorReceiptMatches(projected, args, headers["X-Project-Id"], resp.StatusCode) ||
				musicTaskRead(name) && !musicReadMatches(name, projected, args, headers["X-Project-Id"]) {
				return fail("invalid media response", "protocol", "invalid_receipt", resp.StatusCode)
			}
			if Managed(name) || expectedVersion != "" || musicTool(name) {
				raw, err := json.Marshal(projected)
				if err != nil {
					return fail("invalid media response", "protocol", "invalid_receipt", resp.StatusCode)
				}
				return json.RawMessage(raw), resp.StatusCode, nil
			}
			return projected, resp.StatusCode, nil
		}
		if Managed(name) || expectedVersion != "" {
			// Preserve opaque extension numbers and nulls exactly through the
			// relay instead of rounding them through float64.
			return result, resp.StatusCode, nil
		}
		var out any
		_ = json.Unmarshal(result, &out)
		return out, resp.StatusCode, nil
	}
	if Managed(name) || expectedVersion != "" || mediaTool {
		return fail("invalid downstream response", "protocol", "invalid_envelope", resp.StatusCode)
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out, resp.StatusCode, nil
}
func (g *Gateway) resolveToken(domain string) string {
	if domain == "world-mcp" {
		for _, key := range []string{"STUDIO_WORLD_MCP_SERVICE_TOKEN", "STUDIO_APP_WORLD_MCP_TOKEN", "STUDIO_WORLD_MCP_TOKEN", "WORLD_MCP_BEARER_TOKEN"} {
			if v := strings.TrimSpace(os.Getenv(key)); v != "" {
				return v
			}
		}
		return ""
	}
	if domain == "speech" {
		return strings.TrimSpace(os.Getenv("STUDIO_SPEECH_TOKEN"))
	}
	if domain == "project" || domain == "world" {
		projectToken := os.Getenv("STUDIO_PROJECT_SERVICE_TOKEN")
		switch os.Getenv("STUDIO_CONTENT_SERVICE_MODE") {
		case "", "legacy":
			return projectToken
		case "split":
			worldToken := os.Getenv("STUDIO_WORLD_SERVICE_TOKEN")
			if len(projectToken) < 32 || len(worldToken) < 32 || strings.ContainsAny(projectToken+worldToken, " \t\r\n") || projectToken == worldToken {
				return ""
			}
			if domain == "world" {
				return worldToken
			}
			return projectToken
		default:
			return ""
		}
	}
	if domain == "artifact" {
		return os.Getenv("STUDIO_ARTIFACT_SERVICE_TOKEN")
	}
	for _, key := range []string{"STUDIO_" + strings.ToUpper(domain) + "_TOKEN", strings.ToUpper(domain) + "_MCP_BEARER_TOKEN", "INTERNAL_SERVICE_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}
func (g *Gateway) Client() *clientv3.Client { return g.client }
func (g *Gateway) Close() error {
	if g.client != nil {
		return g.client.Close()
	}
	return nil
}
