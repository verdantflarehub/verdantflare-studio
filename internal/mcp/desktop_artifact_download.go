package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// DesktopArtifactIdentity must freshly resolve Core for the same outer request
// on every invocation. It is a callback, never a saved credential or claim.
type DesktopArtifactIdentity func(context.Context) (*desktopconnection.CredentialAuthorization, error)

func (d *DesktopArtifact) freshIdentity(ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error) {
	if resolve == nil {
		return nil, project.ErrForbidden
	}
	a, e := resolve(ctx)
	if e != nil {
		return nil, e
	}
	if a == nil || (first != nil && !first.SameRequestBinding(a)) {
		return nil, project.ErrForbidden
	}
	if e = d.registry.CheckRequest(ctx, a); e != nil {
		return nil, e
	}
	return a, nil
}

type DesktopDownload struct {
	Version project.ContentVersion
	Body    io.ReadCloser
}

// OpenDownload opens only the fixed, currently authorized whole object. The
// body withholds its final block until length/hash and fresh authority pass.
// Public route mounting and the real credential resolver are separate wiring.
func (d *DesktopArtifact) OpenDownload(parent context.Context, resolve DesktopArtifactIdentity, ref project.ContentRef, access project.Access) (*DesktopDownload, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	ok := false
	defer func() {
		if !ok {
			cancel()
		}
	}()
	a, e := d.freshIdentity(parent, resolve, nil)
	if e != nil {
		return nil, e
	}
	v, e := d.Metadata(ctx, a, ref, access)
	if e != nil {
		return nil, e
	}
	fresh := func() (*desktopconnection.CredentialAuthorization, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return d.freshIdentity(parent, resolve, a)
	}
	b, e := fresh()
	if e != nil {
		return nil, e
	}
	resp, status, e := d.openAuthorizedContent(ctx, b, ref, access)
	if e != nil {
		return nil, e
	}
	if !validDesktopDownloadHeaders(resp, status, v) {
		resp.Body.Close()
		return nil, project.ErrDependency
	}
	b, e = fresh()
	if e == nil {
		e = d.authorizeRead(ctx, b, ref, access)
	}
	if e != nil {
		resp.Body.Close()
		return nil, e
	}
	body := &desktopDownloadBody{ctx: ctx, source: resp.Body, remaining: v.Size, expected: v.SHA256, digest: sha256.New(), cancel: cancel,
		authorize: func() error {
			b, e := fresh()
			if e != nil {
				return e
			}
			return d.authorizeRead(ctx, b, ref, access)
		}}
	ok = true
	return &DesktopDownload{Version: v, Body: body}, nil
}

func validDesktopDownloadHeaders(resp *http.Response, status int, v project.ContentVersion) bool {
	return resp != nil && resp.Body != nil && status == 200 && resp.ContentLength == v.Size && !resp.Uncompressed &&
		len(resp.Header.Values("Content-Encoding")) == 0 && len(resp.Header.Values("Content-Type")) == 1 && resp.Header.Get("Content-Type") == v.MIME &&
		len(resp.Header.Values("Content-Length")) == 1 && resp.Header.Get("Content-Length") == strconv.FormatInt(v.Size, 10) &&
		len(resp.Header.Values("ETag")) == 1 && resp.Header.Get("ETag") == `"sha256-`+v.SHA256+`"`
}

const desktopDownloadBlock = 32 << 10

// A single reader owns the body. Close may be called repeatedly; the source
// and child context are always released. Partial reads never imply completion.
type desktopDownloadBody struct {
	ctx       context.Context
	source    io.ReadCloser
	remaining int64
	expected  string
	digest    hash.Hash
	pending   []byte
	started   bool
	finished  bool
	err       error
	authorize func() error
	cancel    context.CancelFunc
	closeOnce sync.Once
}

func (b *desktopDownloadBody) Close() error {
	var e error
	b.closeOnce.Do(func() { b.cancel(); e = b.source.Close() })
	return e
}

func (b *desktopDownloadBody) fail(e error) (int, error) { b.err = e; _ = b.Close(); return 0, e }

func (b *desktopDownloadBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if b.err != nil {
		return 0, b.err
	}
	if e := b.ctx.Err(); e != nil {
		return b.fail(e)
	}
	if len(b.pending) > 0 {
		n := copy(p, b.pending)
		b.pending = b.pending[n:]
		return n, nil
	}
	if b.finished {
		return 0, io.EOF
	}
	size := int64(desktopDownloadBlock)
	if b.remaining < size {
		size = b.remaining
	}
	chunk := make([]byte, int(size))
	if _, e := io.ReadFull(b.source, chunk); e != nil {
		return b.fail(project.ErrDependency)
	}
	_, _ = b.digest.Write(chunk)
	b.remaining -= size
	if b.remaining == 0 {
		var extra [1]byte
		n, e := b.source.Read(extra[:])
		if n != 0 || e != io.EOF || !bytes.Equal([]byte(hex.EncodeToString(b.digest.Sum(nil))), []byte(b.expected)) {
			return b.fail(project.ErrDependency)
		}
		b.finished = true
	}
	// A grant can expire while the upstream response or first block is
	// pending. Check both boundaries, once for a single block.
	if !b.started || b.finished {
		if e := b.authorize(); e != nil {
			return b.fail(e)
		}
		b.started = true
	}
	b.pending = chunk
	if len(chunk) == 0 {
		return 0, io.EOF
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}
