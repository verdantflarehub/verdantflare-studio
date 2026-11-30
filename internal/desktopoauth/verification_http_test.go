package desktopoauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
)

type verificationHTTPAuthorityFixture struct{}

func (verificationHTTPAuthorityFixture) Snapshot(context.Context, string, desktopconnection.BrowserIdentity, desktopconnection.Connection) (desktopconnection.VerificationSnapshot, error) {
	return desktopconnection.VerificationSnapshot{IdentitySHA256: strings.Repeat("a", 64), CapabilitiesSHA256: strings.Repeat("b", 64)}, nil
}

type verificationHTTPEvidenceFixture struct{}

func (verificationHTTPEvidenceFixture) ReadLocal(_ context.Context, _ string, _ desktopconnection.BrowserIdentity, _ desktopconnection.Connection, _ desktopconnection.Verification, r desktopconnection.ObservationRequest) (desktopconnection.LocalEvidenceConfirmation, error) {
	return desktopconnection.LocalEvidenceConfirmation{EvidenceRef: r.EvidenceRef, EvidenceSHA256: r.EvidenceSHA256, AdapterVersion: "fixture-local-v1"}, nil
}

func enableVerificationFixture(t *testing.T, f *connectionHTTPFixture) {
	t.Helper()
	v, e := desktopconnection.NewVerificationStore(f.store, verificationHTTPAuthorityFixture{}, verificationHTTPEvidenceFixture{})
	if e != nil {
		t.Fatal(e)
	}
	h, e := NewVerifiedConnectionHTTPHandler(f.store.PublicOrigin(), f.store, v, f.flowFixture.service, f.h.sources, f.h.logger)
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
}

func TestVerificationHTTPBatchAndLocalEvidenceNotDesktopSuccess(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableVerificationFixture(t, f)
	c := f.makeConnection(t)
	path := ConnectionHTTPRoot + "/" + c.ConnectionID + "/verifications"
	input := map[string]string{"config_sha256": strings.Repeat("c", 64)}
	r := f.req("POST", path, input)
	w := f.call(t, r)
	if w.Code != 428 {
		t.Fatal("batch created without revision condition", w.Code)
	}
	r = f.req("POST", path, input)
	r.Header.Set("If-Match", `"1"`)
	key := r.Header.Get("Idempotency-Key")
	w = f.call(t, r)
	var batch desktopconnection.Verification
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &batch) != nil || batch.Status != "pending" || !browserID(batch.VerificationID) || w.Header().Get("ETag") != `"1"` {
		t.Fatal("batch start failed or invented readiness", w.Code)
	}
	r = f.req("POST", path, input)
	r.Header.Set("If-Match", `"1"`)
	r.Header.Set("Idempotency-Key", key)
	w = f.call(t, r)
	var replay desktopconnection.Verification
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &replay) != nil || replay.VerificationID != batch.VerificationID {
		t.Fatal("batch retry created another verification", w.Code)
	}
	observationPath := path + "/" + batch.VerificationID + "/observations"
	evidence := desktopconnection.ObservationRequest{ObservationID: browserTestID(), Kind: "connected", EvidenceRef: desktopconnection.EvidenceRef{StoreID: browserTestID(), ArtifactID: browserTestID(), VersionID: browserTestID()}, EvidenceSHA256: strings.Repeat("d", 64)}
	r = f.req("POST", observationPath, evidence)
	r.Header.Del("Idempotency-Key")
	w = f.call(t, r)
	var result struct {
		ProcessingStatus string                         `json:"processing_status"`
		Observation      desktopconnection.Observation  `json:"observation"`
		Verification     desktopconnection.Verification `json:"verification"`
	}
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.ProcessingStatus != "accepted_local_report" || result.Observation.Source != "local_reported" || result.Verification.Status != "collecting" {
		t.Fatal("local observation became desktop success", w.Code)
	}
	r = f.req("POST", observationPath, evidence)
	r.Header.Del("Idempotency-Key")
	if w = f.call(t, r); w.Code != 202 {
		t.Fatal("observation exact retry failed", w.Code)
	}
	// A regular connection PATCH invalidates the batch without incrementing
	// revision for evidence. No source or client timestamp can restore it.
	r = f.req("PATCH", ConnectionHTTPRoot+"/"+c.ConnectionID, map[string]string{"label": "Changed"})
	r.Header.Set("If-Match", `"1"`)
	if w = f.call(t, r); w.Code != 200 {
		t.Fatal("connection patch failed", w.Code)
	}
	r = f.req("POST", observationPath, evidence)
	r.Header.Del("Idempotency-Key")
	if w = f.call(t, r); w.Code != 409 || !strings.Contains(w.Body.String(), "VERIFICATION_STALE") {
		t.Fatal("old evidence restored stale revision", w.Code)
	}
}

func TestVerificationHTTPRejectsForgedSourceAndWrongContext(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableVerificationFixture(t, f)
	c := f.makeConnection(t)
	path := ConnectionHTTPRoot + "/" + c.ConnectionID + "/verifications"
	for _, input := range []any{
		map[string]any{"config_sha256": strings.Repeat("c", 64), "pass": true},
		map[string]any{"config_sha256": strings.Repeat("c", 64), "owner_user_id": browserTestID()},
	} {
		r := f.req("POST", path, input)
		r.Header.Set("If-Match", `"1"`)
		if w := f.call(t, r); w.Code != 400 {
			t.Fatal("forged batch input accepted", w.Code)
		}
	}
	r := f.req("POST", path, map[string]string{"config_sha256": strings.Repeat("c", 64)})
	r.Header.Set("If-Match", `"1"`)
	w := f.call(t, r)
	var v desktopconnection.Verification
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatal("start failed", w.Code)
	}
	observationPath := path + "/" + v.VerificationID + "/observations"
	input := map[string]any{"observation_id": browserTestID(), "kind": "connected", "evidence_ref": map[string]string{"store_id": browserTestID(), "artifact_id": browserTestID(), "version_id": browserTestID()}, "evidence_sha256": strings.Repeat("d", 64), "source": "host_verified"}
	r = f.req("POST", observationPath, input)
	r.Header.Del("Idempotency-Key")
	if w = f.call(t, r); w.Code != 400 {
		t.Fatal("public client selected trusted source", w.Code)
	}
	delete(input, "source")
	r = f.req("POST", observationPath, input)
	r.Header.Del("Idempotency-Key")
	r.Header.Del("X-CSRF-Token")
	if w = f.call(t, r); w.Code != 403 {
		t.Fatal("evidence bypassed CSRF", w.Code)
	}
	r = f.req("GET", path, nil)
	if w = f.call(t, r); w.Code != http.StatusMethodNotAllowed {
		t.Fatal("unsupported verification method accepted", w.Code)
	}
	f.session.identity.SubjectID = browserTestID()
	r = f.req("POST", observationPath, input)
	r.Header.Del("Idempotency-Key")
	if w = f.call(t, r); w.Code != 404 {
		t.Fatal("evidence crossed real current subject", w.Code)
	}
	var count int
	if e := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM studio.desktop_observations").Scan(&count); e != nil || count != 0 {
		t.Fatal("rejected public input persisted evidence", e)
	}
}

func TestVerificationHTTPRealTLSOriginalCookieAndAcceptedLocalSource(t *testing.T) {
	f := newConnectionHTTPFixture(t)
	enableVerificationFixture(t, f)
	c := f.makeConnection(t)
	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	client := server.Client()
	send := func(r *http.Request) *http.Response {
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
		return res
	}
	path := ConnectionHTTPRoot + "/" + c.ConnectionID + "/verifications"
	input := map[string]string{"config_sha256": strings.Repeat("c", 64)}
	r := f.req("POST", path, input)
	r.Header.Set("If-Match", `"1"`)
	r.Header.Del("Cookie")
	res := send(r)
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatal("TLS batch accepted without original CSRF Cookie", res.StatusCode)
	}
	r = f.req("POST", path, input)
	r.Header.Set("If-Match", `"1"`)
	res = send(r)
	var batch desktopconnection.Verification
	e := json.NewDecoder(res.Body).Decode(&batch)
	res.Body.Close()
	if e != nil || res.StatusCode != 201 || batch.Status != "pending" {
		t.Fatal("TLS batch creation failed", e, res.StatusCode)
	}
	r = f.req("POST", path+"/"+batch.VerificationID+"/observations", desktopconnection.ObservationRequest{ObservationID: browserTestID(), Kind: "connected", EvidenceRef: desktopconnection.EvidenceRef{StoreID: browserTestID(), ArtifactID: browserTestID(), VersionID: browserTestID()}, EvidenceSHA256: strings.Repeat("d", 64)})
	r.Header.Del("Idempotency-Key")
	res = send(r)
	var out struct {
		Observation  desktopconnection.Observation  `json:"observation"`
		Verification desktopconnection.Verification `json:"verification"`
	}
	e = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	if e != nil || res.StatusCode != 202 || out.Observation.Source != "local_reported" || out.Verification.Status != "collecting" {
		t.Fatal("TLS report promoted desktop verification", e, res.StatusCode)
	}
}
