package desktopoauth

import "testing"

func TestClaudeReturn(t *testing.T) {
	h := SiteHTTP{origin: "https://studio.example"}
	suffix := "?state=abc&code=test&iss=https://studio.example/identity/mcp/oauth"
	if !h.validReturn("http://localhost:55000/callback" + suffix) {
		t.Fatal("rejected localhost")
	}
	for _, bad := range []string{"http://localhost:55000/oauth/callback", "http://localhost:0/callback", "http://localhost.example:55000/callback", "http://localhost:5555/callback/", "http://user@localhost:5555/callback", "http://LOCALHOST:1234/callback"} {
		if h.validReturn(bad + suffix) {
			t.Fatal(bad)
		}
	}
}
