package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// This exact compiled admission list excludes the artifact.import alias. A
// newly discovered tool never grants a desktop connection another operation.
var desktopVideoNames = []string{
	"video.cancel", "video.capabilities", "video.character_swap", "video.character_swap.generate",
	"video.character_swap.preview", "video.character_swap.result", "video.character_swap.status",
	"video.create", "video.depth", "video.depth.generate", "video.depth.preview", "video.depth.result",
	"video.depth.status", "video.generate", "video.h3.latent.upscale.generate", "video.h3.latent.upscale.preview",
	"video.h3.latent.upscale.result", "video.h3.latent.upscale.status", "video.import", "video.import_chunk",
	"video.import_commit", "video.import_prepare", "video.import_status", "video.interpolate",
	"video.interpolate.generate", "video.interpolate.preview", "video.interpolate.result", "video.interpolate.status",
	"video.list", "video.preflight", "video.rate_content", "video.regenerate_2k", "video.regenerate_2k.generate",
	"video.regenerate_2k.preview", "video.regenerate_2k.result", "video.regenerate_2k.status", "video.result",
	"video.sr", "video.sr.generate", "video.sr.preview", "video.sr.result", "video.sr.status", "video.status", "video.title_update",
}

type DesktopVideoPolicy struct{ Version, ToolsSHA256 string }

type DesktopVideo struct {
	gateway     *Gateway
	consumer    *desktopconnection.CredentialConsumer
	policy      DesktopVideoPolicy
	definitions map[string]ToolDefinition
	validators  map[string]*jsonschema.Schema
}

func videoToolAllowed(name string) bool {
	if legacyVideoImport(name) {
		return false
	}
	return pinnedVideoName(name)
}

func pinnedVideoName(name string) bool {
	if name == "video.budget" {
		return true
	}
	i := sort.SearchStrings(desktopVideoNames, name)
	return i < len(desktopVideoNames) && desktopVideoNames[i] == name
}

func videoDefinitions(r ServiceRegistration) ([]ToolDefinition, string, error) {
	if r.Domain != "video" || !versionPattern.MatchString(r.Version) || len(r.Tools) > 256 {
		return nil, "", project.ErrDependency
	}
	tools := make([]ToolDefinition, 0, len(desktopVideoNames))
	seen := map[string]bool{}
	for _, tool := range r.Tools {
		if seen[tool.Name] {
			return nil, "", project.ErrDependency
		}
		seen[tool.Name] = true
		if tool.Name == "video.budget" || !pinnedVideoName(tool.Name) {
			continue
		}
		if tool.InputSchema == nil {
			return nil, "", project.ErrDependency
		}
		raw, err := json.Marshal(tool)
		if err != nil {
			return nil, "", project.ErrDependency
		}
		var clone ToolDefinition
		if json.Unmarshal(raw, &clone) != nil {
			return nil, "", project.ErrDependency
		}
		tools = append(tools, clone)
	}
	// Historical pins include all three processing previews. The fixed-only
	// catalog omits the entire group. Imports predate both variants.
	if seen["video.import"] && !seen["video.depth.preview"] {
		return nil, "", project.ErrDependency
	}
	for _, name := range desktopVideoNames {
		required := !legacyVideoImport(name) || seen["video.import"]
		switch name {
		case "video.depth.preview", "video.interpolate.preview", "video.regenerate_2k.preview":
			required = seen["video.depth.preview"]
		}
		if seen[name] != required {
			return nil, "", project.ErrDependency
		}
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	raw, _ := json.Marshal(tools)
	sum := sha256.Sum256(raw)
	return tools, hex.EncodeToString(sum[:]), nil
}

func (g *Gateway) videoSnapshot() ServiceRegistration {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.services["video"]
}

func NewDesktopVideo(g *Gateway, c *desktopconnection.CredentialConsumer, policy DesktopVideoPolicy) (*DesktopVideo, error) {
	if g == nil || g.httpClient == nil || c == nil || !versionPattern.MatchString(policy.Version) || !projectTransferSHA(policy.ToolsSHA256) {
		return nil, project.ErrInvalid
	}
	r := g.videoSnapshot()
	tools, digest, err := pinnedMediaDefinitions(r, policy.ToolsSHA256, videoDefinitions)
	if err != nil || r.Version != policy.Version || digest != policy.ToolsSHA256 {
		return nil, project.ErrDependency
	}
	d := &DesktopVideo{g, c, policy, map[string]ToolDefinition{}, map[string]*jsonschema.Schema{}}
	for _, tool := range tools {
		if !videoToolAllowed(tool.Name) || !fixedVisualDefinition(tool) {
			continue
		}
		compiler := desktopSchemaCompiler()
		id := "vf://desktop-video/" + tool.Name
		if compiler.AddResource(id, tool.InputSchema) != nil {
			return nil, project.ErrDependency
		}
		compiled, err := compiler.Compile(id)
		if err != nil {
			return nil, project.ErrDependency
		}
		d.definitions[tool.Name], d.validators[tool.Name] = tool, compiled
	}
	return d, nil
}

func (d *DesktopVideo) current() error {
	r := d.gateway.videoSnapshot()
	_, digest, err := pinnedMediaDefinitions(r, d.policy.ToolsSHA256, videoDefinitions)
	if err != nil || r.Version != d.policy.Version || digest != d.policy.ToolsSHA256 {
		return project.ErrDependency
	}
	return nil
}

func (d *DesktopVideo) arguments(name string, raw []byte) (map[string]any, error) {
	args, err := desktopMediaArguments(d.definitions, d.validators, name, raw)
	if err == nil && !validVideoArguments(name, args) {
		return nil, project.ErrInvalid
	}
	return args, err
}

func desktopMediaArguments(definitions map[string]ToolDefinition, validators map[string]*jsonschema.Schema, name string, raw []byte) (map[string]any, error) {
	validator, ok := validators[name]
	if !ok {
		return nil, project.ErrForbidden
	}
	b, err := strictjson.ReadValue(bytes.NewReader(raw), 5<<20)
	if err != nil {
		return nil, project.ErrInvalid
	}
	var args map[string]any
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	if decoder.Decode(&args) != nil || args == nil || validator.Validate(args) != nil || !pinnedBudgetTarget(definitions, name, args) {
		return nil, project.ErrInvalid
	}
	properties, ok := definitions[name].InputSchema["properties"].(map[string]any)
	if !ok {
		return nil, project.ErrDependency
	}
	for key := range args {
		if _, ok := properties[key]; !ok {
			return nil, project.ErrInvalid
		}
	}
	return args, nil
}

func (d *DesktopVideo) identity(ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error) {
	a, err := desktopRequestIdentity(d.consumer, ctx, resolve, first)
	if err != nil {
		return nil, err
	}
	if a.ScopeID() != desktopconnection.WorkBuddyVideoScope && a.ScopeID() != desktopconnection.WorkBuddyMediaScope {
		return nil, project.ErrForbidden
	}
	return a, nil
}

func (d *DesktopVideo) Tools(ctx context.Context, resolve DesktopArtifactIdentity) ([]ToolDefinition, error) {
	a, err := d.identity(ctx, resolve, nil)
	if err != nil {
		return nil, err
	}
	if err = d.current(); err != nil {
		return nil, err
	}
	tools := make([]ToolDefinition, 0, len(desktopVideoNames))
	for _, name := range pinnedMediaNames(d.definitions) {
		raw, _ := json.Marshal(d.definitions[name])
		var clone ToolDefinition
		_ = json.Unmarshal(raw, &clone)
		tools = append(tools, clone)
	}
	if _, err = d.identity(ctx, resolve, a); err != nil {
		return nil, err
	}
	if err = d.current(); err != nil {
		return nil, err
	}
	return tools, nil
}

func (d *DesktopVideo) Call(ctx context.Context, resolve DesktopArtifactIdentity, name string, raw []byte) (any, int, error) {
	args, err := d.arguments(name, raw)
	if err != nil {
		return nil, 400, err
	}
	a, err := d.identity(ctx, resolve, nil)
	if err != nil {
		return nil, 403, err
	}
	if err = d.current(); err != nil {
		return nil, 503, err
	}
	token := d.gateway.resolveToken("video")
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return nil, 503, project.ErrDependency
	}
	p := a.Principal()
	value, status, err := d.gateway.callPinned(ctx, name, args, map[string]string{
		"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID,
	}, d.policy.Version, imageDefinitionSHA(d.definitions[name]))
	if _, authErr := d.identity(ctx, resolve, a); authErr != nil {
		return nil, 403, authErr
	}
	if currentErr := d.current(); currentErr != nil {
		return nil, 503, currentErr
	}
	if err != nil {
		return nil, status, err
	}
	if status != 200 {
		return nil, status, project.ErrDependency
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, 502, project.ErrDependency
	}
	if _, err = decodeDesktopImageResult(encoded); err != nil {
		return nil, 502, project.ErrDependency
	}
	if name == "video.capabilities" {
		value, err = projectDesktopVideoCapabilities(encoded)
		if err != nil {
			return nil, 502, err
		}
		return value, 200, nil
	}
	return json.RawMessage(encoded), 200, nil
}
