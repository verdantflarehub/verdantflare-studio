package mcp

import (
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"net/http"
	"testing"
)

func budgetFixture(domain string) ToolDefinition {
	return ToolDefinition{Name: domain + ".budget", Description: "Estimate only", InputSchema: map[string]any{
		"type": "object", "required": []string{"tool", "arguments"}, "properties": map[string]any{"tool": map[string]any{"type": "string"}, "arguments": map[string]any{"type": "object"}}}}
}

func TestDesktopMediaBudgetRequiresNewPin(t *testing.T) {
	for _, r := range []ServiceRegistration{desktopImageRegistration(t), desktopVideoRegistration(t)} {
		base := imageDefinitions
		if r.Domain == "video" {
			base = videoDefinitions
		}
		original, prior, err := base(r)
		if err != nil {
			t.Fatal(err)
		}
		r.Tools = append(r.Tools, budgetFixture(r.Domain))
		old, digest, err := pinnedMediaDefinitions(r, prior, base)
		if err != nil || digest != prior || len(old) != len(original) {
			t.Fatal("prior catalog expanded")
		}
		next, sum, err := withBudgetDefinition(r, original)
		if err != nil || len(next) != len(old)+1 || sum == digest {
			t.Fatal("invalid expanded catalog")
		}
		g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{r.Domain: r}}
		c := &desktopconnection.CredentialConsumer{}
		var args func(string, []byte) (map[string]any, error)
		if r.Domain == "image" {
			d, err := NewDesktopImage(g, c, DesktopImagePolicy{r.Version, sum})
			if err != nil {
				t.Fatal(err)
			}
			args = d.arguments
		} else {
			d, err := NewDesktopVideo(g, c, DesktopVideoPolicy{r.Version, sum})
			if err != nil {
				t.Fatal(err)
			}
			args = d.arguments
		}
		for _, op := range []string{".create", ".budget", ".hidden"} {
			_, err := args(r.Domain+".budget", []byte("{\"tool\":\""+r.Domain+op+"\",\"arguments\":{}}"))
			if (err == nil) != (op == ".create") {
				t.Errorf("%s%s: %v", r.Domain, op, err)
			}
		}
	}
}
