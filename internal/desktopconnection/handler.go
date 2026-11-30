package desktopconnection

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const ContextPath = "/internal/identity/desktop-connections/context/v1"

type ContextHandler struct {
	registry *serviceidentity.Registry
	store    *Store
}

// The returned handler belongs to Studio's separate internal TLS listener. It
// must not be mounted under the old browser/administrator authentication chain.
func NewContextHandler(registry *serviceidentity.Registry, store *Store) (*ContextHandler, error) {
	if registry == nil || store == nil || registry.Receiver() != "studio" || registry.StationID() != store.StationID() {
		return nil, ErrInvalid
	}
	return &ContextHandler{registry, store}, nil
}
func (h *ContextHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path != ContextPath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Method not allowed", 405)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	peer, e := h.registry.Authenticate(ctx, r)
	if e != nil {
		status := http.StatusUnauthorized
		if errors.Is(e, serviceidentity.ErrUnavailable) {
			status = http.StatusServiceUnavailable
		}
		http.Error(w, "Service authentication failed", status)
		return
	}
	var in struct {
		StationID    string `json:"station_id"`
		ConnectionID string `json:"connection_id"`
	}
	invalid := len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" || len(r.Header.Values("Content-Encoding")) != 0
	if !invalid {
		invalid = strictjson.Decode(r.Body, 16<<10, &in) != nil
	}
	object := ""
	if !invalid && validID(in.ConnectionID) {
		object = in.ConnectionID
	}
	// One transaction consumes the service AND object buckets together. Invalid
	// authenticated requests also consume service quota without a fake object.
	if e = h.registry.Limit(ctx, peer, object); e != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(e, serviceidentity.ErrRateLimited) {
			status = http.StatusTooManyRequests
			w.Header().Set("Retry-After", "1")
		}
		http.Error(w, "Service request refused", status)
		return
	}
	if invalid {
		http.Error(w, "Invalid request", 400)
		return
	}
	if in.StationID != h.store.StationID() {
		http.Error(w, "Connection unavailable", 403)
		return
	}
	out, e := h.store.CurrentContext(ctx, in.ConnectionID)
	if e != nil {
		status := http.StatusForbidden
		if errors.Is(e, ErrUnavailable) {
			status = http.StatusServiceUnavailable
		}
		http.Error(w, "Connection unavailable", status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
