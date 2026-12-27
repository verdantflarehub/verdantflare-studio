package mcp

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

func privateTelaTool(name string) bool {
	return strings.HasPrefix(name, "video.tela.") || strings.HasPrefix(name, "tela.") && !publicTelaTool(name) && name != "tela.budget"
}
func publicTelaTool(name string) bool { return name == "tela.render" || name == "tela.status" }

var telaRole = regexp.MustCompile(`^(first|last|mask|reference(_[2-8])?|(source|audio)(_([2-9]|1[0-6]))?)$`)
var telaTask = regexp.MustCompile(`^tela-[0-9]{14}-[0-9]{4,19}$`)
var telaCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
var telaDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Use the registered model parameters, but never advertise old transfer
// fields or a native material ID as a valid way to supply a role.
func telaDefinition(tool ToolDefinition) ToolDefinition {
	props := map[string]any{}
	fields, _ := tool.InputSchema["properties"].(map[string]any)
	for k, v := range fields {
		if k == "project_id" {
			props[k] = map[string]any{"type": "string"}
			continue
		}
		if tool.Name == "tela.status" {
			continue
		}
		switch k {
		case "idempotency_key", "request_id", "parent_task_id", "example", "revision", "version", "prompt":
			props[k] = map[string]any{"type": "string"}
		case "mode", "window_frames":
			typ := "string"
			if k == "window_frames" {
				typ = "integer"
			}
			spec := map[string]any{"type": typ}
			if original, ok := v.(map[string]any); ok && original["enum"] != nil {
				spec["enum"] = original["enum"]
			}
			props[k] = spec
		case "width", "height", "seed":
			props[k] = map[string]any{"type": "integer"}
		case "seconds", "denoise":
			props[k] = map[string]any{"type": "number"}
		default:
			if telaRole.MatchString(k) {
				props[k] = map[string]any{"type": "string", "pattern": `^vfa1_[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`}
			}
		}
	}
	required := []string{}
	for _, field := range []string{"project_id", "revision", "version", "mode", "prompt", "seed"} {
		if props[field] != nil {
			required = append(required, field)
		}
	}
	tool.Description = "Render one Tela shot. Supply each media role with a fixed Artifact version ID."
	if tool.Name == "tela.status" {
		props["task_id"] = map[string]any{"type": "string", "pattern": telaTask.String()}
		required = []string{"task_id"}
		tool.Description = "Check the Tela task and retrieve its fixed Artifact version after archiving."
	}
	tool.InputSchema = map[string]any{"type": "object", "properties": props, "additionalProperties": false, "required": required}
	return tool
}

// Dynamic calls must validate the quoted operation before returning its
// arguments. Dispatch separately checks the route owner and project scope.
func validTelaInvocation(name string, args map[string]any) bool {
	if name == "tela.budget" {
		target, _ := args["tool"].(string)
		input, _ := args["arguments"].(map[string]any)
		return len(args) == 2 && publicTelaTool(target) && input != nil && validTelaArguments(target, input)
	}
	return !publicTelaTool(name) || validTelaArguments(name, args)
}

// Independently of the installed schema, do not forward native handles,
// transport fields, or nested values to an older operator.
func validTelaArguments(name string, args map[string]any) bool {
	if name == "tela.status" && args["task_id"] == nil {
		return false
	}
	for field, value := range args {
		text, isString := value.(string)
		if field == "project_id" {
			if !isString || !project.ValidID(text) {
				return false
			}
			continue
		}
		if name == "tela.status" {
			if field != "task_id" || !telaTask.MatchString(text) {
				return false
			}
			continue
		}
		switch field {
		case "idempotency_key", "request_id", "parent_task_id", "example", "revision", "version", "prompt", "mode":
			if !isString || !validBusinessValue(text, "tela", field) {
				return false
			}
		case "width", "height", "seed", "seconds", "denoise", "window_frames":
			switch value.(type) {
			case int, int32, int64, uint32, uint64, float64, json.Number:
			default:
				return false
			}
		default:
			if !telaRole.MatchString(field) || !validMediaID(text) {
				return false
			}
		}
	}
	return true
}

// Rebuild both MCP representations. Never relay arbitrary content blocks,
// stage_outputs, download URLs or native artifact IDs from an older server.
func telaResult(raw []byte, args map[string]any, pid, request string, status int) (any, bool) {
	if _, err := strictjson.ReadValue(bytes.NewReader(raw), 1<<20); err != nil {
		return nil, false
	}
	var e struct {
		JSONRPC string `json:"jsonrpc"`
		ID      string
		Error   any
		Result  struct {
			Data   map[string]any `json:"structuredContent"`
			Failed bool           `json:"isError"`
		}
	}
	if json.Unmarshal(raw, &e) != nil || e.JSONRPC != "2.0" || e.ID != request || e.Error != nil || e.Result.Data == nil {
		return nil, false
	}
	in := e.Result.Data
	out := map[string]any{}
	if e.Result.Failed {
		code, _ := in["error_code"].(string)
		if !telaCode.MatchString(code) {
			code = "TELA_REQUEST_FAILED"
		}
		out["error_code"] = code
		out["error"] = map[string]string{"code": code, "message": code}
	} else {
		id, _ := in["task_id"].(string)
		projectID, _ := in["project_id"].(string)
		state, _ := in["status"].(string)
		if status != 200 || !telaTask.MatchString(id) || !project.ValidID(projectID) || pid != "" && pid != projectID || args["task_id"] != nil && args["task_id"] != id {
			return nil, false
		}
		out["task_id"] = id
		out["project_id"] = projectID
		out["app_id"] = "tela"
		if inputs, ok := in["fixed_inputs"].(map[string]any); ok {
			refs := map[string]string{}
			for key, value := range inputs {
				id, _ := value.(string)
				if !telaRole.MatchString(key) || !validMediaID(id) {
					return nil, false
				}
				refs[key] = id
			}
			out["fixed_inputs"] = refs
		}
		switch state {
		case "queued", "warming", "running", "cancelling", "cancelled", "failed", "archiving", "unavailable":
		case "succeeded":
			fixed, _ := in["artifact_id"].(string)
			digest, _ := in["output_sha256"].(string)
			if !validMediaID(fixed) || in["output_artifact_id"] != fixed || !telaDigest.MatchString(digest) {
				state = "unavailable"
			} else {
				out["artifact_id"] = fixed
				out["output_artifact_id"] = fixed
				out["output_sha256"] = digest
			}
		default:
			return nil, false
		}
		out["status"] = state
		if code, _ := in["error_code"].(string); telaCode.MatchString(code) {
			out["error_code"] = code
		}
	}
	b, _ := json.Marshal(out)
	return map[string]any{"isError": e.Result.Failed, "structuredContent": out, "content": []map[string]string{{"type": "text", "text": string(b)}}}, true
}
