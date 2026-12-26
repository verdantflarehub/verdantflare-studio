package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type dashboardUploaderStub struct {
	*dashboardWriterStub
	bytes string
}

func (s *dashboardUploaderStub) PrepareContentUpload(_ context.Context, token, id string, in application.DashboardUploadRequest, _ application.DashboardContentGateway) application.Result {
	s.record(token, "prepare:"+id)
	return application.Result{Status: 200, RequestID: "upload-test", Data: json.RawMessage(`{"upload":{}}`)}
}
func (s *dashboardUploaderStub) UploadContent(_ context.Context, token, id string, in application.DashboardUploadRequest, body io.Reader, length int64, _ application.DashboardContentGateway) application.Result {
	s.record(token, "upload:"+id)
	data, err := io.ReadAll(body)
	if err != nil || int64(len(data)) != length || length != in.Size {
		s.t.Fatal("wrong request body")
	}
	s.bytes = string(data)
	return application.Result{Status: 200, RequestID: "upload-test", Data: json.RawMessage(`{"version":{}}`)}
}

func TestDashboardUploadRouteKeepsCookieOriginAndMetadataBoundaries(t *testing.T) {
	r, server := NewServer(nil, "https://studio.invalid", fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("shell")}})
	server.sessions["browser-session"] = session{token: "server-owned-session", expires: time.Now().Add(time.Hour)}
	stub := &dashboardUploaderStub{dashboardWriterStub: &dashboardWriterStub{dashboardWebStub: &dashboardWebStub{t: t}}}
	server.EnableDashboards(r, stub)
	id := uuid.Must(uuid.NewV7()).String()
	sid := uuid.NewString()
	in := application.DashboardUploadRequest{Mode: "prepare", WriteID: id, Source: project.Source{Kind: "user_import", WorldDraftID: id}, MIME: "application/json", Size: 2, SHA256: strings.Repeat("a", 64)}
	metadata, _ := json.Marshal(in)
	prepare := "/studio/dashboards/" + sid + "/capabilities/artifact.write"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, dashboardWebRequest("POST", prepare, string(metadata)))
	if w.Code != 200 || len(stub.calls) != 1 {
		t.Fatal("prepare failed", w.Code)
	}
	path := "/studio/dashboards/" + sid + "/uploads/" + id
	request := func() *http.Request {
		req := dashboardWebRequest("PUT", path, "{}")
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Artifact-Metadata", string(metadata))
		return req
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, request())
	if w.Code != 200 || len(stub.calls) != 2 || stub.bytes != "{}" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("binary route failed", w.Code)
	}
	for name, mutate := range map[string]func(*http.Request){
		"no cookie":      func(r *http.Request) { r.Header.Del("Cookie") },
		"foreign origin": func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") },
		"bearer":         func(r *http.Request) { r.Header.Set("Authorization", "Bearer forbidden") },
		"wrong type":     func(r *http.Request) { r.Header.Set("Content-Type", "application/json") },
		"unknown length": func(r *http.Request) { r.ContentLength = -1 },
		"over limit":     func(r *http.Request) { r.ContentLength = application.DashboardUploadLimit + 1 },
		"wrong write": func(r *http.Request) {
			r.URL.Path = strings.Replace(r.URL.Path, id, uuid.Must(uuid.NewV7()).String(), 1)
		},
		"duplicate metadata": func(r *http.Request) { r.Header.Add("X-Artifact-Metadata", string(metadata)) },
		"missing metadata":   func(r *http.Request) { r.Header.Del("X-Artifact-Metadata") },
		"size mismatch":      func(r *http.Request) { r.ContentLength = 1 },
		"encoded body":       func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") },
		"query":              func(r *http.Request) { r.URL.RawQuery = "scope=other" },
	} {
		t.Run(name, func(t *testing.T) {
			req := request()
			mutate(req)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code < 400 || len(stub.calls) != 2 {
				t.Fatal("invalid upload reached service", w.Code)
			}
		})
	}

	in.Mode = "prepare_media"
	in.MIME = "image/png"
	in.Source = project.Source{Kind: "user_import", ProjectID: id}
	raw, _ := json.Marshal(in)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, dashboardWebRequest("POST", prepare, string(raw)))
	if w.Code != 200 || len(stub.calls) != 3 {
		t.Fatal("media route", w.Code)
	}
	in.Source.WorldDraftID = id
	raw, _ = json.Marshal(in)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, dashboardWebRequest("POST", prepare, string(raw)))
	if w.Code != 400 || len(stub.calls) != 3 {
		t.Fatal("mixed media scope", w.Code)
	}
	in.Mode = "prepare_photo"
	in.Source = project.Source{Kind: "user_import", ProjectID: id}
	in.IntentID = uuid.Must(uuid.NewV7()).String()
	in.MIME = "image/png"
	in.Consent = true
	metadata, _ = json.Marshal(in)
	for _, req := range []*http.Request{dashboardWebRequest("POST", prepare, string(metadata)), request(), dashboardWebRequest("POST", prepare, `{"mode":"revoke_photo","intent_id":"`+in.IntentID+`","source":{"kind":"user_import","project_id":"`+id+`"}}`)} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatal("photo route", w.Code)
		}
	}
}

func (s *dashboardUploaderStub) PreviewReference(_ context.Context, token, id string, _ io.Reader, _ application.DashboardContentGateway) ([]byte, string, application.Result) {
	s.record(token, "preview:"+id)
	return []byte("image"), "image/png", application.Result{Status: 200}
}
func TestDashboardMossPreviewRoute(t *testing.T) {
	r, server := NewServer(nil, "https://studio.invalid", fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("shell")}})
	server.sessions["browser-session"] = session{token: "server-owned-session", expires: time.Now().Add(time.Hour)}
	stub := &dashboardUploaderStub{dashboardWriterStub: &dashboardWriterStub{dashboardWebStub: &dashboardWebStub{t: t}}}
	server.EnableDashboards(r, stub)
	path := "/studio/dashboards/" + uuid.NewString() + "/artifacts/reference-preview"
	for _, bad := range []string{"Range", "Origin", ""} {
		req := dashboardWebRequest("POST", path, "{}")
		if bad != "" {
			req.Header.Set(bad, "invalid")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if bad != "" {
			if w.Code == 200 || len(stub.calls) != 0 {
				t.Fatal(bad, w.Code)
			}
		} else if w.Code != 200 || len(stub.calls) != 1 || w.Body.String() != "image" || w.Header().Get("Content-Length") != "5" || w.Header().Get("Content-Type") != "image/png" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func (s *dashboardUploaderStub) VideoReference(_ context.Context, token, scope string, metadata, body io.Reader, length int64, _ application.DashboardContentGateway) application.Result {
	s.record(token, "reference")
	b, err := io.ReadAll(metadata)
	if err != nil || string(b) != "{}" || scope != "test-actor" {
		s.t.Fatal("metadata")
	}
	if body != nil {
		data, err := io.ReadAll(body)
		if err != nil || int64(len(data)) != length || string(data) != "test" {
			s.t.Fatal("body")
		}
	}
	return application.Result{Status: 200, Data: json.RawMessage(`{}`)}
}

func TestVideoReferenceRequiresSameOriginSession(t *testing.T) {
	r, server := NewServer(nil, "https://studio.invalid", fstest.MapFS{})
	server.sessions["browser-session"] = session{token: "server-owned-session", expires: time.Now().Add(time.Hour)}
	stub := &dashboardUploaderStub{dashboardWriterStub: &dashboardWriterStub{dashboardWebStub: &dashboardWebStub{t: t}}}
	server.EnableDashboards(r, stub)
	for _, method := range []string{"POST", "PUT"} {
		for _, state := range []string{"ok", "noCookie", "bearer", "cross", "duplicate", "metadata", "range"} {
			raw := "{}"
			if method == "PUT" {
				raw = "test"
			}
			req := dashboardWebRequest(method, application.VideoReferencePath, raw)
			req.Header.Set("X-VF-Actor", "test-actor")
			if method == "PUT" {
				req.Header.Set("Content-Type", "application/octet-stream")
				req.Header.Set("X-Artifact-Metadata", "{}")
			}
			switch state {
			case "noCookie":
				req.Header.Del("Cookie")
			case "bearer":
				req.Header.Set("Authorization", "Bearer test")
			case "cross":
				req.Header.Set("Origin", "https://other.invalid")
			case "duplicate":
				req.Header.Add("X-VF-Actor", "other")
			case "metadata":
				if method == "PUT" {
					req.Header.Del("X-Artifact-Metadata")
				} else {
					req.Header.Set("X-Artifact-Metadata", "{}")
				}
			case "range":
				req.Header.Set("Range", "bytes=0-1")
			}
			out := httptest.NewRecorder()
			before := len(stub.calls)
			r.ServeHTTP(out, req)
			if (out.Code == 200) != (state == "ok") || (before != len(stub.calls)) != (state == "ok") {
				t.Fatal(method, state, out.Code)
			}
		}
	}
}
