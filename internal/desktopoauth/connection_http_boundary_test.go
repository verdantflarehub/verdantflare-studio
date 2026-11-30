package desktopoauth

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConnectionHTTPBoundaryClosedConditionalHeadersAndPagination(t *testing.T) {
	for _, raw := range []string{`"1"`, `"9223372036854775807"`} {
		r := httptest.NewRequest("PATCH", "/", nil)
		r.Header.Set("If-Match", raw)
		if _, e := connectionRevision(r); e != nil {
			t.Fatal("valid revision refused")
		}
	}
	for _, raw := range []string{"", `*`, `W/"1"`, `"01"`, `"0"`, `"1", "2"`, `"+1"`, `"9223372036854775808"`} {
		r := httptest.NewRequest("PATCH", "/", nil)
		r.Header.Set("If-Match", raw)
		if _, e := connectionRevision(r); e == nil {
			t.Fatal("ambiguous revision accepted")
		}
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("Idempotency-Key", browserTestID())
	if _, e := connectionKey(r); e != nil {
		t.Fatal(e)
	}
	r.Header.Add("Idempotency-Key", browserTestID())
	if _, e := connectionKey(r); e == nil {
		t.Fatal("duplicate key accepted")
	}
	if _, limit, e := connectionPageQuery(""); e != nil || limit != 20 {
		t.Fatal("default page refused")
	}
	for _, q := range []string{"user_id=x", "limit=01", "limit=0", "limit=101", "limit=1&limit=2", "cursor=%ZZ", strings.Repeat("x", 1025)} {
		if _, _, e := connectionPageQuery(q); e == nil {
			t.Fatal("ambiguous page query accepted")
		}
	}
}

func TestConnectionHTTPBoundaryUnknownRoutesDoNotTouchDependencies(t *testing.T) {
	b, _ := NewBrowserBoundary("https://studio.example.invalid")
	logs := new(bytes.Buffer)
	h := &ConnectionHTTPHandler{boundary: b, logger: slog.New(slog.NewJSONHandler(logs, nil))}
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{"GET", ConnectionHTTPRoot + "/", 404}, {"OPTIONS", ConnectionHTTPRoot, 405},
		{"POST", ConnectionHTTPRoot + "/" + browserTestID(), 405}, {"GET", ConnectionHTTPRoot + "/bad?token=do-not-log", 404},
		{"POST", ConnectionHTTPRoot + "/revocations/" + browserTestID(), 405},
	} {
		r := httptest.NewRequest(c.method, b.origin+c.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.status {
			t.Fatal("open route touched nil dependency", w.Code)
		}
	}
	if strings.Contains(logs.String(), "do-not-log") {
		t.Fatal("unknown path leaked query")
	}
}
