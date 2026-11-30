package desktopconnection

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVerificationObservationBoundaries(t *testing.T) {
	r := observationFixture()
	if !validObservation(r) {
		t.Fatal("valid fixed ContentRef rejected")
	}
	for _, mutate := range []func(*ObservationRequest){
		func(r *ObservationRequest) { r.Kind = "host_verified" },
		func(r *ObservationRequest) { r.Kind = "pass" },
		func(r *ObservationRequest) { r.EvidenceRef.StoreID = "https://other.invalid/evidence" },
		func(r *ObservationRequest) { r.EvidenceRef.VersionID = "latest" },
		func(r *ObservationRequest) { r.EvidenceSHA256 = strings.Repeat("A", 64) },
		func(r *ObservationRequest) { r.ObservationID = "../file" },
	} {
		bad := r
		mutate(&bad)
		if validObservation(bad) {
			t.Fatal("uncontrolled evidence accepted")
		}
	}
	v := Verification{IdentitySHA256: "private-identity-digest", ContextSHA256: "private-context-digest"}
	raw, e := json.Marshal(v)
	if e != nil || strings.Contains(string(raw), "private-") {
		t.Fatal("internal binding leaked to public projection", e)
	}
}
