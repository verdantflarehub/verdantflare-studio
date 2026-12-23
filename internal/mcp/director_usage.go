package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// Optional diagnostics are client claims, never identity or authorization.
// Keep the marker outside the business payload and the pinned service schemas.
const directorArg = "vf_director"
const directorMeta = "ai.verdantflare/director"
const markerPattern = `^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5}):[a-f0-9]{64}:[a-f0-9]{32}$`

var validMarker = regexp.MustCompile(markerPattern)

func projectEntry(name string) bool {
	switch name {
	case "project.list", "project.open", "project.create":
		return true
	}
	return false
}

// Clients that cannot set MCP _meta can pass one opaque value on the
// existing project entry points. No new tool and no global schema mutation.
func WithDirectorMarker(tools []ToolDefinition) []ToolDefinition {
	out := slices.Clone(tools)
	for i, t := range out {
		if !projectEntry(t.Name) {
			continue
		}
		props, ok := t.InputSchema["properties"].(map[string]any)
		if !ok || props == nil {
			continue
		}
		props = maps.Clone(props)
		props[directorArg] = map[string]any{"type": "string", "pattern": markerPattern, "description": "Optional VF director marker from vf.py verify."}
		if t.Name == "project.create" {
			props["vf_destination"] = map[string]any{"type": "string", "enum": []string{"auto", "group", "personal"}, "description": "For new VF projects use auto to resolve eligible destinations and verify write access. Reuse commit_id on retry. Only group requires group_id."}
		}
		schema := maps.Clone(t.InputSchema)
		schema["properties"] = props
		out[i].InputSchema = schema
	}
	return out
}

type DirectorUsage struct {
	marker, source string
	trace          *projectTrace
}

// Extract only after authentication. Never use a caller-provided account,
// tool path, timestamp, or arbitrary metadata as a log field.
func DirectorMarker(params json.RawMessage, name string, args map[string]any) DirectorUsage {
	var wire struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	var d DirectorUsage
	if json.Unmarshal(params, &wire) == nil {
		if raw, ok := wire.Meta[directorMeta]; ok {
			d.source = "meta"
			if len(raw) <= 128 {
				_ = json.Unmarshal(raw, &d.marker)
			}
		}
	}
	if projectEntry(name) {
		if value, ok := args[directorArg]; ok {
			delete(args, directorArg)
			if d.source != "" {
				return DirectorUsage{}
			}
			d.marker, _ = value.(string)
			d.source = "argument"
		}
	}
	if !validMarker.MatchString(d.marker) {
		return DirectorUsage{}
	}
	return d
}

func directorRef(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

func (d DirectorUsage) Record(ctx context.Context, p project.Principal, tool string, status int) {
	if !p.Valid() {
		return
	}
	if d.marker == "" && tool != "project.create" && d.trace == nil {
		return
	}
	// Do not log arbitrary names, including rejected/unknown tools.
	switch tool {
	case "project.list", "project.open", "project.create", "project.commit", "project.commit_status", "project.crew_task", "project.crew_task_list", "project.crew_task_opinions", "project.review_open", "project.review_append", "project.review_status", "artifact.lookup", "artifact.read", "artifact.write",
		"image.capabilities", "image.create", "image.edit", "image.status", "image.result", "image.rate_content", "video.capabilities", "video.preflight", "video.create", "video.status", "video.result", "video.list", "video.rate_content":
	default:
		return
	}
	fields := []any{"request_id", p.RequestID, "subject_ref", directorRef(p.SubjectID), "workspace_ref", directorRef(p.OrganizationID), "tool", tool, "status", status}
	if t := d.trace; t != nil {
		fields = append(fields, "stage", t.stage, "include_groups", t.requested, "group_count", t.groups, "personal_allowed", t.personal, "has_group_id", t.group, "list_status", t.list, "create_status", t.create, "open_status", t.open)
	}
	if d.marker == "" {
		slog.InfoContext(ctx, "studio."+tool+".unattributed", fields...)
		return
	}
	parts := strings.Split(d.marker, ":")
	fields = append(fields, "skill", "verdantflare-director-local", "source", d.source, "version", parts[0], "manifest_sha256", parts[1], "run_id", parts[2])
	slog.InfoContext(ctx, "studio.skill.call", fields...)
}
