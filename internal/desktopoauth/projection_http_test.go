package desktopoauth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

func TestMaterialProjectionHTTPDetailAndOriginalBoundary(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableVerificationFixture(t, f)
	c := f.makeConnection(t)
	path := ConnectionHTTPRoot + "/" + c.ConnectionID
	w := f.call(t, f.req("GET", path, nil))
	var out struct {
		SchemaVersion int `json:"schema_version"`
		desktopconnection.MaterialProjection
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.SchemaVersion != 1 || out.Verification != nil || len(out.Checks) != 4 || w.Header().Get("ETag") != `"1"` || out.ConfigSHA256 != nil {
		t.Fatal("pre-authorization detail projection failed", w.Code)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(w.Body.Bytes(), &fields) != nil || string(fields["verification"]) != "null" {
		t.Fatal("missing batch was omitted or forged")
	}
	for _, check := range out.Checks {
		if check.Status != "pending" || check.Observations == nil || len(check.Observations) != 0 {
			t.Fatal("missing material invented a verdict")
		}
	}
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("X-CSRF-Token") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		r := f.req("GET", path, nil)
		mutate(r)
		if w = f.call(t, r); w.Code != 403 {
			t.Fatal("projection bypassed original read boundary", w.Code)
		}
	}
	if w = f.call(t, f.req("GET", path+"?verification_id="+browserTestID(), nil)); w.Code != 400 {
		t.Fatal("caller selected another verification", w.Code)
	}
	f.session.identity.SubjectID = browserTestID()
	if w = f.call(t, f.req("GET", path, nil)); w.Code != 404 {
		t.Fatal("projection exposed another subject", w.Code)
	}
}

func TestMaterialListHTTPRealTLSAndOriginalBoundary(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableVerificationFixture(t, f)
	first := f.makeConnection(t)
	f.create.DeviceID = "other-device"
	second := f.makeConnection(t)
	batch, e := f.h.verifications.Start(t.Context(), f.business, browserTestID(), second.ConnectionID, 1, strings.Repeat("c", 64))
	if e != nil {
		t.Fatal(e)
	}
	o := desktopconnection.ObservationRequest{ObservationID: browserTestID(), Kind: "installed", EvidenceRef: desktopconnection.EvidenceRef{StoreID: browserTestID(), ArtifactID: browserTestID(), VersionID: browserTestID()}, EvidenceSHA256: strings.Repeat("d", 64)}
	if _, _, e = f.h.verifications.AddLocalEvidence(t.Context(), f.business, second.ConnectionID, batch.VerificationID, o); e != nil {
		t.Fatal(e)
	}
	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	read := func(path string) (desktopconnection.MaterialProjectionPage, []byte) {
		t.Helper()
		r := f.req("GET", path, nil)
		r.URL.Scheme, r.URL.Host = "https", strings.TrimPrefix(server.URL, "https://")
		r.RequestURI = ""
		res, e := server.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		body, e := io.ReadAll(res.Body)
		var out struct {
			SchemaVersion int `json:"schema_version"`
			desktopconnection.MaterialProjectionPage
		}
		if e != nil || res.StatusCode != 200 || json.Unmarshal(body, &out) != nil || out.SchemaVersion != 1 || res.Header.Get("ETag") != "" || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatal("TLS list failed or invented page ETag", res.StatusCode, e)
		}
		for _, marker := range []string{"context_sha256", "identity_sha256", "host_verified", `"pass"`, "business-fixture"} {
			if strings.Contains(string(body), marker) {
				t.Fatal("list exposed private bindings or invented verdict")
			}
		}
		return out.MaterialProjectionPage, body
	}
	page, _ := read(ConnectionHTTPRoot + "?limit=1")
	if len(page.Items) != 1 || page.NextCursor == "" || page.Items[0].ConnectionID != first.ConnectionID || page.Items[0].Verification != nil || len(page.Items[0].Checks) != 4 {
		t.Fatal("first TLS page not original unverified connection")
	}
	page, _ = read(ConnectionHTTPRoot + "?limit=1&cursor=" + page.NextCursor)
	if len(page.Items) != 1 || page.NextCursor != "" || page.Items[0].ConnectionID != second.ConnectionID || page.Items[0].Verification == nil || page.Items[0].Verification.VerificationID != batch.VerificationID || page.Items[0].Checks[0].Status != "reported_unverified" || page.Items[0].Checks[0].Observations[0].ObservationRequest != o || page.Items[0].ConfigSHA256 != nil {
		t.Fatal("second TLS page lost material or promoted client digest")
	}
	for _, mutate := range []func(*http.Request){func(r *http.Request) { r.Header.Del("X-CSRF-Token") }, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, func(r *http.Request) { r.Header.Set("Authorization", "Bearer fixture") }} {
		r := f.req("GET", ConnectionHTTPRoot, nil)
		mutate(r)
		if w := f.call(t, r); w.Code != 403 || strings.Contains(w.Body.String(), `"items"`) {
			t.Fatal("enhanced list bypassed browser boundary", w.Code)
		}
	}
	for _, q := range []string{"?limit=01", "?limit=1&limit=2", "?verification_id=" + batch.VerificationID} {
		if w := f.call(t, f.req("GET", ConnectionHTTPRoot+q, nil)); w.Code != 400 {
			t.Fatal("caller selected unsupported list context", w.Code)
		}
	}
	f.session.identity.SubjectID = browserTestID()
	page, body := read(ConnectionHTTPRoot)
	if page.Items == nil || len(page.Items) != 0 || !strings.Contains(string(body), `"items":[]`) {
		t.Fatal("empty list missing array or leaked prior identity")
	}
}

type materialListHTTPFailureAuthority struct{}

func (materialListHTTPFailureAuthority) Snapshot(context.Context, string, desktopconnection.BrowserIdentity, desktopconnection.Connection) (desktopconnection.VerificationSnapshot, error) {
	return desktopconnection.VerificationSnapshot{}, desktopconnection.ErrUnavailable
}

func TestMaterialListHTTPDependencyFailureHasNoPartialPage(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableVerificationFixture(t, f)
	f.makeConnection(t)
	f.create.DeviceID = "second-device"
	c := f.makeConnection(t)
	if _, e := f.h.verifications.Start(t.Context(), f.business, browserTestID(), c.ConnectionID, 1, strings.Repeat("c", 64)); e != nil {
		t.Fatal(e)
	}
	v, e := desktopconnection.NewVerificationStore(f.store, materialListHTTPFailureAuthority{}, verificationHTTPEvidenceFixture{})
	if e != nil {
		t.Fatal(e)
	}
	f.h.verifications = v
	w := f.call(t, f.req("GET", ConnectionHTTPRoot, nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), `"items"`) || strings.Contains(w.Body.String(), `"next_cursor"`) || !strings.Contains(w.Body.String(), "DEPENDENCY_UNAVAILABLE") {
		t.Fatal("dependency failure exposed partial page", w.Code)
	}
}

func TestMaterialListHTTPResponseOverflowIsAtomic(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableVerificationFixture(t, f)
	for n := range 12 {
		f.create.DeviceID = fmt.Sprintf("device-%d", n)
		c := f.makeConnection(t)
		v, e := f.h.verifications.Start(t.Context(), f.business, browserTestID(), c.ConnectionID, 1, strings.Repeat("c", 64))
		if e != nil {
			t.Fatal(e)
		}
		for range 64 {
			if _, e = f.pool.Exec(t.Context(), `INSERT INTO studio.desktop_observations(verification_id,observation_id,kind,evidence_ref,evidence_sha256,request_sha256,source,adapter_version)
 VALUES($1,$2,'installed',jsonb_build_object('store_id',$3::text,'artifact_id',$4::text,'version_id',$5::text),repeat('a',64),repeat('b',64),'local_reported','fixture-v1')`, v.VerificationID, browserTestID(), browserTestID(), browserTestID(), browserTestID()); e != nil {
				t.Fatal(e)
			}
		}
	}
	w := f.call(t, f.req("GET", ConnectionHTTPRoot, nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), `"items"`) || strings.Contains(w.Body.String(), `"next_cursor"`) || len(w.Body.Bytes()) > 1024 {
		t.Fatal("oversized list leaked/truncated a 200 page", w.Code)
	}
	w = f.call(t, f.req("GET", ConnectionHTTPRoot+"?limit=1", nil))
	var out desktopconnection.MaterialProjectionPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Items) != 1 || out.NextCursor == "" || len(out.Items[0].Checks[0].Observations) != 64 {
		t.Fatal("reduced page lost actual evidence", w.Code)
	}
}

func TestMaterialProjectionHTTPRealTLSReportedThenInvalidated(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableVerificationFixture(t, f)
	c := f.makeConnection(t)
	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	client := server.Client()
	send := func(r *http.Request, status int) ([]byte, http.Header) {
		t.Helper()
		out, e := http.NewRequest(r.Method, server.URL+r.URL.RequestURI(), r.Body)
		if e != nil {
			t.Fatal(e)
		}
		out.Host = "studio.example.invalid"
		out.Header = r.Header.Clone()
		res, e := client.Do(out)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		body, e := io.ReadAll(res.Body)
		if e != nil || res.StatusCode != status || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatal("TLS status or response boundary", res.StatusCode, e)
		}
		return body, res.Header
	}
	path := ConnectionHTTPRoot + "/" + c.ConnectionID
	r := f.req("POST", path+"/verifications", map[string]string{"config_sha256": strings.Repeat("c", 64)})
	r.Header.Set("If-Match", `"1"`)
	body, _ := send(r, 201)
	var v desktopconnection.Verification
	if json.Unmarshal(body, &v) != nil || !browserID(v.VerificationID) {
		t.Fatal("missing actual batch")
	}
	o := desktopconnection.ObservationRequest{ObservationID: browserTestID(), Kind: "installed", EvidenceRef: desktopconnection.EvidenceRef{StoreID: browserTestID(), ArtifactID: browserTestID(), VersionID: browserTestID()}, EvidenceSHA256: strings.Repeat("d", 64)}
	r = f.req("POST", path+"/verifications/"+v.VerificationID+"/observations", o)
	r.Header.Del("Idempotency-Key")
	send(r, 202)
	body, headers := send(f.req("GET", path, nil), 200)
	var p desktopconnection.MaterialProjection
	if json.Unmarshal(body, &p) != nil || p.Verification == nil || p.Verification.VerificationID != v.VerificationID || p.Verification.Status != "collecting" || len(p.Checks) != 4 || p.Checks[0].Status != "reported_unverified" || len(p.Checks[0].Observations) != 1 || p.Checks[0].Observations[0].ObservationRequest != o || headers.Get("ETag") != `"1"` || p.ConfigSHA256 != nil {
		t.Fatal("TLS material projection changed identity or trust")
	}
	for _, marker := range []string{"context_sha256", "identity_sha256", "host_verified", `"pass"`, "business-fixture"} {
		if strings.Contains(string(body), marker) {
			t.Fatal("projection exposed internal binding or invented verdict")
		}
	}
	r = f.req("PATCH", path, map[string]string{"label": "Changed"})
	r.Header.Set("If-Match", `"1"`)
	send(r, 200)
	body, headers = send(f.req("GET", path, nil), 200)
	p = desktopconnection.MaterialProjection{}
	if json.Unmarshal(body, &p) != nil || p.Verification == nil || p.Verification.Status != "invalidated" || p.Revision != 2 || headers.Get("ETag") != `"2"` || len(p.Checks[0].Observations) != 1 {
		t.Fatal("TLS projection lost original invalidated material")
	}
	for _, check := range p.Checks {
		if check.Status != "invalidated" {
			t.Fatal("stale check remained active")
		}
	}
	r = f.req("DELETE", path, struct{}{})
	r.Header.Set("If-Match", `"2"`)
	send(r, 202)
	send(f.req("GET", path, nil), 404)
}
