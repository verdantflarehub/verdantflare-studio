package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

var desktopImageNames = []string{"image.cancel", "image.capabilities", "image.create", "image.edit", "image.faceswap", "image.import", "image.import_chunk", "image.import_commit", "image.import_delete", "image.import_prepare", "image.import_status", "image.inpaint", "image.list", "image.rate_content", "image.result", "image.status"}

// These tools participate only in a new fixed-reference release pin.
var fixedImageNames = []string{"image.archive_for_video", "image.create_set", "image.faceswap_status", "image.upscale", "image.wait"}

// DesktopImagePolicy is controlled release configuration, never request input.
// ToolsSHA256 binds the sorted exact Image definitions (description and schema).
type DesktopImagePolicy struct{ Version, ToolsSHA256 string }
type DesktopImage struct {
	gateway     *Gateway
	consumer    *desktopconnection.CredentialConsumer
	policy      DesktopImagePolicy
	definitions map[string]ToolDefinition
	validators  map[string]*jsonschema.Schema
}
type desktopImageNoLoader struct{}

func (desktopImageNoLoader) Load(string) (any, error) {
	return nil, errors.New("external schema resource forbidden")
}

func imageToolAllowed(name string) bool {
	return !legacyImageImport(name) && pinnedImageName(name)
}
func pinnedImageName(name string) bool {
	if name == "image.budget" || slices.Contains(fixedImageNames, name) {
		return true
	}
	i := sort.SearchStrings(desktopImageNames, name)
	return i < len(desktopImageNames) && desktopImageNames[i] == name
}
func imageDefinitionSHA(tool ToolDefinition) string {
	raw, e := json.Marshal(tool)
	if e != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func imageDefinitions(r ServiceRegistration) ([]ToolDefinition, string, error) {
	if r.Domain != "image" || !versionPattern.MatchString(r.Version) || len(r.Tools) > 128 {
		return nil, "", project.ErrDependency
	}
	tools := make([]ToolDefinition, 0, len(desktopImageNames))
	seen := map[string]bool{}
	legacy := slices.ContainsFunc(r.Tools, func(t ToolDefinition) bool { return t.Name == "image.import_prepare" })
	for _, t := range r.Tools {
		if seen[t.Name] {
			return nil, "", project.ErrDependency
		}
		seen[t.Name] = true
		if t.Name == "image.budget" || !pinnedImageName(t.Name) || legacy && slices.Contains(fixedImageNames, t.Name) {
			continue
		}
		if t.Description == "" || t.InputSchema == nil {
			return nil, "", project.ErrDependency
		}
		// Copy every nested map; the compiler and directory callers cannot mutate
		// the registry's live definitions or this component's frozen snapshot.
		raw, e := json.Marshal(t)
		if e != nil {
			return nil, "", project.ErrDependency
		}
		var clone ToolDefinition
		if json.Unmarshal(raw, &clone) != nil {
			return nil, "", project.ErrDependency
		}
		tools = append(tools, clone)
	}
	// An old pin includes all four retired chunk tools. A fixed pin includes none.
	for _, name := range desktopImageNames {
		if seen[name] != (!legacyImageImport(name) || seen["image.import_prepare"]) {
			return nil, "", project.ErrDependency
		}
	}
	if !legacy {
		for _, name := range fixedImageNames {
			if !seen[name] {
				return nil, "", project.ErrDependency
			}
		}
	}
	for _, tool := range tools {
		if tool.Name == "image.import" && fixedImageDefinition(tool) == seen["image.import_prepare"] {
			return nil, "", project.ErrDependency
		}
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	raw, _ := json.Marshal(tools)
	sum := sha256.Sum256(raw)
	return tools, hex.EncodeToString(sum[:]), nil
}
func (g *Gateway) imageSnapshot() ServiceRegistration {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.services["image"]
}
func NewDesktopImage(g *Gateway, c *desktopconnection.CredentialConsumer, p DesktopImagePolicy) (*DesktopImage, error) {
	if g == nil || g.httpClient == nil || c == nil || !versionPattern.MatchString(p.Version) || !projectTransferSHA(p.ToolsSHA256) {
		return nil, project.ErrInvalid
	}
	r := g.imageSnapshot()
	tools, digest, e := pinnedMediaDefinitions(r, p.ToolsSHA256, imageDefinitions)
	if e != nil || r.Version != p.Version || digest != p.ToolsSHA256 {
		return nil, project.ErrDependency
	}
	d := &DesktopImage{g, c, p, map[string]ToolDefinition{}, map[string]*jsonschema.Schema{}}
	for _, tool := range tools {
		if !fixedImageDefinition(tool) || !fixedVisualDefinition(tool) {
			continue
		}
		compiler := jsonschema.NewCompiler()
		compiler.UseLoader(desktopImageNoLoader{})
		compiler.AssertFormat()
		id := "vf://desktop-image/" + tool.Name
		if compiler.AddResource(id, tool.InputSchema) != nil {
			return nil, project.ErrDependency
		}
		schema, e := compiler.Compile(id)
		if e != nil {
			return nil, project.ErrDependency
		}
		d.definitions[tool.Name] = tool
		d.validators[tool.Name] = schema
	}
	return d, nil
}
func (d *DesktopImage) current() error {
	r := d.gateway.imageSnapshot()
	_, sha, e := pinnedMediaDefinitions(r, d.policy.ToolsSHA256, imageDefinitions)
	if e != nil || r.Version != d.policy.Version || sha != d.policy.ToolsSHA256 {
		return project.ErrDependency
	}
	return nil
}
func (d *DesktopImage) identity(ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error) {
	return desktopRequestIdentity(d.consumer, ctx, resolve, first)
}

func desktopRequestIdentity(consumer *desktopconnection.CredentialConsumer, ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error) {
	if consumer == nil || ctx == nil || resolve == nil || ctx.Err() != nil {
		return nil, project.ErrForbidden
	}
	a, e := resolve(ctx)
	if e != nil {
		return nil, e
	}
	if a == nil || (first != nil && !first.SameRequestBinding(a)) {
		return nil, project.ErrForbidden
	}
	if e = consumer.Recheck(ctx, a, a.Principal().RequestID); e != nil {
		return nil, e
	}
	return a, nil
}

// Tools and Call enforce the same exact policy. No legacy/default-project path.
func (d *DesktopImage) Tools(ctx context.Context, resolve DesktopArtifactIdentity) ([]ToolDefinition, error) {
	a, e := d.identity(ctx, resolve, nil)
	if e != nil {
		return nil, e
	}
	if e = d.current(); e != nil {
		return nil, e
	}
	out := make([]ToolDefinition, 0, len(desktopImageNames))
	for _, name := range pinnedMediaNames(d.definitions) {
		raw, _ := json.Marshal(d.definitions[name])
		var t ToolDefinition
		_ = json.Unmarshal(raw, &t)
		out = append(out, t)
	}
	if _, e = d.identity(ctx, resolve, a); e != nil {
		return nil, e
	}
	if e = d.current(); e != nil {
		return nil, e
	}
	return out, nil
}
func (d *DesktopImage) arguments(name string, raw []byte) (map[string]any, error) {
	if !imageToolAllowed(name) || d.validators[name] == nil {
		return nil, project.ErrForbidden
	}
	b, e := strictjson.ReadValue(bytes.NewReader(raw), 5<<20)
	if e != nil {
		return nil, project.ErrInvalid
	}
	var args map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if dec.Decode(&args) != nil || args == nil || !validImageArguments(name, args) {
		return nil, project.ErrInvalid
	}
	for _, key := range []string{"channel_authority", "comfyui_authority", "channel_runtime", "comfyui_workflow"} {
		if _, exists := args[key]; exists {
			return nil, project.ErrInvalid
		}
	}
	// Original Python function signatures reject unknown top-level arguments.
	properties, ok := d.definitions[name].InputSchema["properties"].(map[string]any)
	if !ok {
		return nil, project.ErrDependency
	}
	for key := range args {
		if _, ok := properties[key]; !ok {
			return nil, project.ErrInvalid
		}
	}
	if e = d.validators[name].Validate(args); e != nil || !pinnedBudgetTarget(d.definitions, name, args) {
		return nil, project.ErrInvalid
	}
	return args, nil
}
func (d *DesktopImage) Call(ctx context.Context, resolve DesktopArtifactIdentity, name string, raw []byte) (any, int, error) {
	args, e := d.arguments(name, raw)
	if e != nil {
		return nil, 400, e
	}
	a, e := d.identity(ctx, resolve, nil)
	if e != nil {
		return nil, 403, e
	}
	if e = d.current(); e != nil {
		return nil, 503, e
	}
	token := d.gateway.resolveToken("image")
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return nil, 503, project.ErrDependency
	}
	p := a.Principal()
	result, status, e := d.gateway.callPinned(ctx, name, args, map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}, d.policy.Version, imageDefinitionSHA(d.definitions[name]))
	// Re-resolve instead of stretching the original two-second dispatch lease.
	// This executes on transport failures too; accepted remote work is not retried.
	if _, authErr := d.identity(ctx, resolve, a); authErr != nil {
		return nil, 403, authErr
	}
	if currentErr := d.current(); currentErr != nil {
		return nil, 503, currentErr
	}
	if e != nil {
		return nil, status, e
	}
	if status != 200 {
		return nil, status, project.ErrDependency
	}
	encoded, e := json.Marshal(result)
	if e != nil {
		return nil, 502, project.ErrDependency
	}
	if _, e = decodeDesktopImageResult(encoded); e != nil {
		return nil, 502, project.ErrDependency
	}
	if name == "image.capabilities" {
		projected, e := projectDesktopImageCapabilities(encoded, d.policy.Version)
		if e != nil {
			return nil, 502, e
		}
		return projected, 200, nil
	}
	// The shared gateway already rebuilt both representations of media receipts.
	return json.RawMessage(encoded), status, nil
}
