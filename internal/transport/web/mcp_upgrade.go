package web

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
)

const upgradeName = "appcenter.upgrade"

type upgradeProvider interface {
	GetV2(context.Context, string) application.Result
	RefreshV2(context.Context, string) application.Result
	SubmitV2(context.Context, string, []byte) application.Result
	UpgradeV2(context.Context, string, string, []byte) application.Result
}

func upgradeTool() mcp.ToolDefinition {
	props := map[string]any{"phase": map[string]any{"type": "string", "enum": []string{"preview", "apply", "status"}}, "requireIdle": map[string]any{"type": "boolean"}}
	for _, k := range []string{"appId", "targetVersion", "expectedRevision", "previewToken", "idempotencyKey", "operationId"} {
		props[k] = map[string]any{"type": "string", "minLength": 1}
	}
	return mcp.ToolDefinition{Name: upgradeName, Description: "Station 管理员更新应用。preview 传 appId、targetVersion。展示任务风险后 apply 加传 expectedRevision、previewToken、idempotencyKey，可选 requireIdle。status 仅传 operationId 或原 idempotencyKey。", InputSchema: map[string]any{"type": "object", "properties": props, "required": []string{"phase"}, "additionalProperties": false}}
}

func callUpgrade(ctx context.Context, svc upgradeProvider, token string, raw []byte) map[string]any {
	result := func(failed bool, data any) map[string]any {
		text, _ := json.Marshal(data)
		return map[string]any{"isError": failed, "structuredContent": data, "content": []any{map[string]any{"type": "text", "text": string(text)}}}
	}
	fail := func(code string) map[string]any { return result(true, map[string]string{"code": code}) }
	var q struct {
		Phase    string `json:"phase"`
		App      string `json:"appId"`
		Version  string `json:"targetVersion"`
		Revision string `json:"expectedRevision"`
		Proof    string `json:"previewToken"`
		Key      string `json:"idempotencyKey"`
		ID       string `json:"operationId"`
		Idle     *bool  `json:"requireIdle"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if token == "" || len(raw) > 4096 || dec.Decode(&q) != nil {
		return fail("INVALID_ARGUMENT")
	}
	encode := func(v any) []byte { b, _ := json.Marshal(v); return b }
	var out application.Result
	switch q.Phase {
	case "preview":
		if q.App == "" || q.Version == "" || q.Proof != "" || q.Key != "" || q.ID != "" || q.Revision != "" || q.Idle != nil {
			return fail("INVALID_ARGUMENT")
		}
		view := svc.GetV2(ctx, token)
		var cards struct {
			Stale bool
			Items []struct{ AppID, CardKey, Revision, CandidateVersion, InstalledVersion string }
		}
		if view.Status != 200 || json.Unmarshal(view.Data, &cards) != nil {
			return fail("VIEW_UNAVAILABLE")
		}
		// Periodic scans stop when no browser subscribes. A standalone MCP
		// preview may refresh observations once, never a submitted command.
		if cards.Stale {
			if svc.RefreshV2(ctx, token).Status != 200 {
				return fail("VIEW_UNAVAILABLE")
			}
			view = svc.GetV2(ctx, token)
			cards.Items = nil
			if view.Status != 200 || json.Unmarshal(view.Data, &cards) != nil || cards.Stale {
				return fail("VIEW_UNAVAILABLE")
			}
		}
		for _, card := range cards.Items {
			if card.AppID == q.App && card.CardKey == q.App {
				if card.InstalledVersion == card.CandidateVersion || card.CandidateVersion == "" {
					return fail("CANDIDATE_UNAVAILABLE")
				}
				if card.CandidateVersion != q.Version {
					return fail("TARGET_VERSION_CHANGED")
				}
				q.Revision = card.Revision
				break
			}
		}
		if q.Revision == "" {
			return fail("CANDIDATE_UNAVAILABLE")
		}
		out = svc.UpgradeV2(ctx, token, "preview", encode(map[string]string{"cardKey": q.App, "expectedRevision": q.Revision, "targetVersion": q.Version}))
	case "apply":
		if q.App == "" || q.Version == "" || q.Proof == "" || q.Key == "" || q.ID != "" || q.Revision == "" {
			return fail("INVALID_ARGUMENT")
		}
		opts := map[string]any{"previewToken": q.Proof}
		if q.Idle != nil {
			opts["requireIdle"] = *q.Idle
		}
		out = svc.SubmitV2(ctx, token, encode(map[string]any{"schemaVersion": 2, "requestId": application.ID(), "idempotencyKey": q.Key, "action": "upgrade", "cardKey": q.App, "targetVersion": q.Version, "expectedRevision": q.Revision, "options": opts}))
	case "status":
		if (q.Key == "") == (q.ID == "") || q.App != "" || q.Version != "" || q.Proof != "" || q.Revision != "" || q.Idle != nil {
			return fail("INVALID_ARGUMENT")
		}
		out = svc.UpgradeV2(ctx, token, "status", encode(map[string]string{"idempotencyKey": q.Key, "operationId": q.ID}))
	default:
		return fail("INVALID_ARGUMENT")
	}
	var data map[string]any
	if json.Unmarshal(out.Data, &data) != nil || data == nil || out.Status >= 500 {
		return fail("UPGRADE_UNCONFIRMED")
	}
	if out.Status != 200 && out.Status != 202 {
		switch out.Status {
		case 401, 403:
			return fail("PERMISSION_DENIED")
		}
		if q.Phase == "apply" && data["status"] == "rejected" {
			return fail("UPGRADE_REJECTED")
		}
		return fail("UPGRADE_UNAVAILABLE")
	}
	return result(false, data)
}
