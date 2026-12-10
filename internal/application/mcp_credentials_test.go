package application

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPCredentialsSecretAndActionForwarding(t *testing.T) {
	id := "019abd45-1234-7123-8123-123456789abc"
	var seenMethod, seenPath, seenBody, seenIfMatch, seenIdem string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethod = r.Method
		seenPath = r.URL.RequestURI()
		raw, _ := io.ReadAll(r.Body)
		seenBody = string(raw)
		seenIfMatch = r.Header.Get("If-Match")
		seenIdem = r.Header.Get("Idempotency-Key")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"credential_id":"` + id + `","secret":"` + strings.Repeat("S", 43) + `"}`))
	}))
	defer core.Close()

	st, err := NewStation(core.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Valid secret reveal forwards exact POST /identity/mcp-credentials/v1/{id}/secret with {} and no If-Match/Idempotency-Key.
	out := st.MCPCredentials(ctx, "tok", MCPCredentialSecret, id, "", "", "", []byte("{}"))
	if out.Status != 200 || seenMethod != "POST" || seenPath != "/identity/mcp-credentials/v1/"+id+"/secret" || seenBody != "{}" || seenIfMatch != "" || seenIdem != "" {
		t.Fatalf("unexpected secret forwarding: status=%d method=%s path=%s body=%q ifMatch=%q idem=%q", out.Status, seenMethod, seenPath, seenBody, seenIfMatch, seenIdem)
	}

	// Secret reveal must reject If-Match, Idempotency-Key, cursor after, invalid ID, or non-empty JSON object.
	for _, bad := range []Result{
		st.MCPCredentials(ctx, "", MCPCredentialSecret, id, "", "", "", []byte("{}")),
		st.MCPCredentials(ctx, "tok", MCPCredentialSecret, "not-a-uuid", "", "", "", []byte("{}")),
		st.MCPCredentials(ctx, "tok", MCPCredentialSecret, id, id, "", "", []byte("{}")),
		st.MCPCredentials(ctx, "tok", MCPCredentialSecret, id, "", `"1"`, "", []byte("{}")),
		st.MCPCredentials(ctx, "tok", MCPCredentialSecret, id, "", "", id, []byte("{}")),
		st.MCPCredentials(ctx, "tok", MCPCredentialSecret, id, "", "", "", []byte(`{"x":1}`)),
		st.MCPCredentials(ctx, "tok", MCPCredentialRevoke, id, "", "", "", []byte("{}")),
	} {
		if bad.Status != 400 && bad.Status != 401 {
			t.Fatalf("expected 400/401 on invalid action input, got %d", bad.Status)
		}
	}
}
