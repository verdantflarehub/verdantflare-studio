package desktopoauth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const browserCookieName = "__Host-vf-business-browser"
const browserFlowCookiePrefix = "__Host-vf-browser-flow-"

type BrowserBoundary struct{ origin string }

type BrowserCallback struct{ IntentID, State, HandoffRef string }

// Callback parses only the registered local navigation shape. Possession and
// state validation still happen against the durable original flow before Core.
func (b *BrowserBoundary) Callback(r *http.Request, path string) (BrowserCallback, error) {
	var empty BrowserCallback
	if b == nil || r == nil || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#%\\") || r.Method != "GET" || r.URL.Path != path || r.URL.RawPath != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 || len(r.Header.Values("Authorization")) != 0 || len(r.URL.RawQuery) == 0 || len(r.URL.RawQuery) > maxBody {
		return empty, ErrBrowserDenied
	}
	v, e := url.ParseQuery(r.URL.RawQuery)
	if e != nil || len(v) != 3 {
		return empty, ErrBrowserDenied
	}
	for _, key := range []string{"intent_id", "state", "handoff_ref"} {
		if len(v[key]) != 1 {
			return empty, ErrBrowserDenied
		}
	}
	out := BrowserCallback{v.Get("intent_id"), v.Get("state"), v.Get("handoff_ref")}
	if !browserID(out.IntentID) || !browserSecret(out.State) || !browserOpaque(out.HandoffRef, 256) {
		return empty, ErrBrowserDenied
	}
	return out, nil
}

var browserDNSLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var browserNumericHost = regexp.MustCompile(`^(?:[0-9]+|0[xX][0-9a-fA-F]*)$`)

func NewBrowserBoundary(origin string) (*BrowserBoundary, error) {
	u, e := url.Parse(origin)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || origin != "https://"+u.Host || strings.ContainsAny(origin, "\\% \t\r\n?#") || u.Opaque != "" {
		return nil, ErrInvalid
	}
	host := u.Hostname()
	labels := strings.Split(host, ".")
	if len(host) > 253 || net.ParseIP(host) != nil || browserNumericHost.MatchString(labels[len(labels)-1]) {
		return nil, ErrInvalid
	}
	for _, label := range labels {
		if !browserDNSLabel.MatchString(label) {
			return nil, ErrInvalid
		}
	}
	authority := host
	if port := u.Port(); port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 || port == "443" || strconv.Itoa(n) != port {
			return nil, ErrInvalid
		}
		authority += ":" + port
	}
	if authority != u.Host {
		return nil, ErrInvalid
	}
	return &BrowserBoundary{origin}, nil
}

// NewBrowserFlowSecrets is for the same-origin controller BEFORE Prepare.
// Keep these independent values only in the outgoing cookie/callback state;
// the durable flow stores their SHA-256 digests, never the raw strings.
func NewBrowserFlowSecrets() (binding, state string, err error) {
	makeSecret := func() (string, error) {
		b := make([]byte, 32)
		if _, e := rand.Read(b); e != nil {
			return "", ErrUnavailable
		}
		return base64.RawURLEncoding.EncodeToString(b), nil
	}
	if binding, err = makeSecret(); err != nil {
		return "", "", err
	}
	if state, err = makeSecret(); err != nil {
		return "", "", err
	}
	if binding == state {
		return "", "", ErrUnavailable
	}
	return binding, state, nil
}

// Mutation verifies Origin plus an independent CSRF proof from controlled
// page/flow state. It does not create a CSRF bootstrap or authenticate a user.
func (b *BrowserBoundary) Mutation(r *http.Request, csrfDigest []byte) error {
	proof, e := b.mutationHeaders(r)
	if e != nil || len(csrfDigest) != 32 {
		return ErrBrowserDenied
	}
	h := sha256.Sum256([]byte(proof))
	if subtle.ConstantTimeCompare(h[:], csrfDigest) != 1 {
		return ErrBrowserDenied
	}
	return nil
}

func (b *BrowserBoundary) mutationHeaders(r *http.Request) (string, error) {
	if b == nil || r == nil || r.Method != "POST" || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery ||
		len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != b.origin || len(r.Header.Values("Authorization")) != 0 ||
		len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" || len(r.Header.Values("Content-Encoding")) != 0 ||
		len(r.Header.Values("X-CSRF-Token")) != 1 || !browserSecret(r.Header.Get("X-CSRF-Token")) ||
		len(r.Header.Values("Sec-Fetch-Site")) > 1 || (r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin") {
		return "", ErrBrowserDenied
	}
	return r.Header.Get("X-CSRF-Token"), nil
}

func browserCookieCounts(r *http.Request) (map[string]int, int) {
	counts := map[string]int{}
	flowCount := 0
	for _, line := range r.Header.Values("Cookie") {
		for _, piece := range strings.Split(line, ";") {
			name, _, ok := strings.Cut(strings.TrimSpace(piece), "=")
			if !ok {
				continue
			}
			if name == browserCookieName || strings.HasPrefix(name, browserFlowCookiePrefix) || strings.HasPrefix(name, browserCSRFCookiePrefix) || strings.HasPrefix(name, oauthRequestCookiePrefix) || strings.HasPrefix(name, nativePreparationCookiePrefix) {
				counts[name]++
				if strings.HasPrefix(name, browserFlowCookiePrefix) {
					flowCount++
				}
			}
		}
	}
	return counts, flowCount
}
func strictBrowserCookie(r *http.Request, name string) (string, error) {
	if r == nil {
		return "", ErrBrowserDenied
	}
	counts, n := browserCookieCounts(r)
	if n > 4 || counts[name] != 1 {
		return "", ErrBrowserDenied
	}
	value := ""
	found := 0
	for _, c := range r.Cookies() {
		if c.Name == name {
			found++
			value = c.Value
			if c.Quoted {
				return "", ErrBrowserDenied
			}
		}
	}
	if found != 1 || !browserSecret(value) {
		return "", ErrBrowserDenied
	}
	return value, nil
}
func (b *BrowserBoundary) FlowCookie(r *http.Request, intent string) (string, error) {
	if b == nil || !browserID(intent) {
		return "", ErrBrowserDenied
	}
	return strictBrowserCookie(r, browserFlowCookiePrefix+intent)
}
func (b *BrowserBoundary) BusinessCookie(r *http.Request) (string, error) {
	if b == nil {
		return "", ErrBrowserDenied
	}
	return strictBrowserCookie(r, browserCookieName)
}
func (b *BrowserBoundary) CanStart(r *http.Request, intent string) error {
	if b == nil || r == nil || !browserID(intent) {
		return ErrBrowserDenied
	}
	counts, n := browserCookieCounts(r)
	if n >= 4 || counts[browserFlowCookiePrefix+intent] != 0 {
		return ErrBrowserFlowBusy
	}
	return nil
}
func setBrowserCookie(w http.ResponseWriter, name, secret string, expires time.Time, limit time.Duration) error {
	now := time.Now()
	ttl := int(expires.Sub(now).Seconds())
	if !browserSecret(secret) || ttl < 1 || expires.After(now.Add(limit)) {
		return ErrBrowserDenied
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: secret, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: ttl, Expires: expires.UTC().Truncate(time.Second)})
	return nil
}
func (b *BrowserBoundary) SetFlowCookie(w http.ResponseWriter, intent, secret string, expires time.Time) error {
	if b == nil || !browserID(intent) {
		return ErrBrowserDenied
	}
	return setBrowserCookie(w, browserFlowCookiePrefix+intent, secret, expires, 5*time.Minute)
}
func (b *BrowserBoundary) SetBusinessCookie(w http.ResponseWriter, secret string, expires time.Time) error {
	if b == nil {
		return ErrBrowserDenied
	}
	return setBrowserCookie(w, browserCookieName, secret, expires, 8*time.Hour)
}
func (b *BrowserBoundary) ClearFlowCookie(w http.ResponseWriter, intent string) error {
	if b == nil || !browserID(intent) {
		return ErrBrowserDenied
	}
	clearBrowserCookie(w, browserFlowCookiePrefix+intent)
	return nil
}
func (b *BrowserBoundary) ClearBusinessCookie(w http.ResponseWriter) {
	if b != nil {
		clearBrowserCookie(w, browserCookieName)
	}
}
func clearBrowserCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(1, 0).UTC()})
}
