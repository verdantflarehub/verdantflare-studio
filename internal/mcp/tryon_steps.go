package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

func tryonImageTarget(name, target string) bool {
	return name == "image.budget" && (target == "tryon.create" || target == "tryon.retry")
}

type tryonSteps struct {
	Project    string `json:"project_id"`
	Engine     string `json:"engine"`
	Model      string `json:"model"`
	References int    `json:"reference_count"`
	Edits      int    `json:"edit_count"`
	Faces      int    `json:"face_count"`
}

func (g *Gateway) resolveTryonSteps(ctx context.Context, routes map[string]resolvedToolRoute, args map[string]any, headers map[string]string) (tryonSteps, int, error) {
	started := time.Now()
	var s tryonSteps
	target, _ := args["tool"].(string)
	inner, _ := args["arguments"].(map[string]any)
	if !tryonImageTarget("image.budget", target) || len(args) != 2 || inner == nil || !validPhotoArguments(target, inner) {
		return s, 400, project.ErrInvalid
	}
	op, ok := routes[target]
	if !ok || op.service.Domain != "tryon" || !fixedBusinessDefinition(op.tool) || !endpointValid(op.service.Endpoint) {
		return s, 404, project.ErrNotFound
	}
	p := project.Principal{SubjectID: headers["X-User-Id"], OrganizationID: headers["X-Organization-Id"], RequestID: headers["X-Request-Id"]}
	if !p.Valid() {
		return s, 403, project.ErrForbidden
	}
	pid, _ := inner["project_id"].(string)
	header := headers["X-Project-Id"]
	if _, present := inner["idempotency_key"]; present {
		return s, 400, project.ErrInvalid
	}
	if target == "tryon.retry" {
		task, _ := inner["task_id"].(string)
		id, err := uuid.Parse(task)
		if _, hasIndex := inner["index"]; !hasIndex || len(inner) != 2 || err != nil || id == uuid.Nil || id.String() != task {
			return s, 400, project.ErrInvalid
		}
	}
	if target == "tryon.create" && (!project.ValidID(pid) || header != "" && header != pid) {
		return s, 400, project.ErrInvalid
	}
	origin, ok := businessOrigin(os.Getenv("STUDIO_TRYON_PHOTO_URL"), true)
	token := strings.TrimSpace(os.Getenv("STUDIO_TRYON_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("TRYON_MCP_BEARER_TOKEN"))
	}
	if !ok || g.httpClient == nil || len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return s, 503, project.ErrDependency
	}
	b, err := json.Marshal(args)
	if err != nil || len(b) > 65536 {
		return s, 400, project.ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, "POST", origin+"/internal/tryon/image-steps", bytes.NewReader(b))
	if err != nil {
		return s, 503, project.ErrDependency
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	for _, key := range []string{"X-User-Id", "X-Organization-Id", "X-Request-Id"} {
		req.Header.Set(key, headers[key])
	}
	client := http.Client{Transport: g.httpClient.Transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return s, 503, project.ErrDependency
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 401, 403:
		return s, 403, project.ErrForbidden
	case 400:
		// Log only known fault classes. Never log upstream text, arguments or media IDs.
		var fault struct {
			Code string `json:"code"`
		}
		reason := "invalid_argument"
		status, failure := 400, project.ErrInvalid
		if !resp.Uncompressed && len(resp.Header.Values("Content-Encoding")) == 0 && resp.Header.Get("Content-Type") == "application/json" && strictjson.Decode(resp.Body, 1024, &fault) == nil {
			switch fault.Code {
			case "STUDIO_UNAVAILABLE", "STUDIO_HTTP_ERROR", "INVALID_MCP_RESPONSE", "MCP_CALL_FAILED", "MCP_TOOL_FAILED", "RESPONSE_TOO_LARGE", "DEPENDENCY_UNAVAILABLE":
				reason = strings.ToLower(fault.Code)
				status, failure = 503, project.ErrDependency
			case "FORBIDDEN", "ACCESS_DENIED":
				reason = strings.ToLower(fault.Code)
				status, failure = 403, project.ErrForbidden
			case "COSTUME_SCOPE_MISMATCH", "POSE_VIEW_NOT_FOUND", "SINGLE_PERSON_POSE_REQUIRED",
				"ASSET_KIND_MISMATCH", "ASSET_VERSION_MISMATCH", "FACE_REFERENCE_NOT_UNIQUE",
				"MODEL_UNAVAILABLE", "ENGINE_UNAVAILABLE", "FACE_LOCK_UNAVAILABLE", "PRIVATE_PHOTO_UNAVAILABLE",
				"PHOTO_NOT_READY", "UPLOAD_DELETED", "UPLOAD_SCOPE_MISMATCH", "IMMUTABLE_INPUT_CHANGED",
				"RETRY_NOT_ALLOWED", "REFERENCE_FILE_MISSING", "REFERENCE_NOT_IMAGE", "CONTENT_VERSION_MISMATCH",
				"AMBIGUOUS_REFERENCE", "INVALID_CONTENT_VERSION", "INVALID_ARGUMENT":
				reason = strings.ToLower(fault.Code)
			}
		}
		g.recordCallFailure(ctx, p.RequestID, target, "tryon_image_steps", reason, resp.StatusCode, started)
		return s, status, failure
	}
	var raw map[string]json.RawMessage
	if resp.StatusCode != 200 || resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) != 0 || resp.Header.Get("Content-Type") != "application/json" || strictjson.Decode(resp.Body, 4096, &raw) != nil || len(raw) != 6 {
		return s, 503, project.ErrDependency
	}
	for _, k := range []string{"project_id", "engine", "model", "reference_count", "edit_count", "face_count"} {
		if raw[k] == nil || string(raw[k]) == "null" {
			return s, 503, project.ErrDependency
		}
	}
	body, _ := json.Marshal(raw)
	if json.Unmarshal(body, &s) != nil || !project.ValidID(s.Project) || !tryonLabel.MatchString(s.Model) || s.Engine != "gemini" && s.Engine != "codex" || s.References < 1 || s.References > 4 || s.Edits < 1 || s.Edits > 4 || s.Faces != 0 && s.Faces != s.Edits {
		return s, 503, project.ErrDependency
	}
	if header != "" && s.Project != header || pid != "" && s.Project != pid {
		return s, 403, project.ErrForbidden
	}
	if target == "tryon.retry" {
		if s.Edits != 1 {
			return s, 503, project.ErrDependency
		}
	} else {
		count := 1
		if v, ok := inner["count"]; ok {
			r, _ := json.Marshal(v)
			if json.Unmarshal(r, &count) != nil {
				return s, 400, project.ErrInvalid
			}
		}
		engine := "google"
		if inner["engine"] != nil {
			engine, _ = inner["engine"].(string)
		}
		// The person is the edit source. Only clothing and a non-null pose
		// are additional references, independent of the number of outputs.
		costume, _ := inner["costume"].(map[string]any)
		items, hasItems := costume["items"].([]any)
		_, hasOutfit := costume["outfit"].(map[string]any)
		if len(costume) != 1 || hasItems == hasOutfit || hasItems && (len(items) < 1 || len(items) > 3) {
			return s, 400, project.ErrInvalid
		}
		references := 1
		if hasItems {
			references = len(items)
		}
		if inner["pose"] != nil {
			references++
		}
		if s.References != references || s.Edits != count || map[string]string{"google": "gemini", "openai": "codex"}[engine] != s.Engine || (inner["face_lock"] == true) != (s.Faces > 0) {
			return s, 503, project.ErrDependency
		}
	}
	return s, 200, nil
}

func (s tryonSteps) edit() map[string]any {
	return map[string]any{"tool": "image.edit", "arguments": map[string]any{"project_id": s.Project, "model": s.Model, "engine": s.Engine, "reference_count": s.References}}
}

func (s tryonSteps) total(target string, result json.RawMessage) json.RawMessage {
	r := budgetObject(result)
	if !budgetResultFor(r, "image.edit") || r["isError"] == true {
		return nil
	}
	q := r
	if r["tool"] == nil {
		q, _ = r["structuredContent"].(map[string]any)
		if q == nil {
			q, _ = r["data"].(map[string]any)
		}
		if q == nil {
			blocks, _ := r["content"].([]any)
			if len(blocks) != 1 {
				return nil
			}
			block, _ := blocks[0].(map[string]any)
			text, _ := block["text"].(string)
			q = budgetObject([]byte(text))
		}
	}
	basis, _ := q["basis"].(map[string]any)
	if q["points"] != nil || basis["engine"] != s.Engine || basis["model"] != s.Model || basis["action"] != "edit" || basis["channel_operation"] != "image.edit" || basis["count"] != json.Number("1") || basis["reference_count"] != json.Number(strconv.Itoa(s.References)) {
		return nil
	}
	rows, _ := q["items"].([]any)
	// Only the selected edit can be multiplied. FaceFusion is accounted for below.
	if len(rows) == 0 {
		return nil
	}
	for _, v := range rows {
		row, _ := v.(map[string]any)
		switch s.Engine {
		case "gemini":
			if row["source"] != "google" || row["unit"] != "USD" || q["reason"] == "chatgpt_budget_exempt" {
				return nil
			}
		case "codex":
			if len(rows) != 1 || q["status"] != "unknown" || q["reason"] != "chatgpt_budget_exempt" ||
				row["source"] != "chatgpt" || row["unit"] != nil || row["amount"] != nil {
				return nil
			}
		default:
			return nil
		}
		if row["amount"] == nil {
			continue
		}
		amount, _ := row["amount"].(string)
		if !tryonAmount.MatchString(amount) {
			return nil
		}
		x, ok := new(big.Rat).SetString(amount)
		if !ok {
			return nil
		}
		_, fraction, _ := strings.Cut(amount, ".")
		row["amount"] = x.Mul(x, big.NewRat(int64(s.Edits), 1)).FloatString(len(fraction))
	}
	// Without a verified internal GPU route, a face step must remain unpriced.
	if s.Faces > 0 && basis["face_lock_internal"] != true {
		rows = append(rows, map[string]any{"source": "facefusion", "unit": nil, "amount": nil})
		if q["status"] == "estimated" {
			q["status"] = "partial"
		}
		if q["reason"] == nil {
			q["reason"] = "face_route_unknown"
		} else {
			q["reason"] = q["reason"].(string) + "_and_face_route_unknown"
		}
	}
	q["tool"] = target
	q["items"] = rows
	q["basis"] = map[string]any{"engine": s.Engine, "model": s.Model, "reference_count": s.References, "count": s.Edits, "face_count": s.Faces}
	data, err := json.Marshal(q)
	if err != nil || !validBudgetQuote(budgetObject(data), target) {
		return nil
	}
	return operatorBudgetResult(data)
}
