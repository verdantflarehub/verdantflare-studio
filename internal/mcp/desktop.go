package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

var desktopDomainNames = map[string][]string{
	"project":  {"project.commit", "project.commit_status", "project.list", "project.open", "project.use_asset"},
	"world":    {"world.commit_status", "world.get", "world.list", "world.register"},
	"artifact": {"artifact.read", "artifact.write"},
}

// The complete Project service directory is opt-in through its controlled pin.
// Earlier profiles retain their original five tools even with this pin.
var desktopProjectNames = []string{
	"project.commit", "project.commit_status", "project.create", "project.delete",
	"project.lifecycle_status", "project.list", "project.open", "project.restore",
	"project.review_append", "project.review_open", "project.review_status",
	"project.thumbnail", "project.use_asset",
}

// A separate exact pin is required to enable production collaboration.
// Never replace the old name sets or expand them based on discovery alone.
func productionNames(extra ...string) []string {
	names := append([]string(nil), desktopProjectNames...)
	names = append(names, "project.crew_task", "project.crew_task_list", "project.crew_task_opinions")
	names = append(names, extra...)
	sort.Strings(names)
	return names
}

// Keep the previous rewrite-only extension independently pinned. A studio
// without a text provider can still import fixed character references.
var (
	desktopProductionNames     = productionNames("project.drama_rewrite")
	desktopCharacterNames      = productionNames("project.character_import")
	desktopFullProductionNames = productionNames("project.character_import", "project.drama_rewrite")
)

// DesktopDomainPolicy is controlled release configuration, never host input.
type DesktopDomainPolicy struct{ Version, ToolsSHA256 string }
type DesktopPolicy struct{ Project, World, Artifact DesktopDomainPolicy }

type desktopSchemaRegexp struct{ *regexp2.Regexp }

func (r desktopSchemaRegexp) MatchString(s string) bool {
	ok, e := r.Regexp.MatchString(s)
	return e == nil && ok
}
func desktopSchemaCompiler() *jsonschema.Compiler {
	c := jsonschema.NewCompiler()
	c.UseLoader(desktopImageNoLoader{})
	c.AssertFormat()
	// Original service schemas use ECMA look-aheads for safe relative paths.
	// Keep their semantics; do not delete patterns to fit Go's RE2 engine.
	c.UseRegexpEngine(func(pattern string) (jsonschema.Regexp, error) {
		r, e := regexp2.Compile(pattern, regexp2.ECMAScript)
		if e != nil {
			return nil, e
		}
		r.MatchTimeout = 100 * time.Millisecond
		return desktopSchemaRegexp{r}, nil
	})
	return c
}

// Desktop is the business-only workbuddy-b01-v1 directory and dispatcher. It
// neither mounts routes nor uses the legacy management/default-project path.
type Desktop struct {
	gateway     *Gateway
	consumer    *desktopconnection.CredentialConsumer
	artifact    *DesktopArtifact
	image       *DesktopImage
	policy      DesktopPolicy
	definitions map[string]ToolDefinition
	validators  map[string]*jsonschema.Schema
	video       *DesktopVideo
	audio       *DesktopAudio
	blender     *DesktopBlender
}

func (d *Desktop) StationID() string                                         { return d.consumer.StationID() }
func (d *Desktop) PublicOrigin() string                                      { return d.consumer.PublicOrigin() }
func (d *Desktop) CredentialConsumer() *desktopconnection.CredentialConsumer { return d.consumer }
func (d *Desktop) Resolve(ctx context.Context, token, connectionID, requestID string) (*desktopconnection.CredentialAuthorization, error) {
	return d.consumer.Resolve(ctx, token, connectionID, requestID)
}

func desktopDefinitions(r ServiceRegistration, domain string) ([]ToolDefinition, string, error) {
	names, ok := desktopDomainNames[domain]
	if !ok {
		return nil, "", project.ErrDependency
	}
	return desktopNamedDefinitions(r, domain, names)
}

func desktopPinnedDefinitions(r ServiceRegistration, domain string, pin DesktopDomainPolicy) ([]ToolDefinition, string, error) {
	base, ok := desktopDomainNames[domain]
	if !ok {
		return nil, "", project.ErrDependency
	}
	profiles := [][]string{base}
	switch domain {
	case "artifact":
		profiles = append(profiles, []string{"artifact.lookup", "artifact.read", "artifact.write"})
	case "project":
		// Keep historical digests verifiable without exposing the retired preview.
		for _, names := range [][]string{desktopProjectNames, desktopProductionNames, desktopCharacterNames, desktopFullProductionNames} {
			profiles = append(profiles, names, slices.DeleteFunc(slices.Clone(names), projectPreviewTool))
		}
	}
	for _, names := range profiles {
		tools, hash, err := desktopNamedDefinitions(r, domain, names)
		if err != nil {
			continue
		}
		if hash == pin.ToolsSHA256 {
			return tools, hash, nil
		}
		expanded, digest, err := withBudgetDefinition(r, tools)
		if err == nil && digest == pin.ToolsSHA256 {
			return expanded, digest, nil
		}
	}
	return nil, "", project.ErrDependency
}

func desktopNamedDefinitions(r ServiceRegistration, domain string, names []string) ([]ToolDefinition, string, error) {
	if r.Domain != domain || !versionPattern.MatchString(r.Version) || len(r.Tools) > 256 {
		return nil, "", project.ErrDependency
	}
	tools := make([]ToolDefinition, 0, len(names))
	seen := map[string]bool{}
	for _, tool := range r.Tools {
		if seen[tool.Name] {
			return nil, "", project.ErrDependency
		}
		seen[tool.Name] = true
		i := sort.SearchStrings(names, tool.Name)
		if i == len(names) || names[i] != tool.Name {
			continue
		}
		if tool.Description == "" || tool.InputSchema == nil {
			return nil, "", project.ErrDependency
		}
		b, e := json.Marshal(tool)
		if e != nil {
			return nil, "", project.ErrDependency
		}
		var clone ToolDefinition
		if json.Unmarshal(b, &clone) != nil {
			return nil, "", project.ErrDependency
		}
		tools = append(tools, clone)
	}
	if len(tools) != len(names) {
		return nil, "", project.ErrDependency
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	b, _ := json.Marshal(tools)
	h := sha256.Sum256(b)
	return tools, hex.EncodeToString(h[:]), nil
}

func (d *Desktop) policies() map[string]DesktopDomainPolicy {
	return map[string]DesktopDomainPolicy{"project": d.policy.Project, "world": d.policy.World, "artifact": d.policy.Artifact}
}
func (g *Gateway) desktopSnapshot() map[string]ServiceRegistration {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := map[string]ServiceRegistration{}
	for domain := range desktopDomainNames {
		out[domain] = g.services[domain]
	}
	return out
}

func NewDesktop(g *Gateway, c *desktopconnection.CredentialConsumer, a *DesktopArtifact, image *DesktopImage, p DesktopPolicy) (*Desktop, error) {
	if g == nil || g.httpClient == nil || c == nil || a == nil || a.gateway != g || a.registry == nil || image == nil || image.gateway != g || image.consumer != c {
		return nil, project.ErrInvalid
	}
	if e := desktopContentReady(g); e != nil {
		return nil, e
	}
	d := &Desktop{gateway: g, consumer: c, artifact: a, image: image, policy: p, definitions: map[string]ToolDefinition{}, validators: map[string]*jsonschema.Schema{}}
	registrations := g.desktopSnapshot()
	for domain, pin := range d.policies() {
		if !versionPattern.MatchString(pin.Version) || !projectTransferSHA(pin.ToolsSHA256) {
			return nil, project.ErrInvalid
		}
		r := registrations[domain]
		tools, hash, e := desktopPinnedDefinitions(r, domain, pin)
		if e != nil || r.Version != pin.Version || hash != pin.ToolsSHA256 {
			return nil, project.ErrDependency
		}
		for _, tool := range tools {
			if domain == "artifact" {
				limitDesktopDraftMedia(&tool)
			}
			compiler := desktopSchemaCompiler()
			id := "vf://desktop/" + tool.Name
			if compiler.AddResource(id, tool.InputSchema) != nil {
				return nil, project.ErrDependency
			}
			compiled, e := compiler.Compile(id)
			if e != nil {
				return nil, project.ErrDependency
			}
			d.definitions[tool.Name], d.validators[tool.Name] = tool, compiled
		}
	}
	if e := image.current(); e != nil {
		return nil, e
	}
	return d, nil
}

// The new profile composes the existing business tools with a separately pinned
// Video consumer. Existing B01 credentials keep the original exact directory.
func NewDesktopWithVideo(g *Gateway, c *desktopconnection.CredentialConsumer, a *DesktopArtifact, image *DesktopImage, p DesktopPolicy, video *DesktopVideo) (*Desktop, error) {
	if video == nil || video.gateway != g || video.consumer != c {
		return nil, project.ErrInvalid
	}
	d, err := NewDesktop(g, c, a, image, p)
	if err != nil {
		return nil, err
	}
	if err = video.current(); err != nil {
		return nil, err
	}
	d.video = video
	return d, nil
}

func (d *Desktop) scopeID() string {
	if d.audio != nil {
		return desktopconnection.WorkBuddyMediaScope
	}
	if d.video != nil {
		return desktopconnection.WorkBuddyVideoScope
	}
	return desktopconnection.WorkBuddyImageScope
}

func (d *Desktop) current() error {
	if e := desktopContentReady(d.gateway); e != nil {
		return e
	}
	registrations := d.gateway.desktopSnapshot()
	for domain, pin := range d.policies() {
		r := registrations[domain]
		_, hash, e := desktopPinnedDefinitions(r, domain, pin)
		if e != nil || r.Version != pin.Version || hash != pin.ToolsSHA256 {
			return project.ErrDependency
		}
	}
	if err := d.image.current(); err != nil {
		return err
	}
	if d.audio != nil {
		if err := d.audio.current(); err != nil {
			return err
		}
	}
	if d.video != nil {
		return d.video.current()
	}
	return nil
}

func desktopContentReady(g *Gateway) error {
	// WorkBuddy's approved ordinary-member path uses the independent services.
	// Legacy management clients retain their own compatibility in Gateway.
	if os.Getenv("STUDIO_CONTENT_SERVICE_MODE") != "split" {
		return project.ErrDependency
	}
	for _, domain := range []string{"project", "world", "artifact"} {
		token := g.resolveToken(domain)
		if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
			return project.ErrDependency
		}
	}
	return nil
}

// Check performs a fresh identity and complete directory check for protocol
// operations as well as calls. It never turns a previous Resolve into a cache.
func (d *Desktop) Check(ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error) {
	a, e := d.image.identity(ctx, resolve, first)
	if e != nil {
		return nil, e
	}
	if a.ScopeID() != d.scopeID() {
		return nil, project.ErrForbidden
	}
	if e = d.artifact.registry.CheckRequest(ctx, a); e != nil {
		return nil, e
	}
	if e = d.current(); e != nil {
		return nil, e
	}
	return a, nil
}
func (d *Desktop) Tools(ctx context.Context, resolve DesktopArtifactIdentity) ([]ToolDefinition, error) {
	a, e := d.Check(ctx, resolve, nil)
	if e != nil {
		return nil, e
	}
	tools, e := d.image.Tools(ctx, resolve)
	if e != nil {
		return nil, e
	}
	if d.video != nil {
		videoTools, err := d.video.Tools(ctx, resolve)
		if err != nil {
			return nil, err
		}
		tools = append(tools, videoTools...)
	}
	if d.audio != nil {
		audioTools, err := d.audio.Tools(ctx, resolve)
		if err != nil {
			return nil, err
		}
		tools = append(tools, audioTools...)
	}
	if d.blender != nil {
		tools = append(tools, d.blender.Tools()...)
	}
	for _, tool := range d.definitions {
		if !d.admitted(tool.Name) {
			continue
		}
		b, _ := json.Marshal(tool)
		var clone ToolDefinition
		_ = json.Unmarshal(b, &clone)
		tools = append(tools, clone)
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	if _, e = d.Check(ctx, resolve, a); e != nil {
		return nil, e
	}
	return PublicTools(tools), nil
}

func (d *Desktop) arguments(name string, raw []byte) (map[string]any, error) {
	validator, ok := d.validators[name]
	if !ok || !d.admitted(name) {
		return nil, project.ErrForbidden
	}
	b, e := strictjson.ReadValue(bytes.NewReader(raw), 5<<20)
	if e != nil {
		return nil, project.ErrInvalid
	}
	var args map[string]any
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	if decoder.Decode(&args) != nil || args == nil || validator.Validate(args) != nil {
		return nil, project.ErrInvalid
	}
	if !validProjectArguments(name, args) {
		return nil, project.ErrInvalid
	}
	if strings.HasSuffix(name, ".budget") {
		target, _ := args["tool"].(string)
		values, _ := args["arguments"].(map[string]any)
		if len(args) != 2 || values == nil {
			return nil, project.ErrInvalid
		}
		if name == "project.budget" {
			target = registeredBusinessName(target)
		}
		if photoCraftImageTarget(name, target) && !pinnedBudgetTarget(d.definitions, name, args) {
			return nil, project.ErrForbidden
		}
		if target == name || !(strings.HasPrefix(target, strings.TrimSuffix(name, "budget")) || tryonImageTarget(name, target) || photoCraftImageTarget(name, target)) || !d.admitted(target) {
			return nil, project.ErrForbidden
		}
	}
	return args, nil
}

func (d *Desktop) admitted(name string) bool {
	if projectPreviewTool(name) {
		return false
	}
	if tool, ok := d.definitions[name]; !ok || strings.HasPrefix(name, "project.") && !fixedBusinessDefinition(tool) {
		return false
	}
	if name == "project.budget" || !strings.HasPrefix(name, "project.") || d.audio != nil {
		return true
	}
	names := desktopDomainNames["project"]
	i := sort.SearchStrings(names, name)
	return i < len(names) && names[i] == name
}

func (d *Desktop) Call(ctx context.Context, resolve DesktopArtifactIdentity, name string, raw []byte) (any, int, error) {
	if !PublicTool(name) {
		return nil, 404, ErrBudgetTargetNotFound
	}
	// Exact admission precedes all business dispatch. Image owns its original
	// signature checks; all other tools use the approved original JSON Schema.
	var args map[string]any
	var e error
	if imageToolAllowed(name) {
		_, e = d.image.arguments(name, raw)
	} else if d.blender != nil && blenderToolAllowed(name) {
		_, e = d.blender.arguments(name, raw)
	} else if d.audio != nil && audioToolAllowed(name) {
		_, e = d.audio.arguments(name, raw)
	} else if d.video != nil && videoToolAllowed(name) {
		_, e = d.video.arguments(name, raw)
	} else {
		args, e = d.arguments(name, raw)
	}
	if e != nil {
		return nil, 400, e
	}
	a, e := d.Check(ctx, resolve, nil)
	if e != nil {
		return nil, 403, e
	}
	var value any
	status := 200
	switch {
	case d.blender != nil && blenderToolAllowed(name):
		value, status, e = d.blender.Call(ctx, resolve, name, raw)
	case d.audio != nil && audioToolAllowed(name):
		value, status, e = d.audio.Call(ctx, resolve, name, raw)
	case d.video != nil && videoToolAllowed(name):
		value, status, e = d.video.Call(ctx, resolve, name, raw)
	case imageToolAllowed(name):
		value, status, e = d.image.Call(ctx, resolve, name, raw)
	case strings.HasPrefix(name, "artifact.") && name != "artifact.budget":
		var business any
		business, e = d.artifact.Tool(ctx, a, name, raw)
		businessError := e != nil
		if businessError {
			_, code := desktopArtifactHTTPError(e)
			business = map[string]string{"code": code, "message": "Artifact request failed", "request_id": a.Principal().RequestID}
			e = nil
		}
		if e == nil {
			b, encodeErr := json.Marshal(business)
			if encodeErr != nil {
				e = project.ErrDependency
			} else {
				value = map[string]any{"content": []map[string]string{{"type": "text", "text": string(b)}}, "structuredContent": json.RawMessage(b), "isError": businessError}
			}
		}
	default:
		domain := strings.SplitN(name, ".", 2)[0]
		pin := d.policies()[domain]
		p := a.Principal()
		if name == "artifact.budget" {
			value, status, e = d.artifact.quote(ctx, a, args, pin.Version, imageDefinitionSHA(d.definitions[name]))
		} else {
			value, status, e = d.gateway.callPinned(ctx, name, args, map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}, pin.Version, imageDefinitionSHA(d.definitions[name]))
		}
		if e == nil {
			b, encodeErr := json.Marshal(value)
			if encodeErr != nil {
				e = project.ErrDependency
			} else if _, decodeErr := decodeDesktopImageResult(b); decodeErr != nil {
				e = project.ErrDependency
			}
		}
	}
	// Also recheck failures: no hidden retry or re-dispatch after a side effect.
	if _, authErr := d.Check(ctx, resolve, a); authErr != nil {
		return nil, 403, authErr
	}
	if e != nil {
		return nil, status, e
	}
	if status < 200 || status >= 500 {
		return nil, 502, project.ErrDependency
	}
	return value, status, nil
}
