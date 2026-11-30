package desktopoauth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const NativeConnectionHTTPRoot = "/studio/desktop-connections/native/v1"
const ConnectionHTTPV2Root = "/studio/desktop-connections/v2"

func nativeCookieCount(r *http.Request) int {
	counts, _ := browserCookieCounts(r)
	n := 0
	for name, count := range counts {
		if strings.HasPrefix(name, nativePreparationCookiePrefix) {
			if count != 1 || !browserID(strings.TrimPrefix(name, nativePreparationCookiePrefix)) {
				return 5
			}
			n++
		}
	}
	return n
}
func (h *ConnectionHTTPHandler) nativeRequest(ctx context.Context, w http.ResponseWriter, r *http.Request, requestID, operation string) {
	if h.native == nil {
		connectionHTTPFailure(w, requestID, desktopconnection.ErrUnavailable)
		return
	}
	if len(r.Header.Values("If-Match")) != 0 || nativeCookieCount(r) > 4 {
		connectionHTTPFailure(w, requestID, ErrBrowserDenied)
		return
	}
	if operation == "native-preparation" {
		if nativeCookieCount(r) >= 4 || len(r.Header.Values("Idempotency-Key")) != 0 {
			connectionHTTPFailure(w, requestID, ErrBrowserDenied)
			return
		}
		var input struct {
			EntryRef string `json:"entry_ref"`
		}
		if strictjson.Decode(r.Body, 1024, &input) != nil {
			connectionHTTPFailure(w, requestID, ErrInvalid)
			return
		}
		out, secret, e := h.native.Prepare(ctx, input.EntryRef)
		if e != nil {
			connectionHTTPFailure(w, requestID, e)
			return
		}
		cookie := &http.Cookie{Name: nativePreparationCookiePrefix + out.PreparationID, Value: secret, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: out.ExpiresAt, MaxAge: int(time.Until(out.ExpiresAt).Seconds())}
		if cookie.MaxAge < 1 || cookie.Valid() != nil {
			connectionHTTPFailure(w, requestID, ErrUnavailable)
			return
		}
		http.SetCookie(w, cookie)
		writeJSON(w, 201, struct {
			SchemaVersion int `json:"schema_version"`
			desktopconnection.NativePreparation
		}{1, out})
		return
	}
	var input struct {
		PreparationID string `json:"preparation_id"`
	}
	if strictjson.Decode(r.Body, 1024, &input) != nil || !browserID(input.PreparationID) {
		connectionHTTPFailure(w, requestID, ErrInvalid)
		return
	}
	key, e := connectionKey(r)
	if e != nil {
		connectionHTTPFailure(w, requestID, e)
		return
	}
	binding, e := strictBrowserCookie(r, nativePreparationCookiePrefix+input.PreparationID)
	if e != nil {
		connectionHTTPFailure(w, requestID, ErrBrowserDenied)
		return
	}
	session, e := h.boundary.BusinessCookie(r)
	if e != nil {
		connectionHTTPFailure(w, requestID, desktopconnection.ErrUnauthorized)
		return
	}
	out, replayed, e := h.native.Create(ctx, session, key, input.PreparationID, binding)
	if e != nil {
		connectionHTTPFailure(w, requestID, e)
		return
	}
	status := 201
	if replayed {
		status = 200
	}
	h.connectionVersion(w, status, out, 2)
}

// Explicit versioned union: native releases are JSON null; legacy v1's string
// fields and bytes remain unchanged. No public projection uses COALESCE values.
type connectionV2 struct {
	desktopconnection.Connection
	ConnectionMode      string  `json:"connection_mode"`
	NativePreparationID *string `json:"native_preparation_id"`
	IntentID            *string `json:"intent_id"`
	ReleaseID           *string `json:"release_id"`
	ManifestSHA256      *string `json:"manifest_sha256"`
}

func projectConnectionV2(c desktopconnection.Connection) connectionV2 {
	out := connectionV2{Connection: c, ConnectionMode: c.ConnectionMode, NativePreparationID: c.NativePreparationID}
	if c.ConnectionMode == desktopconnection.ManagedInstall {
		out.IntentID = &c.IntentID
		out.ReleaseID = &c.ReleaseID
		out.ManifestSHA256 = &c.ManifestSHA256
	}
	return out
}

type materialProjectionV2 struct {
	connectionV2
	Verification *desktopconnection.Verification   `json:"verification"`
	Checks       []desktopconnection.MaterialCheck `json:"checks"`
}

func projectMaterialV2(c desktopconnection.MaterialProjection) materialProjectionV2 {
	return materialProjectionV2{projectConnectionV2(c.Connection), c.Verification, c.Checks}
}
