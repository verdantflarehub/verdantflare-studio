package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func desktopHash(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

type desktopCloseCounter struct {
	reader *desktopReadCounter
	closed int
}

func (c *desktopCloseCounter) Read(b []byte) (int, error) { return c.reader.Read(b) }
func (c *desktopCloseCounter) Close() error               { c.closed++; return nil }

func TestDesktopDownloadFirstAndFinalAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		size, denyAt, checks, delivered int
	}{
		{"one-block", desktopDownloadBlock, 0, 1, desktopDownloadBlock},
		{"one-over", desktopDownloadBlock + 1, 0, 2, desktopDownloadBlock + 1},
		{"multiple", desktopDownloadBlock * 4, 0, 2, desktopDownloadBlock * 4},
		{"revoked-before-first", desktopDownloadBlock*4 + 1, 1, 1, 0},
		{"revoked-before-final", desktopDownloadBlock*4 + 1, 2, 2, desktopDownloadBlock * 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Repeat([]byte("a"), tc.size)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks := 0
			body := &desktopDownloadBody{ctx: ctx, source: io.NopCloser(bytes.NewReader(data)), remaining: int64(len(data)), expected: desktopHash(data), digest: sha256.New(), cancel: cancel, authorize: func() error {
				checks++
				if checks == tc.denyAt {
					return project.ErrForbidden
				}
				return nil
			}}
			defer body.Close()
			got, err := io.ReadAll(body)
			if checks != tc.checks || len(got) != tc.delivered || !bytes.Equal(got, data[:tc.delivered]) || (tc.denyAt == 0 && err != nil) || (tc.denyAt != 0 && !errors.Is(err, project.ErrForbidden)) {
				t.Fatalf("checks=%d bytes=%d err=%v", checks, len(got), err)
			}
		})
	}
}

func TestDesktopArtifactTransferBoundary(t *testing.T) {
	for _, tc := range []struct {
		name      string
		data      []byte
		wire      []byte
		denied    bool
		wantBytes int
		wantError bool
	}{
		{"small", []byte("hello"), []byte("hello"), false, 5, false},
		{"empty", []byte{}, []byte{}, false, 0, false},
		{"small-corrupt", []byte("hello"), []byte("HELLO"), false, 0, true},
		{"small-revoked", []byte("hello"), []byte("hello"), true, 0, true},
		{"large-corrupt", bytes.Repeat([]byte("a"), desktopDownloadBlock+10), bytes.Repeat([]byte("b"), desktopDownloadBlock+10), false, desktopDownloadBlock, true},
		{"short", []byte("hello"), []byte("hell"), false, 0, true},
		{"extra", []byte("hello"), []byte("hello!"), false, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks := 0
			body := &desktopDownloadBody{ctx: ctx, source: io.NopCloser(bytes.NewReader(tc.wire)), remaining: int64(len(tc.data)), expected: desktopHash(tc.data), digest: sha256.New(), cancel: cancel, authorize: func() error {
				checks++
				if tc.denied {
					return project.ErrForbidden
				}
				return nil
			}}
			got, e := io.ReadAll(body)
			if (e != nil) != tc.wantError || len(got) != tc.wantBytes {
				t.Fatal("final block was released or valid bytes lost", len(got), e)
			}
			if !tc.wantError && (checks != 1 || !bytes.Equal(got, tc.data)) {
				t.Fatal("missing final authority or wrong bytes")
			}
			_ = body.Close()
			_ = body.Close()
		})
	}
	ref := project.ContentRef{StoreID: desktopArtifactID(), ArtifactID: desktopArtifactID(), VersionID: desktopArtifactID()}
	path := "/v2/artifacts/" + ref.VersionID + "/content?" + desktopArtifactQuery(ref, project.Access{}).Encode()
	r, _ := http.NewRequest("GET", "https://studio.example.invalid"+path, nil)
	if _, _, e := desktopArtifactRequest(r); e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("X-World-Draft-Id", desktopArtifactID()) },
		func(r *http.Request) { r.Header.Set("X-Project-Id", "") },
		func(r *http.Request) { r.Header["Range"] = []string{""} }, func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") },
		func(r *http.Request) { r.ContentLength = -1 }, func(r *http.Request) { r.URL.RawQuery += "&store_id=" + ref.StoreID },
		func(r *http.Request) { r.URL.RawPath = r.URL.Path }, func(r *http.Request) { r.TransferEncoding = []string{"chunked"} },
	} {
		bad := r.Clone(t.Context())
		change(bad)
		if _, _, e := desktopArtifactRequest(bad); e == nil {
			t.Fatal("ambiguous binary request accepted")
		}
	}
	if _, e := (*DesktopArtifact)(nil).TransferHTTPHandler(nil); !errors.Is(e, project.ErrInvalid) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	source := &desktopCloseCounter{reader: &desktopReadCounter{}}
	body := &desktopDownloadBody{ctx: ctx, source: source, cancel: cancel}
	cancel()
	if n, e := body.Read(make([]byte, 1)); n != 0 || !errors.Is(e, context.Canceled) || source.reader.count != 0 || source.closed != 1 {
		t.Fatal("cancellation consumed input or failed to close source", n, e)
	}
	_ = body.Close()
	if source.closed != 1 {
		t.Fatal("source closed twice")
	}
}

type desktopTransferTamper struct {
	next                             http.RoundTripper
	mu                               sync.Mutex
	corrupt, wrongHeader, oldVersion bool
	headerFault                      string
	prior                            project.ContentRef
	contentRequests                  int
}

func (c *desktopTransferTamper) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, e := c.next.RoundTrip(r)
	if e != nil {
		return nil, e
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/content") {
		c.contentRequests++
		if c.wrongHeader {
			resp.Header.Set("ETag", `"wrong"`)
		}
		switch c.headerFault {
		case "mime":
			resp.Header.Set("Content-Type", "text/plain")
		case "length":
			resp.ContentLength = -1
			resp.Header.Del("Content-Length")
		case "duplicate-etag":
			resp.Header.Add("ETag", resp.Header.Get("ETag"))
		case "encoding":
			resp.Header["Content-Encoding"] = []string{""}
		case "decoded":
			resp.Uncompressed = true
		}
		if c.corrupt {
			data, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if len(data) > 0 {
				data[len(data)-1] ^= 1
			}
			resp.Body = io.NopCloser(bytes.NewReader(data))
		}
	}
	if c.oldVersion && r.Method == "POST" && r.URL.Path == "/v2/artifacts/uploads" {
		var reply DesktopUpload
		_ = json.NewDecoder(resp.Body).Decode(&reply)
		resp.Body.Close()
		reply.VersionID = c.prior.VersionID
		data, _ := json.Marshal(reply)
		resp.Body = io.NopCloser(bytes.NewReader(data))
		resp.ContentLength = int64(len(data))
		resp.Header.Set("Content-Length", strconv.Itoa(len(data)))
	}
	return resp, nil
}

// All listeners/DB/service execution belong to 5090. Identity and Project
// remain explicit fixtures; the Artifact executable and bytes are real.
func TestDesktopArtifactTransferRealService(t *testing.T) {
	ctx := t.Context()
	var idMu sync.Mutex
	requestID := desktopArtifactID()
	id := func() string { idMu.Lock(); defer idMu.Unlock(); return requestID }
	d, auth, authority, _ := desktopRealArtifact(t, id)
	data := bytes.Repeat([]byte("workbuddy-binary\x00\xff"), 50000)
	i := desktopconnection.UploadIntent{ProjectID: desktopArtifactID(), RevisionID: desktopArtifactID(), WriteID: desktopArtifactID(), SHA256: desktopHash(data), Size: int64(len(data))}
	u, e := d.PrepareNew(ctx, auth(), i, "user_import", "application/octet-stream")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = d.Put(ctx, auth(), u.UploadID, bytes.NewReader(data), int64(len(data))); e != nil {
		t.Fatal(e)
	}
	v, e := d.Commit(ctx, auth(), u.UploadID)
	if e != nil {
		t.Fatal(e)
	}
	tamper := &desktopTransferTamper{next: http.DefaultTransport}
	d.gateway.httpClient = &http.Client{Transport: tamper}
	refreshes := 0
	resolve := func(context.Context) (*desktopconnection.CredentialAuthorization, error) {
		refreshes++
		return auth(), nil
	}
	download, e := d.OpenDownload(ctx, resolve, v.ContentRef, project.Access{})
	if e != nil {
		t.Fatal("open binary", e)
	}
	// Dispatch leases expire after two seconds. A later finish must obtain a
	// genuinely fresh Core authorization, rather than extend the old object.
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-time.After(2100 * time.Millisecond):
	}
	got, e := io.ReadAll(download.Body)
	download.Body.Close()
	if e != nil || !bytes.Equal(got, data) || refreshes < 4 {
		t.Fatal("long binary did not refresh exact identity", len(got), refreshes, e)
	}
	tamper.mu.Lock()
	tamper.corrupt = true
	tamper.mu.Unlock()
	download, e = d.OpenDownload(ctx, resolve, v.ContentRef, project.Access{})
	if e != nil {
		t.Fatal(e)
	}
	got, e = io.ReadAll(download.Body)
	download.Body.Close()
	if e == nil || len(got) >= len(data) {
		t.Fatal("corrupt binary delivered full advertised size")
	}
	tamper.mu.Lock()
	tamper.corrupt = false
	tamper.wrongHeader = true
	tamper.mu.Unlock()
	if _, e = d.OpenDownload(ctx, resolve, v.ContentRef, project.Access{}); !errors.Is(e, project.ErrDependency) {
		t.Fatal("wrong ETag accepted", e)
	}
	tamper.mu.Lock()
	tamper.wrongHeader = false
	tamper.mu.Unlock()
	for _, fault := range []string{"mime", "length", "duplicate-etag", "encoding", "decoded"} {
		tamper.mu.Lock()
		tamper.headerFault = fault
		tamper.mu.Unlock()
		if _, e = d.OpenDownload(ctx, resolve, v.ContentRef, project.Access{}); !errors.Is(e, project.ErrDependency) {
			t.Fatal("malformed content headers accepted", fault, e)
		}
	}
	tamper.mu.Lock()
	tamper.headerFault = ""
	tamper.mu.Unlock()
	// Rebinding identity at the final query cannot release the withheld block.
	refreshes = 0
	rebind := func(context.Context) (*desktopconnection.CredentialAuthorization, error) {
		refreshes++
		if refreshes >= 4 {
			idMu.Lock()
			requestID = desktopArtifactID()
			idMu.Unlock()
		}
		return auth(), nil
	}
	download, e = d.OpenDownload(ctx, rebind, v.ContentRef, project.Access{})
	if e != nil {
		t.Fatal(e)
	}
	got, e = io.ReadAll(download.Body)
	download.Body.Close()
	if !errors.Is(e, project.ErrForbidden) || len(got) >= len(data) {
		t.Fatal("final identity rebound", e)
	}
	idMu.Lock()
	requestID = desktopArtifactID()
	idMu.Unlock()
	refreshes = 0
	revoked := func(context.Context) (*desktopconnection.CredentialAuthorization, error) {
		refreshes++
		if refreshes >= 4 {
			authority.mu.Lock()
			authority.denied = true
			authority.mu.Unlock()
		}
		return auth(), nil
	}
	download, e = d.OpenDownload(ctx, revoked, v.ContentRef, project.Access{})
	if e != nil {
		t.Fatal(e)
	}
	got, e = io.ReadAll(download.Body)
	download.Body.Close()
	if !errors.Is(e, desktopconnection.ErrForbidden) || len(got) >= len(data) {
		t.Fatal("revoked final domain permission released final block", e)
	}
	authority.mu.Lock()
	authority.denied = false
	authority.mu.Unlock()
	resolver := func(_ context.Context, _ *http.Request, serverID string) (*desktopconnection.CredentialAuthorization, error) {
		idMu.Lock()
		requestID = serverID
		idMu.Unlock()
		return auth(), nil
	}
	handler, e := d.TransferHTTPHandler(resolver)
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	client := server.Client()
	request := func(method, path string, body io.Reader) *http.Request {
		r, e := http.NewRequestWithContext(ctx, method, server.URL+path, body)
		if e != nil {
			t.Fatal(e)
		}
		r.Header.Set("Authorization", "Bearer credential-fixture")
		if method == "PUT" {
			r.Header.Set("Content-Type", "application/octet-stream")
		}
		return r
	}
	path := "/v2/artifacts/" + v.VersionID + "/content?" + desktopArtifactQuery(v.ContentRef, project.Access{}).Encode()
	resp, e := client.Do(request("GET", path, nil))
	if e != nil {
		t.Fatal(e)
	}
	got, e = io.ReadAll(resp.Body)
	resp.Body.Close()
	if e != nil || resp.StatusCode != 200 || !bytes.Equal(got, data) {
		t.Fatal("real HTTP download", e, resp.StatusCode)
	}
	tamper.mu.Lock()
	tamper.corrupt = true
	tamper.mu.Unlock()
	resp, e = client.Do(request("GET", path, nil))
	if e != nil {
		t.Fatal(e)
	}
	got, e = io.ReadAll(resp.Body)
	resp.Body.Close()
	if e == nil || len(got) >= len(data) {
		t.Fatal("corrupt HTTP download completed")
	}
	tamper.mu.Lock()
	tamper.corrupt = false
	before := tamper.contentRequests
	tamper.mu.Unlock()
	r := request("GET", path, nil)
	r.Header.Set("Range", "bytes=0-1")
	resp, e = client.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatal("Range accepted")
	}
	tamper.mu.Lock()
	if tamper.contentRequests != before {
		t.Error("Range reached Artifact")
	}
	tamper.mu.Unlock()
	// New upload through the same handler, followed by a distinct Commit.
	i.WriteID = desktopArtifactID()
	u, e = d.PrepareNew(ctx, auth(), i, "user_import", "application/octet-stream")
	if e != nil {
		t.Fatal(e)
	}
	resp, e = client.Do(request("PUT", u.ContentPath, bytes.NewReader(data)))
	if e != nil {
		t.Fatal(e)
	}
	var reply DesktopUpload
	e = json.NewDecoder(resp.Body).Decode(&reply)
	resp.Body.Close()
	if e != nil || resp.StatusCode != 200 || reply.State != "prepared" {
		t.Fatal("HTTP PUT marked completed or failed", e, resp.StatusCode)
	}
	if _, e = d.Commit(ctx, auth(), u.UploadID); e != nil {
		t.Fatal("separate commit", e)
	}
	// A corrupt small object has emitted no body and may return a clean error
	// instead of a premature 200 with a conflicting advertised content length.
	small := []byte("small binary")
	i.WriteID = desktopArtifactID()
	i.Size = int64(len(small))
	i.SHA256 = desktopHash(small)
	u, e = d.PrepareNew(ctx, auth(), i, "user_import", "application/octet-stream")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = d.Put(ctx, auth(), u.UploadID, bytes.NewReader(small), i.Size); e != nil {
		t.Fatal(e)
	}
	smallVersion, e := d.Commit(ctx, auth(), u.UploadID)
	if e != nil {
		t.Fatal(e)
	}
	tamper.mu.Lock()
	tamper.corrupt = true
	tamper.mu.Unlock()
	smallPath := "/v2/artifacts/" + smallVersion.VersionID + "/content?" + desktopArtifactQuery(smallVersion.ContentRef, project.Access{}).Encode()
	resp, e = client.Do(request("GET", smallPath, nil))
	if e != nil {
		t.Fatal(e)
	}
	got, e = io.ReadAll(resp.Body)
	resp.Body.Close()
	if e != nil || resp.StatusCode != 502 || bytes.Contains(got, small) {
		t.Fatal("small corrupt download committed HTTP success", resp.StatusCode, e)
	}
	tamper.mu.Lock()
	tamper.corrupt = false
	tamper.mu.Unlock()
	// A revoked upload must not consume any reader bytes or contact Artifact.
	i.WriteID = desktopArtifactID()
	u, e = d.PrepareNew(ctx, auth(), i, "user_import", "application/octet-stream")
	if e != nil {
		t.Fatal(e)
	}
	authority.mu.Lock()
	authority.denied = true
	authority.mu.Unlock()
	reader := &desktopReadCounter{}
	r = request("PUT", u.ContentPath, reader)
	r.ContentLength = i.Size
	// Recorder implements deadlines explicitly so application-side refusal can
	// be checked without net/http automatically draining a rejected body.
	w := &desktopTransferRecorder{ResponseRecorder: httptest.NewRecorder()}
	handler.ServeHTTP(w, r)
	if w.Code != 403 || reader.count != 0 {
		t.Fatal("revoked upload consumed caller bytes", w.Code, reader.count)
	}
}

type desktopTransferRecorder struct{ *httptest.ResponseRecorder }

func (*desktopTransferRecorder) SetReadDeadline(time.Time) error  { return nil }
func (*desktopTransferRecorder) SetWriteDeadline(time.Time) error { return nil }
