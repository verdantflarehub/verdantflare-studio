package mcp

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestDirectorUsage(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	p := project.Principal{SubjectID: id(), OrganizationID: id(), RequestID: id()}
	marker := "0.1.4:" + strings.Repeat("b", 64) + ":" + strings.Repeat("a", 32)
	params := json.RawMessage(`{"_meta":{"ai.verdantflare/director":"` + marker + `","user":"private"}}`)
	for _, tc := range []struct {
		label  string
		wire   json.RawMessage
		arg    any
		tool   string
		expect string
	}{
		{"script", params, nil, "video.create", "meta"},
		{"host", nil, marker, "project.open", "argument"},
		{"ambiguous", params, marker, "project.list", ""},
		{"invalid", nil, marker + " private", "project.open", ""},
		{"foreign", nil, marker, "image.create", ""},
		{"old", nil, nil, "project.list", ""},
		{"unknown", params, nil, "project.private", ""},
	} {
		buf.Reset()
		args := map[string]any{"name": "private"}
		if tc.arg != nil {
			args[directorArg] = tc.arg
		}
		d := DirectorMarker(tc.wire, tc.tool, args)
		d.Record(t.Context(), p, tc.tool, 403)
		if _, ok := args[directorArg]; ok != (tc.arg != nil && !projectEntry(tc.tool)) || args["name"] != "private" {
			t.Fatal(tc.label, "wrong payload")
		}
		if tc.expect == "" {
			if buf.Len() != 0 {
				t.Fatal(tc.label, "unexpected attribution")
			}
			continue
		}
		var ev map[string]any
		if json.Unmarshal(buf.Bytes(), &ev) != nil || ev["version"] != "0.1.4" || ev["source"] != tc.expect || ev["status"] != float64(403) || ev["request_id"] != p.RequestID || ev["subject_ref"] != directorRef(p.SubjectID) {
			t.Fatal(tc.label)
		}
		for _, bad := range []string{"private", p.SubjectID, p.OrganizationID} {
			if strings.Contains(buf.String(), bad) {
				t.Fatal("sensitive data logged")
			}
		}
	}
	buf.Reset()
	DirectorUsage{}.Record(t.Context(), p, "project.create", 403)
	if !strings.Contains(buf.String(), "unattributed") || strings.Contains(buf.String(), "version") {
		t.Fatal("legacy misattributed")
	}
	buf.Reset()
	DirectorMarker(params, "project.open", nil).Record(t.Context(), project.Principal{}, "project.open", 200)
	if buf.Len() != 0 {
		t.Fatal("unauthenticated")
	}
}

func TestDirectorSchemaIsolation(t *testing.T) {
	props := map[string]any{"limit": map[string]any{"type": "integer"}}
	schema := map[string]any{"type": "object", "properties": props}
	orig := []ToolDefinition{{Name: "project.list", InputSchema: schema}, {Name: "image.create", InputSchema: schema}}
	tools := WithDirectorMarker(orig)
	if tools[0].InputSchema["properties"].(map[string]any)[directorArg] == nil || props[directorArg] != nil || tools[1].InputSchema["properties"].(map[string]any)[directorArg] != nil {
		t.Fatal("unexpected schema mutation")
	}
}
