package application

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Core 0038 adds non-secret station_name and identity_kind. Strict decoding
// must accept them, still accept an older Core that omits them, and keep
// rejecting unknown or duplicated fields.
func TestIdentityAcceptsAccountSettingsFieldsAndOlderCore(t *testing.T) {
	identity := dashboardIdentityFixture()
	legacy := identityJSON(identity)
	if strings.Contains(legacy, "station_name") || strings.Contains(legacy, "identity_kind") {
		t.Fatal("fixture must model an older Core")
	}
	current := strings.Replace(legacy, `"policy_version":1`, `"policy_version":1,"station_name":"Lab 服务器","identity_kind":"local_password"`, 1)
	for name, tc := range map[string]struct {
		payload string
		want    int
	}{
		"older-core":         {legacy, 200},
		"new-fields":         {current, 200},
		"federated":          {strings.Replace(current, "local_password", "federated", 1), 200},
		"unknown-field":      {strings.Replace(current, `"identity_kind"`, `"identity_secret":"x","identity_kind"`, 1), 503},
		"duplicate-new-key":  {strings.Replace(current, `"identity_kind"`, `"station_name":"Other","identity_kind"`, 1), 503},
		"wrong-type-new-key": {strings.Replace(current, `"station_name":"Lab 服务器"`, `"station_name":7`, 1), 503},
	} {
		t.Run(name, func(t *testing.T) {
			payload, status, calls := tc.payload, 200, 0
			station := identityStation(t, &payload, &status, &calls)
			got, code := station.verifiedIdentity(context.Background(), "test-session", identity.RequestID)
			if code != tc.want {
				t.Fatalf("got %d want %d", code, tc.want)
			}
			if name == "new-fields" && (got.StationName != "Lab 服务器" || got.IdentityKind != "local_password") {
				t.Fatal("new identity fields lost", got.StationName, got.IdentityKind)
			}
			// MCP authentication stays per-request: two calls, two Core reads.
			if tc.want == 200 {
				if _, _, code := station.PrincipalWithAdmin(context.Background(), "test-session", identity.RequestID); code != 200 || calls != 2 {
					t.Fatal("principal not revalidated", code, calls)
				}
			}
		})
	}
}

// /api/me relays Core's identity document; the new non-secret fields reach the
// browser untouched while tokens stay server-side.
func TestAPIMeRelaysAccountSettingsFields(t *testing.T) {
	body := `{"user_id":"u","station_name":"Lab","identity_kind":"federated","access_token":"secret"}`
	station := &Station{base: "https://station.invalid", client: &http.Client{Transport: dashboardIdentityTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/identity/me" {
			t.Fatal("unexpected path", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
	out := station.Call(context.Background(), "test-session", Request{Path: "me", Method: "GET"})
	got := string(out.Data)
	if out.Status != 200 || !strings.Contains(got, `"station_name":"Lab"`) || !strings.Contains(got, `"identity_kind":"federated"`) || strings.Contains(got, "secret") {
		t.Fatal("wrong /api/me relay", out.Status, got)
	}
}

func TestParseRevisionTag(t *testing.T) {
	for tag, want := range map[string]int64{`"1"`: 1, `"42"`: 42, `"9007199254740991"`: MaxSafeRevision} {
		if got, ok := ParseRevisionTag(tag); !ok || got != want {
			t.Fatal("valid tag rejected", tag)
		}
	}
	for _, tag := range []string{"", `"0"`, `"01"`, `W/"1"`, `*`, `1`, `"1`, `"-1"`, `"1.0"`, `"9007199254740992"`, `"99999999999999999999"`, `"1","2"`} {
		if _, ok := ParseRevisionTag(tag); ok {
			t.Fatal("invalid tag accepted", tag)
		}
	}
}

func TestPasswordChangeValidation(t *testing.T) {
	ok := PasswordChange{CurrentPassword: "x", NewPassword: "密码密码密码密码密码密码"}
	if !ok.Valid() {
		t.Fatal("12 Unicode characters rejected")
	}
	for name, p := range map[string]PasswordChange{
		"empty-current": {"", "new-password-123"},
		"long-current":  {strings.Repeat("a", 73), "new-password-123"},
		"short-new":     {"old", "elevenchars"},
		"long-new":      {"old", strings.Repeat("密", 25)}, // 75 bytes
		"same":          {"new-password-123", "new-password-123"},
		"invalid-utf8":  {"old", "new-password-12\xff"},
	} {
		if p.Valid() {
			t.Fatal(name, "accepted")
		}
	}
}

func TestServerSettingsExactUpstreamAndVersion(t *testing.T) {
	var seen *http.Request
	var seenBody string
	respond := `{"station_id":"019abd45-0000-7000-8000-000000000001","display_name":"","effective_name":"Org 服务器","core_version":"0.3.94","revision":7,"updated_at":"2026-12-10T08:00:00.123456Z"}`
	station := &Station{base: "https://station.invalid", client: &http.Client{Transport: dashboardIdentityTransport(func(r *http.Request) (*http.Response, error) {
		seen = r
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			seenBody = string(b)
		}
		h := make(http.Header)
		h.Set("ETag", `"7"`)
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(respond)), Request: r}, nil
	})}}
	out := station.ServerSettings(context.Background(), "tok", http.MethodGet, "", nil, "")
	if out.Status != 200 || out.ETag != `"7"` || !strings.Contains(string(out.Data), `"studio_version":"dev"`) || !strings.Contains(string(out.Data), `"display_name":""`) {
		t.Fatal("wrong read", out.Status, string(out.Data))
	}
	if seen.Method != "GET" || seen.URL.Path != "/station/settings/v1" || seen.Header.Get("Authorization") != "Bearer tok" || seenBody != "" {
		t.Fatal("wrong upstream read")
	}
	out = station.ServerSettings(context.Background(), "tok", http.MethodPut, `"6"`, &ServerSettingsUpdate{DisplayName: ""}, "0.5.271")
	if out.Status != 200 || !strings.Contains(string(out.Data), `"studio_version":"0.5.271"`) || seen.Method != "PUT" || seen.Header.Get("If-Match") != `"6"` || seenBody != `{"display_name":""}` {
		t.Fatal("wrong write", out.Status, string(out.Data), seenBody)
	}
	if out := station.ServerSettings(context.Background(), "tok", http.MethodPut, `W/"6"`, &ServerSettingsUpdate{}, ""); out.Status != 400 {
		t.Fatal("weak If-Match reached Core")
	}
	if out := station.ServerSettings(context.Background(), "", http.MethodGet, "", nil, ""); out.Status != 401 {
		t.Fatal("anonymous read reached Core")
	}
}

func TestMCPCredentialActionsMapToExactCoreRoutes(t *testing.T) {
	const id = "019abd45-1234-7123-8123-123456789abc"
	var seen *http.Request
	var seenBody string
	station := &Station{base: "https://station.invalid", client: &http.Client{Transport: dashboardIdentityTransport(func(r *http.Request) (*http.Response, error) {
		seen = r
		b, _ := io.ReadAll(r.Body)
		seenBody = string(b)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"credential_id":"` + id + `","expires_at":"2999-01-01T00:00:00Z"}`)), Request: r}, nil
	})}}
	for _, tc := range []struct {
		action, revision, key, method, path, body string
	}{
		{MCPCredentialList, "", "", "GET", "/identity/mcp-credentials/v1", ""},
		{MCPCredentialCreate, "", id, "POST", "/identity/mcp-credentials/v1", `{"label":"k","ttl_days":90}`},
		{MCPCredentialRevoke, `"2"`, "", "POST", "/identity/mcp-credentials/v1/" + id + "/revoke", "{}"},
		{MCPCredentialProbe, "", "", "POST", "/identity/mcp-credentials/v1/" + id + "/probe", "{}"},
		{MCPCredentialDelete, `"3"`, "", "DELETE", "/identity/mcp-credentials/v1/" + id, ""},
	} {
		credential := id
		if tc.action == MCPCredentialList || tc.action == MCPCredentialCreate {
			credential = ""
		}
		var body []byte
		if tc.body != "" {
			body = []byte(tc.body)
		}
		out := station.MCPCredentials(context.Background(), "tok", tc.action, credential, tc.key, tc.revision, "", body)
		if out.Status != 200 || seen.Method != tc.method || seen.URL.Path != tc.path || seenBody != tc.body || seen.Header.Get("If-Match") != tc.revision || seen.Header.Get("Idempotency-Key") != tc.key {
			t.Fatalf("%s: wrong upstream %s %s %q", tc.action, seen.Method, seen.URL.Path, seenBody)
		}
		if (tc.method == "POST") != (seen.Header.Get("Content-Type") == "application/json") {
			t.Fatalf("%s: wrong content type", tc.action)
		}
	}
	if got, out := station.MCPCredentialProbe(context.Background(), "tok", id); out.Status != 200 || got.CredentialID != id {
		t.Fatal("probe parse failed", out.Status)
	}
	for name, out := range map[string]Result{
		"probe-with-revision":  station.MCPCredentials(context.Background(), "tok", MCPCredentialProbe, id, "", `"1"`, "", []byte("{}")),
		"revoke-with-key":      station.MCPCredentials(context.Background(), "tok", MCPCredentialRevoke, id, id, `"1"`, "", []byte("{}")),
		"delete-with-body":     station.MCPCredentials(context.Background(), "tok", MCPCredentialDelete, id, "", `"1"`, "", []byte("{}")),
		"delete-without-match": station.MCPCredentials(context.Background(), "tok", MCPCredentialDelete, id, "", "", "", nil),
		"bad-id":               station.MCPCredentials(context.Background(), "tok", MCPCredentialProbe, "x", "", "", "", []byte("{}")),
	} {
		if out.Status != 400 {
			t.Fatal(name, "accepted", out.Status)
		}
	}
}
