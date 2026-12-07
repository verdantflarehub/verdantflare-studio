package application

import (
	"context"
	"slices"

	"github.com/verdantflarehub/verdantflare-studio/internal/dashboard"
)

// DesktopManager uses a fresh identity so the five-second WS probe observes
// revocation and permission changes rather than the normal read cache.
func (s *Station) DesktopManager(ctx context.Context, token, requestID string) (dashboard.Actor, int) {
	s.ForgetIdentity(token)
	identity, status := s.verifiedIdentity(ctx, token, requestID)
	if status != 200 {
		return dashboard.Actor{}, status
	}
	if !slices.Contains(identity.Roles, "admin") || !slices.Contains(identity.Scopes, "app:read") || !slices.Contains(identity.Scopes, "app:manage") {
		return dashboard.Actor{}, 403
	}
	return dashboardActorFromIdentity(identity), 200
}
