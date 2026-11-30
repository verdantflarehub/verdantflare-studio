package desktopconnection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const locateCredentialRoute = "/internal/identity/desktop-credentials/locate/v1"

// ResolveContentRequest has the exact callback shape used by Studio's existing
// Artifact HTTP coordinator. It never reads the body or trusts identity headers.
func (c *CredentialConsumer) ResolveContentRequest(ctx context.Context, r *http.Request, requestID string) (*CredentialAuthorization, error) {
	if r == nil || len(r.Header.Values("Authorization")) != 1 || len(r.Header.Values("Cookie")) != 0 {
		return nil, ErrUnauthorized
	}
	for _, key := range []string{"X-User-Id", "X-Organization-Id", "X-Connection-Id"} {
		if len(r.Header.Values(key)) != 0 {
			return nil, ErrUnauthorized
		}
	}
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return nil, ErrUnauthorized
	}
	return c.ResolveTransfer(ctx, strings.TrimPrefix(header, "Bearer "), requestID)
}

type credentialLocation struct {
	Token     string `json:"token"`
	StationID string `json:"station_id"`
}

// ResolveTransfer locates the ORIGINAL connection of this request's token.
// Core fully introspects it; the existing Resolve path then checks the same
// facts against Studio's current connection and a second fresh Core lookup.
// No caller-supplied connection header, source label or object grants access.
func (c *CredentialConsumer) ResolveTransfer(ctx context.Context, token, requestID string) (*CredentialAuthorization, error) {
	if c == nil || c.store == nil || c.core == nil || !desktopBearer(token) || !validID(requestID) {
		return nil, ErrUnauthorized
	}
	originalDone := ctx.Done()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	raw, err := c.core.Call(ctx, locateCredentialRoute, credentialLocation{token, c.store.station})
	if err != nil {
		if errors.Is(err, serviceidentity.ErrDenied) {
			return nil, ErrUnauthorized
		}
		if errors.Is(err, serviceidentity.ErrRateLimited) {
			return nil, ErrCredentialRateLimited
		}
		return nil, ErrUnavailable
	}
	var p credentialPrincipal
	if strictjson.Decode(bytes.NewReader(raw), 16<<10, &p) != nil || !validID(p.ConnectionID) {
		return nil, ErrUnauthorized
	}
	var fields map[string]json.RawMessage
	var expires string
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 15 || json.Unmarshal(fields["expires_at"], &expires) != nil || expires != p.ExpiresAt.UTC().Format(time.RFC3339Nano) ||
		!p.ExpiresAt.After(time.Now()) || p.ExpiresAt.After(time.Now().Add(8*time.Hour)) {
		return nil, ErrUnauthorized
	}
	current, err := c.store.CurrentContext(ctx, p.ConnectionID)
	if err != nil {
		return nil, err
	}
	if !credentialMatches(p, current) {
		return nil, ErrUnauthorized
	}
	return c.resolve(ctx, token, p.ConnectionID, requestID, &p, originalDone)
}
