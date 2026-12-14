package application

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func TestShotInputCapabilitiesNeverSendProjectOrImage(t *testing.T) {
	const id = "01900000-0000-7000-8000-000000000001"
	p := project.Principal{SubjectID: id, OrganizationID: id, RequestID: id}
	target := shotInputTarget{id, id, "ep", "scene", "shot", id, id}
	input, _ := json.Marshal(target)
	g := &runTestGateway{call: func(name string, args map[string]any, principal project.Principal, scope string) any {
		if name != "image.capabilities" || len(args) > 0 || p != principal || scope != "" {
			t.Fatal("unexpected external call")
		}
		return map[string]any{"import": map[string]any{"formats": []string{"image/png"}, "max_image_bytes": 100, "max_single_call_bytes": 40, "max_chunk_bytes": 10}, "secret": "not for the page"}
	}}
	for _, tc := range []struct {
		mt    string
		size  int
		state string
	}{
		{"image/png", 40, "single"}, {"image/png", 41, "chunked"}, {"image/png", 101, "too_large"}, {"image/gif", 40, "unsupported"},
	} {
		source, _ := json.Marshal(map[string]any{"target": target, "mime": tc.mt, "size": tc.size})
		got, err := inspectImageInput(t.Context(), g, p, input, source)
		if err != nil || !strings.Contains(string(got), tc.state) || strings.Contains(string(got), "secret") {
			t.Fatal("input result", tc.state, err)
		}
		if _, err = inspectImageInput(t.Context(), g, p, []byte(strings.Replace(string(input), "scene\":\"scene", "scene\":\"other", 1)), source); err == nil {
			t.Fatal("different scene")
		}
		unavailable, err := inspectImageInput(t.Context(), nil, p, input, source)
		if err != nil || !strings.Contains(string(unavailable), "unknown") {
			t.Fatal("unavailable")
		}
	}
	if g.calls.Load() != 4 {
		t.Fatal("unexpected calls")
	}
}
