package application

import (
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"testing"
)

func TestRefVSRRoleScope(t *testing.T) {
	for _, role := range []string{"refvsr_preview", "refvsr_output", "refvsr_first", "refvsr_reference_4", "refvsr_source"} {
		if !videoRoleAllowed("video-refvsr", role) || videoRoleAllowed("video-mcp", role) || videoRoleAllowed("tela", role) {
			t.Fatal(role)
		}
	}
	for _, role := range []string{"", "corrected", "original", "refvsr_reference_5", "refvsr_source/../output"} {
		if videoRoleAllowed("video-refvsr", role) {
			t.Fatal(role)
		}
	}
	if mcp.RefVSRMIME("refvsr_output", "image/png") || mcp.RefVSRMIME("refvsr_reference", "video/mp4") || !mcp.RefVSRMIME("refvsr_source", "video/mp4") {
		t.Fatal("media role mismatch")
	}
}
