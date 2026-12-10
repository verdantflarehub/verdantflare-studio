package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// MaxSafeRevision is the largest revision a browser can round-trip exactly.
const MaxSafeRevision int64 = 1<<53 - 1

var strongRevision = regexp.MustCompile(`^"[1-9][0-9]{0,15}"$`)

// ParseRevisionTag accepts exactly one strong ETag carrying a positive decimal
// revision within the JavaScript safe-integer range ("1".."9007199254740991").
func ParseRevisionTag(tag string) (int64, bool) {
	if !strongRevision.MatchString(tag) {
		return 0, false
	}
	n, err := strconv.ParseInt(tag[1:len(tag)-1], 10, 64)
	if err != nil || n < 1 || n > MaxSafeRevision {
		return 0, false
	}
	return n, true
}

// PasswordChange is the exact browser and Core request shape. Passwords are
// never trimmed, normalized or logged.
type PasswordChange struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// Valid mirrors Core's rule so obviously invalid input never reaches Core.
func (p PasswordChange) Valid() bool {
	return utf8.ValidString(p.CurrentPassword) && utf8.ValidString(p.NewPassword) &&
		len(p.CurrentPassword) >= 1 && len(p.CurrentPassword) <= 72 &&
		utf8.RuneCountInString(p.NewPassword) >= 12 && len(p.NewPassword) <= 72 &&
		p.CurrentPassword != p.NewPassword
}

// ChangePassword forwards one verified browser request to Core. Client errors
// (400/401/403/423 and similar) are relayed; Core failures become 503.
func (s *Station) ChangePassword(ctx context.Context, token string, in PasswordChange) Result {
	if token == "" {
		return Error(401, "UNAUTHENTICATED")
	}
	if !in.Valid() {
		return Error(400, "INVALID_ARGUMENT")
	}
	body, err := json.Marshal(in)
	if err != nil {
		return Error(400, "INVALID_ARGUMENT")
	}
	out, _ := s.settingsCall(ctx, token, http.MethodPost, "/identity/password/v1", "", body)
	if out.Status == 200 {
		var changed struct {
			Changed bool `json:"changed"`
		}
		if strictjson.Decode(bytes.NewReader(out.Data), 4096, &changed) != nil || !changed.Changed {
			return Error(503, "SERVICE_UNAVAILABLE")
		}
		// Core revoked the user's other sessions; no read cache may outlive that.
		s.ForgetAllIdentities()
	}
	return out
}

// ServerSettings is the Studio facade document: Core's Station-global settings
// plus Studio's own build version, which Core never supplies.
type ServerSettings struct {
	StationID     string `json:"station_id"`
	DisplayName   string `json:"display_name"`
	EffectiveName string `json:"effective_name"`
	CoreVersion   string `json:"core_version"`
	StudioVersion string `json:"studio_version"`
	Revision      int64  `json:"revision"`
	UpdatedAt     string `json:"updated_at"`
}

// ServerSettingsUpdate is the only writable field.
type ServerSettingsUpdate struct {
	DisplayName string `json:"display_name"`
}

// ServerSettings reads (GET) or renames (PUT with If-Match) the Station-global
// settings. studioVersion falls back to "dev" when the build carries none.
func (s *Station) ServerSettings(ctx context.Context, token, method, ifMatch string, update *ServerSettingsUpdate, studioVersion string) Result {
	if token == "" {
		return Error(401, "UNAUTHENTICATED")
	}
	var body []byte
	switch method {
	case http.MethodGet:
		if ifMatch != "" || update != nil {
			return Error(400, "INVALID_ARGUMENT")
		}
	case http.MethodPut:
		if _, ok := ParseRevisionTag(ifMatch); !ok || update == nil {
			return Error(400, "INVALID_ARGUMENT")
		}
		body, _ = json.Marshal(update)
	default:
		return Error(405, "METHOD_NOT_ALLOWED")
	}
	out, etag := s.settingsCall(ctx, token, method, "/station/settings/v1", ifMatch, body)
	if out.Status != 200 {
		return out
	}
	var core struct {
		StationID     string `json:"station_id"`
		DisplayName   string `json:"display_name"`
		EffectiveName string `json:"effective_name"`
		CoreVersion   string `json:"core_version"`
		Revision      int64  `json:"revision"`
		UpdatedAt     string `json:"updated_at"`
	}
	if strictjson.Decode(bytes.NewReader(out.Data), 16<<10, &core) != nil || !project.ValidID(core.StationID) ||
		strings.TrimSpace(core.EffectiveName) == "" || core.Revision < 1 || core.Revision > MaxSafeRevision {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	if _, err := time.Parse(time.RFC3339Nano, core.UpdatedAt); err != nil {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	want := `"` + strconv.FormatInt(core.Revision, 10) + `"`
	if etag != "" && etag != want {
		return Error(503, "SERVICE_UNAVAILABLE")
	}
	if strings.TrimSpace(studioVersion) == "" {
		studioVersion = "dev"
	}
	data, _ := json.Marshal(ServerSettings{
		StationID: core.StationID, DisplayName: core.DisplayName, EffectiveName: core.EffectiveName,
		CoreVersion: core.CoreVersion, StudioVersion: studioVersion, Revision: core.Revision, UpdatedAt: core.UpdatedAt,
	})
	return Result{Status: 200, Data: data, RequestID: out.RequestID, ETag: want}
}

// settingsCall sends one bounded request and returns the relayed JSON plus the
// single Core ETag (empty when absent; "-" when duplicated so callers reject).
func (s *Station) settingsCall(ctx context.Context, token, method, path, ifMatch string, body []byte) (Result, string) {
	var reader io.Reader = http.NoBody
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, reader)
	if err != nil {
		return Error(503, "SERVICE_UNAVAILABLE"), ""
	}
	id := ID()
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Request-ID", id)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return Error(503, "SERVICE_UNAVAILABLE"), ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 || resp.StatusCode < 200 || (resp.StatusCode >= 300 && resp.StatusCode < 400) {
		return Error(503, "SERVICE_UNAVAILABLE"), ""
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10+1))
	if err != nil || len(b) > 64<<10 || !json.Valid(b) {
		return Error(503, "SERVICE_UNAVAILABLE"), ""
	}
	etag := ""
	if tags := resp.Header.Values("ETag"); len(tags) == 1 {
		etag = tags[0]
	} else if len(tags) > 1 {
		etag = "-"
	}
	return Result{Status: resp.StatusCode, Data: b, RequestID: id}, etag
}
