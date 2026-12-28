package appcenter

import "testing"

func TestMuseIcon(t *testing.T) {
	for _, candidate := range []string{"", "brand:vf", "brand:muse"} {
		if got := ResolveIconRef("muse", Text("vf"), candidate); got == nil || *got != "brand:muse" {
			t.Fatalf("Muse icon unresolved with %q", candidate)
		}
	}
	if got := ResolveIconRef("other", Text("vf"), "brand:vf"); got == nil || *got != "brand:vf" {
		t.Fatal("unrelated publisher fallback changed")
	}
}
