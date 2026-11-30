package desktopoauth

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// The optional verifier is deliberately bound to the exact connection Store.
// This constructor does not mount routes or install fixture/default adapters.
func NewVerifiedConnectionHTTPHandler(origin string, store *desktopconnection.Store, verifications *desktopconnection.VerificationStore, flows *BrowserFlowService, sources *SourceKeys, logger *slog.Logger) (*ConnectionHTTPHandler, error) {
	if verifications == nil || verifications.ConnectionStore() != store {
		return nil, ErrInvalid
	}
	h, e := NewConnectionHTTPHandler(origin, store, flows, sources, logger)
	if e != nil {
		return nil, e
	}
	h.verifications = verifications
	return h, nil
}

func verificationHTTPRoute(path string) (op, connection, verification string) {
	prefix := ConnectionHTTPRoot + "/"
	if !strings.HasPrefix(path, prefix) {
		return "", "", ""
	}
	parts := strings.Split(strings.TrimPrefix(path, prefix), "/")
	if len(parts) < 2 || !browserID(parts[0]) || parts[1] != "verifications" {
		return "", "", ""
	}
	if len(parts) == 2 {
		return "verification", parts[0], ""
	}
	if len(parts) == 4 && browserID(parts[2]) && parts[3] == "observations" {
		return "observation", parts[0], parts[2]
	}
	return "", "", ""
}

func (h *ConnectionHTTPHandler) verificationRequest(ctx context.Context, w http.ResponseWriter, r *http.Request, requestID, op, connectionID, verificationID, session string) {
	version := 1
	if publicHTTPNamespace(r.URL.Path, ConnectionHTTPV2Root) {
		version = 2
	}
	if h.verifications == nil {
		connectionHTTPFailure(w, requestID, desktopconnection.ErrUnavailable)
		return
	}
	if op == "verification" {
		key, e := connectionKey(r)
		if e != nil {
			connectionHTTPFailure(w, requestID, e)
			return
		}
		if len(r.Header.Values("If-Match")) == 0 {
			writeJSON(w, 428, connectionHTTPError{"REVISION_REQUIRED", "connection revision required", requestID, false})
			return
		}
		revision, e := connectionRevision(r)
		if e != nil {
			connectionHTTPFailure(w, requestID, e)
			return
		}
		var input struct {
			ConfigSHA256 string `json:"config_sha256"`
		}
		if strictjson.Decode(r.Body, maxBody, &input) != nil {
			connectionHTTPFailure(w, requestID, ErrInvalid)
			return
		}
		v, e := h.verifications.Start(ctx, session, key, connectionID, revision, input.ConfigSHA256)
		if e != nil {
			connectionHTTPFailure(w, requestID, e)
			return
		}
		w.Header().Set("ETag", `"`+strconv.FormatInt(v.ConnectionRevision, 10)+`"`)
		writeJSON(w, 201, struct {
			SchemaVersion int `json:"schema_version"`
			desktopconnection.Verification
		}{version, v})
		return
	}
	// The immutable batch fixes revision; observation_id itself is its retry
	// identity. No unused general conditional/idempotency headers are accepted.
	if len(r.Header.Values("If-Match")) != 0 || len(r.Header.Values("Idempotency-Key")) != 0 {
		connectionHTTPFailure(w, requestID, ErrInvalid)
		return
	}
	var input desktopconnection.ObservationRequest
	if strictjson.Decode(r.Body, maxBody, &input) != nil {
		connectionHTTPFailure(w, requestID, ErrInvalid)
		return
	}
	o, v, e := h.verifications.AddLocalEvidence(ctx, session, connectionID, verificationID, input)
	if e != nil {
		connectionHTTPFailure(w, requestID, e)
		return
	}
	writeJSON(w, 202, struct {
		SchemaVersion    int                            `json:"schema_version"`
		ProcessingStatus string                         `json:"processing_status"`
		Observation      desktopconnection.Observation  `json:"observation"`
		Verification     desktopconnection.Verification `json:"verification"`
	}{version, "accepted_local_report", o, v})
}
