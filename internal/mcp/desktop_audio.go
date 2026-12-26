package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

var desktopMusicDomains = []string{"asset", "duet", "lyrics", "mix", "music", "stems", "voice", "workflow"}
var desktopMusicNames = []string{
	"asset.import", "duet.instrumental", "duet.plan", "duet.preview", "duet.vocal", "lyrics.align", "mix.master", "mix.render",
	"music.conditioning_check", "music.extend_resume", "music.generate", "music.instrument_render", "music.list",
	"music.production_cancel", "music.production_capabilities", "music.production_status", "music.rate_content", "music.redraw", "music.result", "music.status",
	"stems.separate", "voice.convert", "voice.prepare", "voice.process", "voice.train", "voice.tune", "workflow.preflight",
}
var desktopSpeechNames = []string{"speech.capabilities", "speech.create", "speech.list", "speech.rate_content", "speech.result", "speech.status", "speech.voices"}

type DesktopAudioPolicy struct{ Music, Speech DesktopDomainPolicy }

// Audio uses the same strict original-Schema validation as Video. Neither
// discovery nor caller input can expand these exact compiled tool lists.
type DesktopAudio struct {
	gateway     *Gateway
	consumer    *desktopconnection.CredentialConsumer
	policy      DesktopAudioPolicy
	definitions map[string]ToolDefinition
	validators  map[string]*jsonschema.Schema
}

func audioToolAllowed(name string) bool {
	if legacyMusicImport(name) {
		return false
	}
	if name == "music.audio.bind" || name == "music.budget" || name == "speech.budget" {
		return true
	}
	name = musicOperation(name)
	for _, names := range [][]string{desktopMusicNames, desktopSpeechNames} {
		i := sort.SearchStrings(names, name)
		if i < len(names) && names[i] == name {
			return true
		}
	}
	return false
}

func (g *Gateway) audioSnapshot() map[string]ServiceRegistration {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := map[string]ServiceRegistration{}
	for _, domain := range append(append([]string{}, desktopMusicDomains...), "speech") {
		out[domain] = g.services[domain]
	}
	return out
}

func audioDefinitions(registrations map[string]ServiceRegistration, music bool) ([]ToolDefinition, string, string, error) {
	return audioDefinitionsFor(registrations, music, false)
}

// A newly discovered binding never expands a previously pinned catalog.
func audioDefinitionsFor(registrations map[string]ServiceRegistration, music, binding bool) ([]ToolDefinition, string, string, error) {
	domains, names := []string{"speech"}, desktopSpeechNames
	if !music && binding {
		names = append([]string{"speech.budget"}, desktopSpeechNames...)
	}
	if music {
		domains, names = desktopMusicDomains, desktopMusicNames
		for _, t := range registrations["music"].Tools {
			if musicOperation(t.Name) != t.Name {
				domains, names = []string{"music"}, currentDesktopMusicNames()
				if binding {
					names = append(names, "music.audio.bind")
					sort.Strings(names)
				}
				break
			}
		}
	}
	tools := []ToolDefinition{}
	var endpoint, version string
	for _, domain := range domains {
		r := registrations[domain]
		if r.Domain != domain || !endpointValid(r.Endpoint) || !versionPattern.MatchString(r.Version) || len(r.Tools) > 256 {
			return nil, "", "", project.ErrDependency
		}
		if endpoint == "" {
			endpoint, version = r.Endpoint, r.Version
		}
		if endpoint != r.Endpoint || version != r.Version {
			return nil, "", "", project.ErrDependency
		}
		seen := map[string]bool{}
		for _, tool := range r.Tools {
			if seen[tool.Name] || !strings.HasPrefix(tool.Name, domain+".") {
				return nil, "", "", project.ErrDependency
			}
			seen[tool.Name] = true
			i := sort.SearchStrings(names, tool.Name)
			if i == len(names) || names[i] != tool.Name {
				continue
			}
			if tool.InputSchema == nil || tool.Description == "" {
				return nil, "", "", project.ErrDependency
			}
			raw, err := json.Marshal(tool)
			if err != nil {
				return nil, "", "", project.ErrDependency
			}
			var clone ToolDefinition
			if json.Unmarshal(raw, &clone) != nil {
				return nil, "", "", project.ErrDependency
			}
			tools = append(tools, clone)
		}
	}
	if len(tools) != len(names) {
		return nil, "", "", project.ErrDependency
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	raw, _ := json.Marshal(tools)
	sum := sha256.Sum256(raw)
	return tools, version, hex.EncodeToString(sum[:]), nil
}

func (d *DesktopAudio) pinnedAudio(regs map[string]ServiceRegistration, music bool) ([]ToolDefinition, error) {
	pin := d.policy.Speech
	if music {
		pin = d.policy.Music
	}
	if !versionPattern.MatchString(pin.Version) || !projectTransferSHA(pin.ToolsSHA256) {
		return nil, project.ErrInvalid
	}
	tools, version, digest, err := audioDefinitions(regs, music)
	if err == nil && digest != pin.ToolsSHA256 {
		// Optional additions require a pin covering the expanded tool list.
		tools, version, digest, err = audioDefinitionsFor(regs, music, true)
		if music && err == nil && digest != pin.ToolsSHA256 {
			tools, digest, err = withBudgetDefinition(regs["music"], tools)
		}
	}
	if err != nil || version != pin.Version || digest != pin.ToolsSHA256 {
		return nil, project.ErrDependency
	}
	return tools, nil
}

func NewDesktopAudio(g *Gateway, c *desktopconnection.CredentialConsumer, p DesktopAudioPolicy) (*DesktopAudio, error) {
	if g == nil || c == nil || g.httpClient == nil {
		return nil, project.ErrInvalid
	}
	d := &DesktopAudio{gateway: g, consumer: c, policy: p, definitions: map[string]ToolDefinition{}, validators: map[string]*jsonschema.Schema{}}
	if err := d.current(); err != nil {
		return nil, err
	}
	for _, music := range []bool{true, false} {
		tools, err := d.pinnedAudio(g.audioSnapshot(), music)
		if err != nil {
			return nil, err
		}
		for _, tool := range tools {
			// Verify the historical digest intact but never publish its retired import.
			if legacyMusicImport(tool.Name) || !fixedSpeechDefinition(tool) || !fixedMusicDefinition(tool) {
				continue
			}
			compiler := desktopSchemaCompiler()
			id := "vf://desktop-audio/" + tool.Name
			if compiler.AddResource(id, tool.InputSchema) != nil {
				return nil, project.ErrDependency
			}
			compiled, err := compiler.Compile(id)
			if err != nil {
				return nil, project.ErrDependency
			}
			d.definitions[tool.Name], d.validators[tool.Name] = tool, compiled
		}
	}
	if err := d.current(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *DesktopAudio) current() error {
	registrations := d.gateway.audioSnapshot()
	for _, music := range []bool{true, false} {
		if _, err := d.pinnedAudio(registrations, music); err != nil {
			return err
		}
	}
	return nil
}

func (d *DesktopAudio) identity(ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error) {
	a, err := desktopRequestIdentity(d.consumer, ctx, resolve, first)
	if err != nil {
		return nil, err
	}
	if a.ScopeID() != desktopconnection.WorkBuddyMediaScope {
		return nil, project.ErrForbidden
	}
	return a, nil
}

func (d *DesktopAudio) Tools(ctx context.Context, resolve DesktopArtifactIdentity) ([]ToolDefinition, error) {
	a, err := d.identity(ctx, resolve, nil)
	if err != nil {
		return nil, err
	}
	if err = d.current(); err != nil {
		return nil, err
	}
	tools := []ToolDefinition{}
	for _, tool := range d.definitions {
		raw, _ := json.Marshal(tool)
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

func (d *DesktopAudio) Call(ctx context.Context, resolve DesktopArtifactIdentity, name string, raw []byte) (any, int, error) {
	requested := name
	name = d.registeredName(name)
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
	auditMusicAlias(requested, name)
	pin, token := d.policy.Music, os.Getenv("STUDIO_MUSIC_TOKEN")
	if strings.HasPrefix(name, "speech.") {
		pin, token = d.policy.Speech, os.Getenv("STUDIO_SPEECH_TOKEN")
	}
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return nil, 503, project.ErrDependency
	}
	p := a.Principal()
	headers := map[string]string{"X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}
	if name == "speech.budget" {
		pid, scopeErr := speechBudgetProject(args, "")
		if scopeErr != nil {
			return nil, 400, scopeErr
		}
		if pid != "" {
			headers["X-Project-Id"] = pid
		}
	}
	value, status, err := d.gateway.callPinnedCredential(ctx, name, args, headers, pin.Version, imageDefinitionSHA(d.definitions[name]), token)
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
		return nil, 502, err
	}
	if musicOperation(name) == "workflow.preflight" || name == "music.production_capabilities" || name == "speech.capabilities" {
		value, err = projectDesktopAudioCapabilities(encoded, musicOperation(name))
		if err != nil {
			return nil, 502, err
		}
		return value, 200, nil
	}
	return json.RawMessage(encoded), 200, nil
}

func (d *DesktopAudio) arguments(name string, raw []byte) (map[string]any, error) {
	args, err := desktopMediaArguments(d.definitions, d.validators, d.registeredName(name), raw)
	if err == nil && (!validMusicArguments(name, args) || !validSpeechArguments(name, args)) {
		return nil, project.ErrInvalid
	}
	return args, err
}
