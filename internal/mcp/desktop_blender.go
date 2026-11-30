package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// This adapter preserves the independently authorized instance boundary while
// allowing native clients to use their one existing OAuth resource.
type DesktopBlenderPolicy struct{ Origin, Version, ToolsSHA256 string }

var desktopBlenderAlias = regexp.MustCompile(`^blender[A-Za-z0-9_-]{1,57}$`)
var desktopBlenderNames = []string{
	"asset.export", "asset.import", "instance.release_gpu", "object.create", "object.delete",
	"object.get", "object.update_transform", "operation.get", "project.export_assets", "project.save",
	"scene.checkpoint", "scene.get", "scene.inspect_file", "scene.list_objects", "scene.open_file",
	"scene.save", "script.run_project", "session.close", "session.open", "workspace.clean",
}

func ValidateDesktopBlenderPolicy(p DesktopBlenderPolicy) error {
	u, err := url.Parse(p.Origin)
	if err != nil || !endpointValid(p.Origin) || u.Path != "" || u.RawPath != "" || u.ForceQuery ||
		u.Opaque != "" || strings.HasSuffix(p.Origin, "#") || u.String() != p.Origin ||
		!versionPattern.MatchString(p.Version) || !projectTransferSHA(p.ToolsSHA256) {
		return project.ErrInvalid
	}
	return nil
}

func (p DesktopBlenderPolicy) SHA256() string {
	b, _ := json.Marshal(p)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

type DesktopBlender struct {
	gateway     *Gateway
	consumer    *desktopconnection.CredentialConsumer
	policy      DesktopBlenderPolicy
	definitions map[string]ToolDefinition
	validators  map[string]*jsonschema.Schema
}

func NewDesktopBlender(g *Gateway, c *desktopconnection.CredentialConsumer, p DesktopBlenderPolicy) (*DesktopBlender, error) {
	if g == nil || g.httpClient == nil || c == nil || ValidateDesktopBlenderPolicy(p) != nil {
		return nil, project.ErrInvalid
	}
	d := &DesktopBlender{gateway: g, consumer: c, policy: p, definitions: map[string]ToolDefinition{}, validators: map[string]*jsonschema.Schema{}}
	alias := map[string]any{"type": "string", "pattern": desktopBlenderAlias.String()}
	for _, tool := range []ToolDefinition{
		{Name: "blender.instances", Description: "List Blender instances currently authorized for you. Use the instance explicitly requested by the user; never switch instances on failure.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
		{Name: "blender.tools", Description: "Discover the original tools for a specified authorized Blender instance before calling them.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"instance_alias": alias}, "required": []string{"instance_alias"}, "additionalProperties": false}},
		{Name: "blender.call", Description: "Call an original tool on the specified Blender instance. Use tool_name and unchanged arguments from blender.tools, preserving session and idempotency keys. Recover unknown operations instead of repeating writes.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"instance_alias": alias, "tool_name": map[string]any{"type": "string", "enum": desktopBlenderNames}, "arguments": map[string]any{"type": "object"}}, "required": []string{"instance_alias", "tool_name", "arguments"}, "additionalProperties": false}},
	} {
		// Normalize constructed arrays to JSON values, as with discovered schemas.
		raw, err := json.Marshal(tool)
		if err != nil || json.Unmarshal(raw, &tool) != nil {
			return nil, project.ErrDependency
		}
		compiler := desktopSchemaCompiler()
		id := "vf://desktop-blender/" + tool.Name
		if compiler.AddResource(id, tool.InputSchema) != nil {
			return nil, project.ErrDependency
		}
		validator, err := compiler.Compile(id)
		if err != nil {
			return nil, project.ErrDependency
		}
		d.definitions[tool.Name], d.validators[tool.Name] = tool, validator
	}
	return d, nil
}

func blenderToolAllowed(name string) bool {
	return name == "blender.instances" || name == "blender.tools" || name == "blender.call"
}

func (d *DesktopBlender) arguments(name string, raw []byte) (map[string]any, error) {
	return desktopMediaArguments(d.definitions, d.validators, name, raw)
}

func (d *DesktopBlender) identity(ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error) {
	a, err := desktopRequestIdentity(d.consumer, ctx, resolve, first)
	if err != nil {
		return nil, err
	}
	if a.ScopeID() != desktopconnection.WorkBuddyMediaScope {
		return nil, project.ErrForbidden
	}
	return a, nil
}

func (d *DesktopBlender) Tools() []ToolDefinition {
	tools := make([]ToolDefinition, 0, 3)
	for _, name := range []string{"blender.call", "blender.instances", "blender.tools"} {
		b, _ := json.Marshal(d.definitions[name])
		var tool ToolDefinition
		_ = json.Unmarshal(b, &tool)
		tools = append(tools, tool)
	}
	return tools
}

// Every network action has fresh same-request authorization before and after
// it. A response lost after a side effect never triggers another tool call.
func (d *DesktopBlender) exchange(ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization, path string, payload []byte) ([]byte, int, error) {
	a, err := d.identity(ctx, resolve, first)
	if err != nil {
		return nil, 403, err
	}
	token := os.Getenv("STUDIO_BLENDER_SERVICE_TOKEN")
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return nil, 503, project.ErrDependency
	}
	if len(payload) > 1<<20 {
		return nil, 400, project.ErrInvalid
	}
	method := "POST"
	if payload == nil {
		method = "GET"
	}
	req, err := http.NewRequestWithContext(ctx, method, d.policy.Origin+path, bytes.NewReader(payload))
	if err != nil {
		return nil, 503, project.ErrDependency
	}
	p := a.Principal()
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-User-Id", p.SubjectID)
	req.Header.Set("X-Organization-Id", p.OrganizationID)
	req.Header.Set("X-Request-Id", p.RequestID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	client := *d.gateway.httpClient
	client.Timeout = 35 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, wireErr := client.Do(req)
	var b []byte
	status := 502
	if resp != nil {
		defer resp.Body.Close()
		status = resp.StatusCode
		if wireErr == nil {
			b, wireErr = io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
		}
	}
	if _, err = d.identity(ctx, resolve, a); err != nil {
		return nil, 403, err
	}
	if wireErr != nil || resp == nil || len(b) > 4<<20 || len(resp.Header.Values("Content-Type")) != 1 ||
		strings.Split(resp.Header.Get("Content-Type"), ";")[0] != "application/json" || resp.Header.Get("Content-Encoding") != "" ||
		status < 200 || status >= 300 {
		if status == 403 || status == 404 {
			return nil, status, project.ErrForbidden
		}
		return nil, 502, project.ErrDependency
	}
	if _, err = strictjson.ReadValue(bytes.NewReader(b), 4<<20); err != nil {
		return nil, 502, project.ErrDependency
	}
	return b, status, nil
}

func (d *DesktopBlender) rpc(ctx context.Context, resolve DesktopArtifactIdentity, a *desktopconnection.CredentialAuthorization, alias, method string, params any) (json.RawMessage, int, error) {
	if !desktopBlenderAlias.MatchString(alias) {
		return nil, 400, project.ErrInvalid
	}
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": a.Principal().RequestID, "method": method, "params": params})
	if err != nil {
		return nil, 400, project.ErrInvalid
	}
	b, status, err := d.exchange(ctx, resolve, a, "/internal/mcp/"+alias, payload)
	if err != nil {
		return nil, status, err
	}
	var envelope struct {
		Version string          `json:"jsonrpc"`
		ID      string          `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(b, &envelope) != nil || envelope.Version != "2.0" || envelope.ID != a.Principal().RequestID ||
		(len(envelope.Error) > 0 && string(envelope.Error) != "null") || len(envelope.Result) == 0 || string(envelope.Result) == "null" {
		return nil, 502, project.ErrDependency
	}
	return envelope.Result, status, nil
}

func (d *DesktopBlender) directory(ctx context.Context, resolve DesktopArtifactIdentity, a *desktopconnection.CredentialAuthorization, alias string) ([]ToolDefinition, error) {
	b, _, err := d.rpc(ctx, resolve, a, alias, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "verdantflare-studio", "version": "1.0.0"}})
	if err != nil {
		return nil, err
	}
	var initialized struct {
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if json.Unmarshal(b, &initialized) != nil || initialized.ServerInfo.Name != "verdantflare-blender-"+alias || initialized.ServerInfo.Version != d.policy.Version {
		return nil, project.ErrDependency
	}
	b, _, err = d.rpc(ctx, resolve, a, alias, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var result struct {
		Tools []ToolDefinition `json:"tools"`
	}
	if json.Unmarshal(b, &result) != nil || len(result.Tools) != len(desktopBlenderNames) {
		return nil, project.ErrDependency
	}
	tools, hash, err := desktopNamedDefinitions(ServiceRegistration{Domain: "blender", Version: d.policy.Version, Tools: result.Tools}, "blender", desktopBlenderNames)
	if err != nil || hash != d.policy.ToolsSHA256 {
		return nil, project.ErrDependency
	}
	return tools, nil
}

func (d *DesktopBlender) Call(ctx context.Context, resolve DesktopArtifactIdentity, name string, raw []byte) (any, int, error) {
	args, err := d.arguments(name, raw)
	if err != nil {
		return nil, 400, err
	}
	a, err := d.identity(ctx, resolve, nil)
	if err != nil {
		return nil, 403, err
	}
	if name == "blender.instances" {
		b, status, err := d.exchange(ctx, resolve, a, "/internal/instances", nil)
		if err != nil {
			return nil, status, err
		}
		var list struct {
			SchemaVersion int              `json:"schema_version"`
			Instances     []map[string]any `json:"instances"`
		}
		if json.Unmarshal(b, &list) != nil || list.SchemaVersion != 1 || list.Instances == nil || len(list.Instances) > 256 {
			return nil, 502, project.ErrDependency
		}
		out := make([]map[string]string, 0, len(list.Instances))
		seen := map[string]bool{}
		for _, item := range list.Instances {
			entry := map[string]string{}
			for _, key := range []string{"alias", "instance_id", "name", "project_id", "access", "status"} {
				value, ok := item[key].(string)
				if !ok || value == "" || len(value) > 256 {
					return nil, 502, project.ErrDependency
				}
				entry[key] = value
			}
			if !desktopBlenderAlias.MatchString(entry["alias"]) || seen[entry["alias"]] || (entry["access"] != "read" && entry["access"] != "edit") {
				return nil, 502, project.ErrDependency
			}
			seen[entry["alias"]] = true
			out = append(out, entry)
		}
		return desktopBlenderResult(map[string]any{"instances": out})
	}
	alias := args["instance_alias"].(string)
	tools, err := d.directory(ctx, resolve, a, alias)
	if err != nil {
		return nil, 503, err
	}
	if name == "blender.tools" {
		return desktopBlenderResult(map[string]any{"instance_alias": alias, "tools": tools})
	}
	originalName := args["tool_name"].(string)
	original, _ := json.Marshal(args["arguments"])
	var definition ToolDefinition
	for _, tool := range tools {
		if tool.Name == originalName {
			definition = tool
			break
		}
	}
	compiler := desktopSchemaCompiler()
	id := "vf://desktop-blender/instance/" + originalName
	if definition.Name == "" || compiler.AddResource(id, definition.InputSchema) != nil {
		return nil, 503, project.ErrDependency
	}
	validator, err := compiler.Compile(id)
	if err != nil {
		return nil, 503, project.ErrDependency
	}
	if _, err = desktopMediaArguments(map[string]ToolDefinition{originalName: definition}, map[string]*jsonschema.Schema{originalName: validator}, originalName, original); err != nil {
		return nil, 400, err
	}
	result, status, err := d.rpc(ctx, resolve, a, alias, "tools/call", map[string]any{"name": originalName, "arguments": json.RawMessage(original)})
	if err != nil {
		return nil, status, err
	}
	if _, err = decodeDesktopImageResult(result); err != nil {
		return nil, 502, err
	}
	return result, status, nil
}

func desktopBlenderResult(data map[string]any) (any, int, error) {
	result, err := imagePublicResult(data, false)
	if err != nil {
		return nil, 502, err
	}
	return result, 200, nil
}
