package desktopoauth

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

func requireMCPResource(t *testing.T, body []byte, c desktopconnection.Connection) {
	t.Helper()
	var out struct {
		SchemaVersion int `json:"schema_version"`
		desktopconnection.Connection
		MCPResource string `json:"mcp_resource"`
	}
	if json.Unmarshal(body, &out) != nil || out.SchemaVersion != 1 || out.ConnectionID != c.ConnectionID || out.Revision != c.Revision || out.MCPResource != "https://studio.example.invalid/mcp/desktop/"+c.ConnectionID || out.ConfigSHA256 != nil {
		t.Fatal("resource is not the actual connection at the controlled origin")
	}
}

func TestConnectionHTTPMCPResourceDetailsAndWriteCompatibility(t *testing.T) {
	for _, enhanced := range []bool{false, true} {
		name := "basic"
		if enhanced {
			name = "material"
		}
		t.Run(name, func(t *testing.T) {
			f := newConnectionHTTPFixture(t)
			if enhanced {
				enableVerificationFixture(t, f)
			}
			w := f.call(t, f.req("POST", ConnectionHTTPRoot, f.create))
			var first desktopconnection.Connection
			if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &first) != nil || strings.Contains(w.Body.String(), `"mcp_resource"`) {
				t.Fatal("create response changed")
			}
			f.create.DeviceID = "second-device"
			second := f.makeConnection(t)
			for _, c := range []desktopconnection.Connection{first, second} {
				r := f.req("GET", ConnectionHTTPRoot+"/"+c.ConnectionID, nil)
				r.Header.Set("Forwarded", `host=spoof.example.invalid;proto=http`)
				r.Header.Set("X-Forwarded-Host", "spoof.example.invalid")
				r.Header.Set("X-Forwarded-Proto", "http")
				w = f.call(t, r)
				if w.Code != 200 || w.Header().Get("ETag") != `"1"` {
					t.Fatal("detail failed or changed revision", w.Code)
				}
				requireMCPResource(t, w.Body.Bytes(), c)
				var fields map[string]json.RawMessage
				_ = json.Unmarshal(w.Body.Bytes(), &fields)
				if enhanced {
					var projection desktopconnection.MaterialProjection
					if json.Unmarshal(w.Body.Bytes(), &projection) != nil || projection.Verification != nil || len(projection.Checks) != 4 || string(fields["verification"]) != "null" {
						t.Fatal("resource fabricated or removed material")
					}
					for _, check := range projection.Checks {
						if check.Status != "pending" || check.Observations == nil || len(check.Observations) != 0 {
							t.Fatal("resource promoted a pending check")
						}
					}
				} else if fields["verification"] != nil || fields["checks"] != nil {
					t.Fatal("basic detail changed its material contract")
				}
			}
			w = f.call(t, f.req("GET", ConnectionHTTPRoot, nil))
			if w.Code != 200 || strings.Contains(w.Body.String(), `"mcp_resource"`) {
				t.Fatal("list acquired a detail-only resource")
			}
			r := f.req("PATCH", ConnectionHTTPRoot+"/"+first.ConnectionID, map[string]string{"label": "Changed"})
			r.Header.Set("If-Match", `"1"`)
			w = f.call(t, r)
			if w.Code != 200 || w.Header().Get("ETag") != `"2"` || strings.Contains(w.Body.String(), `"mcp_resource"`) {
				t.Fatal("patch response changed")
			}
			first.Revision = 2
			w = f.call(t, f.req("GET", ConnectionHTTPRoot+"/"+first.ConnectionID, nil))
			if w.Code != 200 || w.Header().Get("ETag") != `"2"` {
				t.Fatal("updated detail lost actual ETag")
			}
			requireMCPResource(t, w.Body.Bytes(), first)
		})
	}
}

func TestConnectionHTTPMCPResourceRejectedReadsDoNotExposeAddress(t *testing.T) {
	for _, enhanced := range []bool{false, true} {
		name := "basic"
		if enhanced {
			name = "material"
		}
		t.Run(name, func(t *testing.T) {
			f := newConnectionHTTPFixture(t)
			if enhanced {
				enableVerificationFixture(t, f)
			}
			c := f.makeConnection(t)
			path := ConnectionHTTPRoot + "/" + c.ConnectionID
			deny := func(r *http.Request, status int) {
				t.Helper()
				w := f.call(t, r)
				if w.Code != status || w.Header().Get("ETag") != "" || strings.Contains(w.Body.String(), "mcp_resource") || strings.Contains(w.Body.String(), "/mcp/desktop/") || strings.Contains(w.Body.String(), c.ConnectionID) {
					t.Fatal("rejected read exposed a resource", w.Code, status)
				}
			}
			for _, change := range []func(*http.Request){
				func(r *http.Request) { r.Host = "spoof.example.invalid" },
				func(r *http.Request) { r.Header.Del("X-CSRF-Token") },
				func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
				func(r *http.Request) { r.Header.Set("Authorization", "Bearer fixture") },
			} {
				r := f.req("GET", path, nil)
				change(r)
				deny(r, 403)
			}
			deny(f.req("GET", path+"?resource=https://spoof.example.invalid", nil), 400)
			identity := f.session.identity
			f.session.identity.SubjectID = browserTestID()
			deny(f.req("GET", path, nil), 404)
			f.session.identity = identity
			f.session.identity.OrganizationID = browserTestID()
			deny(f.req("GET", path, nil), 404)
			f.session.identity = identity
			f.session.revoked = true
			deny(f.req("GET", path, nil), 401)
			f.session.revoked = false
			r := f.req("DELETE", path, struct{}{})
			r.Header.Set("If-Match", `"1"`)
			w := f.call(t, r)
			if w.Code != 202 || strings.Contains(w.Body.String(), `"mcp_resource"`) {
				t.Fatal("delete changed response or failed", w.Code)
			}
			deny(f.req("GET", path, nil), 404)
		})
	}
}

func TestConnectionHTTPMCPResourceRealTLSWithUnverifiedMaterial(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableVerificationFixture(t, f)
	c := f.makeConnection(t)
	v, e := f.h.verifications.Start(t.Context(), f.business, browserTestID(), c.ConnectionID, 1, strings.Repeat("c", 64))
	if e != nil {
		t.Fatal(e)
	}
	o := desktopconnection.ObservationRequest{ObservationID: browserTestID(), Kind: "connected", EvidenceRef: desktopconnection.EvidenceRef{StoreID: browserTestID(), ArtifactID: browserTestID(), VersionID: browserTestID()}, EvidenceSHA256: strings.Repeat("d", 64)}
	if _, _, e = f.h.verifications.AddLocalEvidence(t.Context(), f.business, c.ConnectionID, v.VerificationID, o); e != nil {
		t.Fatal(e)
	}
	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	r := f.req("GET", ConnectionHTTPRoot+"/"+c.ConnectionID, nil)
	r.URL.Scheme, r.URL.Host = "https", strings.TrimPrefix(server.URL, "https://")
	r.RequestURI = ""
	res, e := server.Client().Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	body, e := io.ReadAll(res.Body)
	if e != nil || res.StatusCode != 200 || res.Header.Get("ETag") != `"1"` || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "no-referrer" || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("TLS read changed response boundary", res.StatusCode, e)
	}
	requireMCPResource(t, body, c)
	var p desktopconnection.MaterialProjection
	if json.Unmarshal(body, &p) != nil || p.Verification == nil || p.Verification.VerificationID != v.VerificationID || len(p.Checks) != 4 || p.Checks[2].Kind != "connected" || p.Checks[2].Status != "reported_unverified" || len(p.Checks[2].Observations) != 1 || p.Checks[2].Observations[0].ObservationRequest != o {
		t.Fatal("resource lost or promoted unverified material")
	}
	for _, marker := range []string{`"pass"`, "host_verified", "context_sha256", "identity_sha256", "csrf_token", "access_token"} {
		if strings.Contains(string(body), marker) {
			t.Fatal("detail leaked private binding or invented trust")
		}
	}
}
