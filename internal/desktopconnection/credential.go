package desktopconnection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const introspectCredentialRoute = "/internal/identity/desktop-credentials/introspect/v1"

var ErrCredentialRateLimited = errors.New("desktop credential rate limit exceeded")

type CoreIdentityCaller interface {
	Receiver() string
	Call(context.Context, string, any) ([]byte, error)
}
type CredentialConsumer struct {
	store *Store
	core  CoreIdentityCaller
}

func (c *CredentialConsumer) StationID() string    { return c.store.StationID() }
func (c *CredentialConsumer) PublicOrigin() string { return c.store.PublicOrigin() }

func NewCredentialConsumer(store *Store, core CoreIdentityCaller) (*CredentialConsumer, error) {
	if store == nil || store.pool == nil || core == nil || core.Receiver() != "core" {
		return nil, ErrInvalid
	}
	return &CredentialConsumer{store, core}, nil
}

// This wire model cannot carry administrator roles, provider proof or secrets.
type credentialPrincipal struct {
	CredentialID       string    `json:"credential_id"`
	Kind               string    `json:"kind"`
	StationID          string    `json:"station_id"`
	OrganizationID     string    `json:"organization_id"`
	SubjectID          string    `json:"subject_id"`
	ConnectionID       string    `json:"connection_id"`
	DeviceID           string    `json:"device_id"`
	HostProductID      string    `json:"host_product_id"`
	Resource           string    `json:"resource"`
	ScopeID            string    `json:"scope_id"`
	ConnectionRevision int64     `json:"connection_revision"`
	AuthorizationEpoch int64     `json:"authorization_epoch"`
	MappingID          string    `json:"mapping_id"`
	MappingEpoch       int64     `json:"mapping_epoch"`
	ExpiresAt          time.Time `json:"expires_at"`
}
type credentialRequest struct {
	Token        string `json:"token"`
	StationID    string `json:"station_id"`
	ConnectionID string `json:"connection_id"`
	Resource     string `json:"resource"`
	ScopeID      string `json:"scope_id"`
}

// CredentialAuthorization belongs to one request only, not a session cache.
// Its fields are unexported so only a successful fresh Resolve can create it.
// It proves identity, NOT permission to a project, tool, artifact or instance.
type CredentialAuthorization struct {
	owner        *CredentialConsumer
	principal    project.Principal
	binding      Context
	validUntil   time.Time
	requestDone  <-chan struct{}
	mappingID    string
	mappingEpoch int64
}

func (a *CredentialAuthorization) Principal() project.Principal {
	if a == nil {
		return project.Principal{}
	}
	return a.principal
}

// SameRequestBinding compares two independently resolved authorizations. It
// does not extend either dispatch lease or grant permission. Long transfers
// must freshly Resolve and Recheck the replacement before every new dispatch.
func (a *CredentialAuthorization) SameRequestBinding(b *CredentialAuthorization) bool {
	return a != nil && b != nil && a.owner != nil && validID(a.mappingID) && a.mappingEpoch > 0 && a.principal.Valid() && a.owner == b.owner && a.principal == b.principal &&
		a.binding == b.binding && a.mappingID == b.mappingID && a.mappingEpoch == b.mappingEpoch &&
		a.requestDone == b.requestDone
}
func desktopBearer(token string) bool {
	if len(token) < 1 || len(token) > 4096 {
		return false
	}
	for _, b := range []byte(token) {
		if b < 33 || b > 126 {
			return false
		}
	}
	return true
}
func credentialMatches(p credentialPrincipal, c Context) bool {
	return validID(p.CredentialID) && validID(p.MappingID) && p.MappingEpoch > 0 && p.Kind == "business_mcp" &&
		p.StationID == c.StationID && p.OrganizationID == c.OrganizationID && p.SubjectID == c.OwnerUserID &&
		p.ConnectionID == c.ConnectionID && p.DeviceID == c.DeviceID && p.HostProductID == c.HostProductID && p.Resource == c.Resource &&
		p.ScopeID == c.ScopeID && p.ConnectionRevision == c.Revision && p.AuthorizationEpoch == c.AuthorizationEpoch &&
		c.Status == "active" && c.HostProductID == "workbuddy" && SupportedWorkBuddyScope(c.ScopeID) && c.Revision > 0 && c.AuthorizationEpoch > 0
}

// Resolve performs a fresh Core call and local primary-store read on EVERY
// invocation. The external bearer is only the encrypted internal JSON secret;
// it is never used as service Authorization or passed to the management cache.
func (c *CredentialConsumer) Resolve(ctx context.Context, token, connectionID, requestID string) (*CredentialAuthorization, error) {
	return c.resolve(ctx, token, connectionID, requestID, nil, ctx.Done())
}

func (c *CredentialConsumer) resolve(ctx context.Context, token, connectionID, requestID string, expected *credentialPrincipal, originalDone <-chan struct{}) (*CredentialAuthorization, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !desktopBearer(token) || !validID(connectionID) || !validID(requestID) {
		return nil, ErrUnauthorized
	}
	before, e := c.store.CurrentContext(ctx, connectionID)
	if e != nil {
		return nil, e
	}
	if before.Status != "active" || before.HostProductID != "workbuddy" || !SupportedWorkBuddyScope(before.ScopeID) {
		return nil, ErrForbidden
	}
	raw, e := c.core.Call(ctx, introspectCredentialRoute, credentialRequest{token, c.store.station, connectionID, before.Resource, before.ScopeID})
	if e != nil {
		if errors.Is(e, serviceidentity.ErrDenied) {
			return nil, ErrUnauthorized
		}
		if errors.Is(e, serviceidentity.ErrRateLimited) {
			return nil, ErrCredentialRateLimited
		}
		return nil, ErrUnavailable
	}
	var p credentialPrincipal
	if strictjson.Decode(bytes.NewReader(raw), 16<<10, &p) != nil || !credentialMatches(p, before) || !p.ExpiresAt.After(time.Now()) || p.ExpiresAt.After(time.Now().Add(8*time.Hour)) {
		return nil, ErrUnauthorized
	}
	// The frozen wire requires UTC RFC3339; offset forms are not silently
	// normalized into a different issuer's malformed response.
	var fields map[string]json.RawMessage
	var expires string
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 15 || json.Unmarshal(fields["expires_at"], &expires) != nil || expires != p.ExpiresAt.UTC().Format(time.RFC3339Nano) {
		return nil, ErrUnauthorized
	}
	if expected != nil {
		want := *expected
		want.ExpiresAt = p.ExpiresAt
		if p != want || p.ExpiresAt.After(expected.ExpiresAt) {
			return nil, ErrUnauthorized
		}
	}

	after, e := c.store.CurrentContext(ctx, connectionID)
	if e != nil {
		return nil, e
	}
	if before != after {
		return nil, ErrForbidden
	}
	until := time.Now().Add(2 * time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(until) {
		until = deadline
	}
	if p.ExpiresAt.Before(until) {
		until = p.ExpiresAt
	}
	return &CredentialAuthorization{owner: c, principal: project.Principal{OrganizationID: p.OrganizationID, SubjectID: p.SubjectID, RequestID: requestID}, binding: after, validUntil: until, requestDone: originalDone, mappingID: p.MappingID, mappingEpoch: p.MappingEpoch}, nil
}

// Recheck is the dispatch-time local connection guard for this SAME request.
// A new request/message must call Resolve again, including a new Core lookup.
func (c *CredentialConsumer) Recheck(ctx context.Context, a *CredentialAuthorization, requestID string) error {
	if a == nil || a.owner != c || a.principal.RequestID != requestID || !a.validUntil.After(time.Now()) {
		return ErrUnauthorized
	}
	select {
	case <-a.requestDone:
		return ErrUnauthorized
	default:
	}
	current, e := c.store.CurrentContext(ctx, a.binding.ConnectionID)
	if e != nil {
		return e
	}
	if current != a.binding || current.Status != "active" {
		return ErrForbidden
	}
	return nil
}
