package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// DesktopArtifactHTTPIdentity is explicitly wired to the business credential
// consumer. The adapter owns connection lookup and must use the supplied server
// request ID on each fresh Core query. No management identity fallback exists.
type DesktopArtifactHTTPIdentity func(context.Context, *http.Request, string) (*desktopconnection.CredentialAuthorization, error)

func desktopArtifactRequest(r *http.Request) (project.ContentRef, project.Access, error) {
	if r == nil || r.URL == nil || r.URL.RawPath != "" || r.URL.ForceQuery || len(r.TransferEncoding) != 0 ||
		len(r.Header.Values("Range")) != 0 || len(r.Header.Values("Content-Encoding")) != 0 {
		return project.ContentRef{}, project.Access{}, project.ErrInvalid
	}
	scope, e := TransferScope(r.Method, r.URL.Path, r.URL.RawQuery)
	if e != nil || (len(r.Header.Values("X-Project-Id")) > 0 && (len(r.Header.Values("X-Project-Id")) != 1 || r.Header.Get("X-Project-Id") != scope)) {
		return project.ContentRef{}, project.Access{}, project.ErrInvalid
	}
	if r.Method == "PUT" {
		if r.ContentLength < 0 || r.ContentLength > 1<<30 || r.Body == nil || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/octet-stream" {
			return project.ContentRef{}, project.Access{}, project.ErrInvalid
		}
		return project.ContentRef{}, project.Access{}, nil
	}
	if r.ContentLength != 0 {
		return project.ContentRef{}, project.Access{}, project.ErrInvalid
	}
	q, _ := url.ParseQuery(r.URL.RawQuery)
	parts := strings.Split(r.URL.Path, "/")
	return project.ContentRef{StoreID: q.Get("store_id"), ArtifactID: q.Get("artifact_id"), VersionID: parts[3]},
		project.Access{ProjectID: q.Get("project_id"), RevisionID: q.Get("project_revision_id"), AssetID: q.Get("asset_id"), AssetVersionID: q.Get("asset_version_id"), WorldDraftID: q.Get("world_draft_id"), WorldDraftRevisionID: q.Get("world_draft_revision_id")}, nil
}

func desktopArtifactHTTPError(e error) (int, string) {
	switch {
	case errors.Is(e, project.ErrInvalid), errors.Is(e, desktopconnection.ErrInvalid):
		return 400, "INVALID_ARGUMENT"
	case errors.Is(e, desktopconnection.ErrUnauthorized):
		return 401, "UNAUTHENTICATED"
	case errors.Is(e, project.ErrForbidden), errors.Is(e, desktopconnection.ErrForbidden):
		return 403, "PERMISSION_DENIED"
	case errors.Is(e, project.ErrNotFound), errors.Is(e, desktopconnection.ErrNotFound):
		return 404, "NOT_FOUND"
	case errors.Is(e, project.ErrConflict), errors.Is(e, desktopconnection.ErrRevision):
		return 409, "REVISION_CONFLICT"
	case errors.Is(e, project.ErrIdempotency), errors.Is(e, desktopconnection.ErrIdempotency):
		return 409, "IDEMPOTENCY_CONFLICT"
	case errors.Is(e, project.ErrNotReady):
		return 409, "CONTENT_NOT_READY"
	case errors.Is(e, desktopconnection.ErrCredentialRateLimited):
		return 429, "RATE_LIMITED"
	default:
		return 502, "DEPENDENCY_UNAVAILABLE"
	}
}

// TransferHTTPHandler is inert until explicitly mounted by the complete server
// wiring. It never authenticates an ordinary member through the admin cache.
func (d *DesktopArtifact) TransferHTTPHandler(resolve DesktopArtifactHTTPIdentity) (http.Handler, error) {
	if d == nil || d.registry == nil || resolve == nil {
		return nil, project.ErrInvalid
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, e := uuid.NewV7()
		if e != nil {
			w.WriteHeader(503)
			return
		}
		requestID := id.String()
		w.Header().Set("X-Request-Id", requestID)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		fail := func(e error) {
			for _, key := range []string{"Content-Length", "Content-Disposition", "ETag"} {
				w.Header().Del(key)
			}
			status, code := desktopArtifactHTTPError(e)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": "Content transfer failed", "request_id": requestID})
		}
		ref, access, e := desktopArtifactRequest(r)
		if e != nil {
			fail(e)
			return
		}
		header := r.Header.Get("Authorization")
		validBearer := len(r.Header.Values("Authorization")) == 1 && strings.HasPrefix(header, "Bearer ") && len(header) > 7 && len(header) <= 4103
		for _, v := range []byte(strings.TrimPrefix(header, "Bearer ")) {
			if v < 33 || v > 126 {
				validBearer = false
			}
		}
		if !validBearer || len(r.Header.Values("Cookie")) != 0 {
			fail(desktopconnection.ErrUnauthorized)
			return
		}
		var first *desktopconnection.CredentialAuthorization
		fresh := func(ctx context.Context) (*desktopconnection.CredentialAuthorization, error) {
			a, e := resolve(ctx, r, requestID)
			if e != nil {
				return nil, e
			}
			if a == nil || a.Principal().RequestID != requestID || (first != nil && !first.SameRequestBinding(a)) {
				return nil, project.ErrForbidden
			}
			if e = d.registry.CheckRequest(ctx, a); e != nil {
				return nil, e
			}
			if first == nil {
				first = a
			}
			return a, nil
		}
		a, e := fresh(r.Context())
		if e != nil {
			fail(e)
			return
		}
		controller := http.NewResponseController(w)
		deadline := time.Now().Add(30 * time.Minute)
		if controller.SetReadDeadline(deadline) != nil || controller.SetWriteDeadline(deadline) != nil {
			fail(project.ErrDependency)
			return
		}
		if r.Method == "PUT" {
			uploadID := strings.Split(r.URL.Path, "/")[4]
			u, e := d.Put(r.Context(), a, uploadID, io.LimitReader(r.Body, r.ContentLength+1), r.ContentLength)
			if e != nil {
				fail(e)
				return
			}
			a, e = fresh(r.Context())
			if e != nil {
				fail(e)
				return
			}
			current, e := d.Status(r.Context(), a, uploadID)
			if e != nil {
				fail(e)
				return
			}
			if current.UploadID != u.UploadID || current.ArtifactID != u.ArtifactID || current.VersionID != u.VersionID {
				fail(project.ErrDependency)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(current)
			return
		}
		download, e := d.OpenDownload(r.Context(), fresh, ref, access)
		if e != nil {
			fail(e)
			return
		}
		defer download.Body.Close()
		v := download.Version
		w.Header().Set("Content-Type", v.MIME)
		w.Header().Set("Content-Length", strconv.FormatInt(v.Size, 10))
		w.Header().Set("ETag", `"sha256-`+v.SHA256+`"`)
		w.Header().Set("Content-Disposition", `attachment; filename="`+v.VersionID+`"`)
		// Hide ResponseWriter.ReadFrom: some server implementations commit 200
		// before reading any bytes. A small rejected object must still be able
		// to return a controlled error without conflicting Content-Length.
		n, e := io.Copy(struct{ io.Writer }{w}, download.Body)
		if e != nil {
			if n == 0 {
				fail(e)
				return
			}
			panic(http.ErrAbortHandler)
		}
		if n != v.Size {
			if n == 0 {
				fail(project.ErrDependency)
				return
			}
			panic(http.ErrAbortHandler)
		}
		if n == 0 {
			w.WriteHeader(200)
		}
	}), nil
}
