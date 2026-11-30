package desktopconnection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const contentCredentialResolveRoute = "/internal/identity/content-credentials/resolve/v1"

// ContentCredentialKind is only a routing hint from the current trusted Core.
// It cannot construct a management Principal or business authorization.
func (c *CredentialConsumer) ContentCredentialKind(ctx context.Context, token string) (string, error) {
	if c == nil || c.store == nil || c.core == nil || !desktopBearer(token) {
		return "", ErrUnauthorized
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := c.core.Call(ctx, contentCredentialResolveRoute, credentialLocation{token, c.store.station})
	if err != nil {
		if errors.Is(err, serviceidentity.ErrDenied) {
			return "", ErrUnauthorized
		}
		if errors.Is(err, serviceidentity.ErrRateLimited) {
			return "", ErrCredentialRateLimited
		}
		return "", ErrUnavailable
	}
	var out struct {
		StationID string `json:"station_id"`
		Kind      string `json:"kind"`
	}
	var fields map[string]json.RawMessage
	if strictjson.Decode(bytes.NewReader(raw), 1024, &out) != nil || json.Unmarshal(raw, &fields) != nil || len(fields) != 2 ||
		out.StationID != c.store.station || (out.Kind != "management" && out.Kind != "business_mcp") || ctx.Err() != nil {
		return "", ErrUnauthorized
	}
	return out.Kind, nil
}
