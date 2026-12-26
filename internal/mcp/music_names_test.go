package mcp

import (
	"net/http"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

func TestMusicMigrationPinnedDesktop(t *testing.T) {
	regs := desktopAudioRegistrations(t, "https://audio.test/mcp")
	legacy := desktopAudioFixturePolicy(t, regs)
	r := regs["music"]
	for _, domain := range desktopMusicDomains {
		if domain == "music" {
			continue
		}
		for _, tool := range regs[domain].Tools {
			if public, ok := musicRenames[tool.Name]; ok {
				tool.Name = public
				r.Tools = append(r.Tools, tool)
			}
		}
		delete(regs, domain)
	}
	regs["music"] = r
	g := &Gateway{httpClient: &http.Client{}, services: regs}
	c := &desktopconnection.CredentialConsumer{}
	if _, err := NewDesktopAudio(g, c, legacy); err == nil {
		t.Fatal("legacy digest accepted new tools")
	}
	d, err := NewDesktopAudio(g, c, desktopAudioFixturePolicy(t, regs))
	if err != nil {
		t.Fatal(err)
	}
	// The legacy Speech snapshot also contains two retired triple-based inputs.
	if len(d.definitions) != 31 || d.definitions["speech.create"].Name != "" || d.definitions["speech.rate_content"].Name != "" {
		t.Fatal(len(d.definitions))
	}
	for old, public := range musicRenames {
		if !audioToolAllowed(public) || d.registeredName(old) != public || d.registeredName(public) != public {
			t.Fatal(old)
		}
		if _, found := d.definitions[old]; found {
			t.Fatal("duplicate", old)
		}
		if musicTool(old) != musicTool(public) {
			t.Fatal("link projection differs", old)
		}
	}
	for _, n := range []string{"workflow.preflight", "music.workflow.preflight"} {
		if _, err := d.arguments(n, []byte(`{"workflow":"generate"}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := d.arguments(n, []byte(`{"workflow":true}`)); err == nil {
			t.Fatal(n)
		}
	}
	for _, n := range []string{"asset.import", "music.asset.import", "music.cover_from_score", "music.voice.unknown"} {
		if _, ok := d.definitions[n]; ok {
			t.Fatal(n)
		}
	}
	bind := ToolDefinition{Name: "music.audio.bind", Description: "Bind verified WAV", InputSchema: map[string]any{"type": "object"}}
	r.Tools = append(r.Tools, bind)
	regs["music"] = r
	if d.current() != nil || !audioToolAllowed(bind.Name) {
		t.Fatal("prior pin disturbed")
	}
	old, err := NewDesktopAudio(g, c, d.policy)
	if err != nil || old.definitions[bind.Name].Name != "" {
		t.Fatal("old pin expanded", err)
	}
	_, version, sum, err := audioDefinitionsFor(regs, true, true)
	if err != nil {
		t.Fatal(err)
	}
	policy := d.policy
	policy.Music = DesktopDomainPolicy{version, sum}
	next, err := NewDesktopAudio(g, c, policy)
	if err != nil || next.definitions[bind.Name].Name == "" {
		t.Fatal("binding pin not honored", err)
	}
	r.Tools = append(r.Tools, budgetFixture("music"))
	regs["music"] = r
	if next.current() != nil {
		t.Fatal("binding catalog changed")
	}
	base, _, _, err := audioDefinitionsFor(regs, true, true)
	if err != nil {
		t.Fatal(err)
	}
	_, policy.Music.ToolsSHA256, err = withBudgetDefinition(r, base)
	if err != nil {
		t.Fatal(err)
	}
	expanded, err := NewDesktopAudio(g, c, policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = expanded.arguments("music.budget", []byte(`{"tool":"voice.train","arguments":{}}`)); err != nil {
		t.Fatal(err)
	}
	r.Tools = r.Tools[:len(r.Tools)-1]
	regs["music"] = r
	if expanded.current() == nil {
		t.Fatal("missing budget accepted")
	}
	r.Tools = r.Tools[:len(r.Tools)-1]
	regs["music"] = r
	if next.current() == nil {
		t.Fatal("missing binding accepted")
	}
	r.Tools = r.Tools[:len(r.Tools)-1]
	regs["music"] = r
	if d.current() == nil {
		t.Fatal("missing registration")
	}
}

func TestMusicInvocationUsesOnlySelectedCatalog(t *testing.T) {
	if len(musicRenames) != 14 {
		t.Fatal(musicRenames)
	}
	for old, current := range musicRenames {
		for _, input := range []string{old, current} {
			for _, registered := range []string{old, current} {
				got, _, _, err := UnwrapInvocation([]ToolDefinition{{Name: registered}}, map[string]any{"name": input, "arguments": map[string]any{}})
				if err != nil || got != registered {
					t.Fatal(input, registered, got, err)
				}
			}
			if ResolveMusicName(input, nil) != "" || ResolveMusicName(input, []ToolDefinition{{Name: old}, {Name: current}}) != "" {
				t.Fatal("unavailable or ambiguous alias", input)
			}
		}
	}
	if IsMusicRename("asset.import") || IsMusicRename("music.unknown") {
		t.Fatal("unexpected rename")
	}
}
