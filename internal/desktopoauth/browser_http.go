package desktopoauth

import (
	"bytes"
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const BrowserHTTPRoot = "/identity/business-browser/"

// Navigation names/paths MUST come from the reviewed provider delivery; there
// are deliberately no default names or real provider host assumptions.
type BrowserNavigation struct {
	ProviderRef, Origin, Path, RequestParameter, StateParameter string
	Mode                                                        string
}

const BrowserNavigationQuery = "query"
const BrowserNavigationFragment = "fragment"
const centerBrowserProvider = "verdantflare-center"

var browserParameter = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var browserNavigationPath = regexp.MustCompile(`^/[a-z0-9/_-]*$`)

func (n BrowserNavigation) valid() bool {
	if n.ProviderRef == centerBrowserProvider {
		if n.Mode != BrowserNavigationFragment || n.Path != "/agent-handoff" || n.RequestParameter != "request_ref" || n.StateParameter != "state" {
			return false
		}
	} else if n.Mode != BrowserNavigationQuery {
		return false
	}
	_, e := NewBrowserBoundary(n.Origin)
	u, pe := url.Parse(n.Origin + n.Path)
	return e == nil && pe == nil && flowProvider.MatchString(n.ProviderRef) && browserNavigationPath.MatchString(n.Path) && !strings.Contains(n.Path, "//") &&
		u.Path == n.Path && u.RawPath == "" && u.RawQuery == "" && u.Fragment == "" &&
		browserParameter.MatchString(n.RequestParameter) && browserParameter.MatchString(n.StateParameter) && n.RequestParameter != n.StateParameter
}
func (n BrowserNavigation) location(i BrowserIntent, state string) (string, error) {
	if !n.valid() || i.ProviderRef != n.ProviderRef || !browserOpaque(i.RequestRef, 256) || !browserSecret(state) {
		return "", ErrUnavailable
	}
	q := url.Values{n.RequestParameter: {i.RequestRef}, n.StateParameter: {state}}
	if n.Mode == BrowserNavigationFragment {
		if !handoffReference(i.RequestRef) {
			return "", ErrUnavailable
		}
		return n.Origin + n.Path + "#" + q.Encode(), nil
	}
	return n.Origin + n.Path + "?" + q.Encode(), nil
}

type BrowserHTTPHandler struct {
	boundary   *BrowserBoundary
	flows      *BrowserFlowService
	sources    *SourceKeys
	targets    BrowserTargetAuthority
	navigation map[string]BrowserNavigation
	logger     *slog.Logger
}

// This constructor does not register any route or start a listener. Production
// must supply actual trusted target authority and provider-reviewed navigation.
func NewBrowserHTTPHandler(origin string, flows *BrowserFlowService, sources *SourceKeys, targets BrowserTargetAuthority, navigation []BrowserNavigation, logger *slog.Logger) (*BrowserHTTPHandler, error) {
	b, e := NewBrowserBoundary(origin)
	if e != nil || flows == nil || sources == nil || sources.station != flows.station || targets == nil || targets.StationID() != flows.station || len(navigation) == 0 || logger == nil {
		return nil, ErrInvalid
	}
	nav := map[string]BrowserNavigation{}
	for _, n := range navigation {
		if !n.valid() {
			return nil, ErrInvalid
		}
		if _, exists := nav[n.ProviderRef]; exists {
			return nil, ErrInvalid
		}
		nav[n.ProviderRef] = n
	}
	return &BrowserHTTPHandler{b, flows, sources, targets, nav, logger}, nil
}

// Buffer the entire small response so a panic or local failure never sends a
// half Cookie/JSON result. No request, URL, raw error, panic or stack is logged.
type browserHTTPResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *browserHTTPResponse) Header() http.Header { return b.header }
func (b *browserHTTPResponse) WriteHeader(n int) {
	if b.status == 0 {
		b.status = n
	}
}
func (b *browserHTTPResponse) Write(p []byte) (int, error) {
	if b.body.Len()+len(p) > maxBody {
		return 0, ErrUnavailable
	}
	if b.status == 0 {
		b.status = 200
	}
	return b.body.Write(p)
}
func newBrowserHTTPResponse() *browserHTTPResponse {
	return &browserHTTPResponse{header: make(http.Header)}
}

func browserHTTPFailure(w http.ResponseWriter, e error) {
	status, code := 503, "temporarily_unavailable"
	switch {
	case errors.Is(e, ErrBrowserRateLimited):
		status, code = 429, "rate_limited"
	case errors.Is(e, ErrBrowserFlowBusy):
		status, code = 409, "operation_pending"
	case errors.Is(e, ErrBrowserFlowRecoveryRequired):
		status, code = 409, "recovery_required"
	case errors.Is(e, ErrBrowserIntentConsumed):
		status, code = 409, "intent_consumed"
	case errors.Is(e, ErrBrowserDenied), errors.Is(e, ErrInvalid):
		status, code = 403, "request_denied"
	}
	writeJSON(w, status, struct {
		Error string `json:"error"`
	}{code})
}

func (h *BrowserHTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	response := newBrowserHTTPResponse()
	op := "unknown"
	defer func() {
		if recover() != nil {
			response = newBrowserHTTPResponse()
			browserHTTPFailure(response, ErrUnavailable)
		}
		response.header.Set("Cache-Control", "no-store")
		response.header.Set("Referrer-Policy", "no-referrer")
		response.header.Set("X-Content-Type-Options", "nosniff")
		if response.header.Get("Content-Security-Policy") == "" {
			response.header.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		}
		if response.status == 0 {
			response.status = 503
		}
		h.logger.LogAttrs(context.Background(), slog.LevelInfo, "business browser request", slog.String("operation", op), slog.Int("status", response.status))
		for k, values := range response.header {
			for _, v := range values {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(response.status)
		_, _ = w.Write(response.body.Bytes())
	}()
	if r == nil || r.URL == nil || r.URL.RawPath != "" || r.Host != strings.TrimPrefix(h.boundary.origin, "https://") {
		browserHTTPFailure(response, ErrBrowserDenied)
		return
	}
	method := "POST"
	switch r.URL.Path {
	case BrowserHTTPRoot + "csrf":
		op = "csrf"
		method = "GET"
	case BrowserHTTPRoot + "prepare":
		op = "prepare"
	case BrowserHTTPRoot + "start":
		op = "start"
	case BrowserHTTPRoot + "callback":
		op = "callback"
		method = "GET"
	case BrowserHTTPRoot + "confirm-delivery":
		op = "confirm-delivery"
	case BrowserHTTPRoot + "cancel":
		op = "cancel"
	case BrowserHTTPRoot + "recover":
		op = "recover"
	case BrowserHTTPRoot + "resume":
		op = "resume"
	case BrowserHTTPRoot + "logout":
		op = "logout"
	default:
		response.WriteHeader(404)
		return
	}
	fragmentPost := op == "callback" && r.Method == "POST" && h.navigation[centerBrowserProvider].Mode == BrowserNavigationFragment
	if r.Method != method && !fragmentPost {
		response.Header().Set("Allow", method)
		response.WriteHeader(405)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	control := http.NewResponseController(w)
	_ = control.SetReadDeadline(deadline)
	_ = control.SetWriteDeadline(deadline)
	source, e := h.sources.Key(r)
	if e == nil {
		e = h.flows.limitHTTP(ctx, source)
	}
	if e != nil {
		browserHTTPFailure(response, e)
		return
	}
	if op == "csrf" {
		h.csrf(ctx, response, r)
		return
	}
	if op == "callback" {
		if fragmentPost {
			h.fragmentCallback(ctx, response, r)
			return
		}
		if r.URL.RawQuery == "" && h.navigation[centerBrowserProvider].Mode == BrowserNavigationFragment {
			h.handoffReceiver(response, r)
			return
		}
		h.callback(ctx, response, r)
		return
	}
	proof, e := h.boundary.VerifyCSRF(ctx, h.flows, r)
	if e != nil {
		browserHTTPFailure(response, e)
		return
	}
	if op == "resume" {
		h.resume(ctx, response, r)
		return
	}
	if op == "prepare" {
		h.prepare(ctx, response, r, proof)
		return
	}
	if op == "logout" {
		var empty struct{}
		if strictjson.Decode(r.Body, maxBody, &empty) != nil {
			browserHTTPFailure(response, ErrBrowserDenied)
			return
		}
		secret, e := h.boundary.BusinessCookie(r)
		if e == nil {
			e = h.flows.core.Revoke(ctx, secret)
		}
		if e == nil || errors.Is(e, ErrBrowserDenied) {
			h.boundary.ClearBusinessCookie(response)
		}
		if e != nil {
			browserHTTPFailure(response, e)
			return
		}
		writeJSON(response, 200, map[string]string{"status": "signed_out"})
		return
	}
	var in struct {
		IntentID string `json:"intent_id"`
		State    string `json:"state,omitempty"`
	}
	if strictjson.Decode(r.Body, maxBody, &in) != nil || !browserID(in.IntentID) || (op == "start" && !browserSecret(in.State)) || (op != "start" && in.State != "") {
		browserHTTPFailure(response, ErrBrowserDenied)
		return
	}
	ref, target, e := h.reference(ctx, r, in.IntentID)
	if e != nil {
		browserHTTPFailure(response, e)
		return
	}
	switch op {
	case "start":
		if e = h.checkTarget(ctx, r, ref, target, in.State); e != nil {
			break
		}
		var registered BrowserIntent
		registered, e = h.flows.Register(ctx, ref)
		if e != nil {
			break
		}
		var location string
		location, e = h.navigation[registered.ProviderRef].location(registered, in.State)
		if e == nil {
			writeJSON(response, 200, map[string]string{"status": "navigate", "location": location})
			return
		}
	case "confirm-delivery":
		if e = h.checkTarget(ctx, r, ref, target, ""); e != nil {
			break
		}
		var secret string
		secret, e = h.boundary.BusinessCookie(r)
		if e != nil {
			break
		}
		_, e = h.flows.Confirm(ctx, ref, secret)
		if e == nil {
			_ = h.boundary.ClearFlowCookie(response, in.IntentID)
			writeJSON(response, 200, map[string]string{"status": "completed"})
			return
		}
	case "cancel", "recover":
		if op == "cancel" {
			_, e = h.flows.Cancel(ctx, ref)
		} else {
			_, e = h.flows.Recover(ctx, ref)
		}
		if e == nil {
			_ = h.boundary.ClearFlowCookie(response, in.IntentID)
			writeJSON(response, 200, map[string]string{"status": "restart_required"})
			return
		}
	}
	browserHTTPFailure(response, e)
}

func (h *BrowserHTTPHandler) csrf(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	e := h.boundary.CSRFNavigation(r, BrowserHTTPRoot+"csrf")
	if e == nil {
		e = h.boundary.CanIssueCSRF(r)
	}
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	issue, e := h.flows.IssueCSRF(ctx)
	if e == nil {
		e = h.boundary.SetCSRFCookie(w, issue)
	}
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	writeJSON(w, 200, issue) // Binding is json:"-"; the page receives only its proof.
}

func businessCookiePresent(r *http.Request) bool {
	counts, _ := browserCookieCounts(r)
	return counts[browserCookieName] != 0
}
func (h *BrowserHTTPHandler) prepare(ctx context.Context, w http.ResponseWriter, r *http.Request, proof BrowserCSRFProof) {
	if businessCookiePresent(r) {
		browserHTTPFailure(w, ErrBrowserDenied)
		return
	}
	var input struct {
		TargetRef string `json:"target_ref"`
	}
	if strictjson.Decode(r.Body, maxBody, &input) != nil || !browserOpaque(input.TargetRef, 256) {
		browserHTTPFailure(w, ErrBrowserDenied)
		return
	}
	target, e := h.resolveTarget(ctx, r, input.TargetRef)
	if e == nil && (!validBrowserTarget(target) || h.navigation[target.ProviderRef].ProviderRef == "") {
		e = ErrBrowserDenied
	}
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	id, e := flowID()
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	if e = h.boundary.CanStart(r, id); e != nil {
		browserHTTPFailure(w, e)
		return
	}
	binding, state, e := NewBrowserFlowSecrets()
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	expires := time.Now().Add(4*time.Minute + 55*time.Second)
	if target.ExpiresAt.Before(expires) {
		expires = target.ExpiresAt
	}
	in := BrowserFlowStart{BrowserBegin: BrowserBegin{id, target.ProviderRef, target.OrganizationID, target.ContextSHA256, binding, expires}, State: state}
	var out BrowserFlowInfo
	if strings.HasPrefix(input.TargetRef, nativeTargetPrefix) {
		targets, ok := h.targets.(*NativeBrowserTargets)
		if !ok {
			browserHTTPFailure(w, ErrBrowserDenied)
			return
		}
		preparationID := strings.TrimPrefix(input.TargetRef, nativeTargetPrefix)
		secret, err := strictBrowserCookie(r, nativePreparationCookiePrefix+preparationID)
		if err != nil {
			browserHTTPFailure(w, err)
			return
		}
		out, e = h.flows.prepareWithCSRFBinding(ctx, proof, in, input.TargetRef, func(ctx context.Context, tx pgx.Tx) error {
			return nativeBrowserErrorOrNil(targets.native.BindLogin(ctx, tx, preparationID, secret, id))
		})
	} else {
		out, e = h.flows.prepareWithCSRF(ctx, proof, in, input.TargetRef)
	}
	if e == nil {
		e = h.boundary.SetFlowCookie(w, id, binding, out.ExpiresAt)
	}
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	writeJSON(w, 201, struct {
		IntentID  string    `json:"intent_id"`
		State     string    `json:"state"`
		ExpiresAt time.Time `json:"expires_at"`
	}{id, state, out.ExpiresAt})
}

func (h *BrowserHTTPHandler) reference(ctx context.Context, r *http.Request, intent string) (BrowserReference, string, error) {
	binding, e := h.boundary.FlowCookie(r, intent)
	if e != nil {
		return BrowserReference{}, "", e
	}
	return h.flows.originalReference(ctx, intent, binding)
}
func (h *BrowserHTTPHandler) resolveTarget(ctx context.Context, r *http.Request, target string) (BrowserTarget, error) {
	ref := BrowserTargetReference{Reference: target}
	if strings.HasPrefix(target, nativeTargetPrefix) {
		id := strings.TrimPrefix(target, nativeTargetPrefix)
		if !browserID(id) || nativeCookieCount(r) > 4 {
			return BrowserTarget{}, ErrBrowserDenied
		}
		binding, err := strictBrowserCookie(r, nativePreparationCookiePrefix+id)
		if err != nil {
			return BrowserTarget{}, err
		}
		ref.BrowserBinding = binding
	}
	if strings.HasPrefix(target, oauthTargetPrefix) {
		id := strings.TrimPrefix(target, oauthTargetPrefix)
		if !browserID(id) || oauthCookieCount(r) > 4 {
			return BrowserTarget{}, ErrBrowserDenied
		}
		binding, err := strictBrowserCookie(r, oauthRequestCookiePrefix+id)
		if err != nil {
			return BrowserTarget{}, err
		}
		ref.BrowserBinding = binding
	}
	return h.targets.ResolveBrowserTarget(ctx, ref)
}

func (h *BrowserHTTPHandler) checkTarget(ctx context.Context, r *http.Request, ref BrowserReference, target, state string) error {
	fact, e := h.resolveTarget(ctx, r, target)
	if e != nil {
		return e
	}
	return h.flows.checkHTTPTarget(ctx, ref, fact, state)
}
func (h *BrowserHTTPHandler) callback(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if businessCookiePresent(r) {
		browserHTTPFailure(w, ErrBrowserDenied)
		return
	}
	in, e := h.boundary.Callback(r, BrowserHTTPRoot+"callback")
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	ref, target, e := h.reference(ctx, r, in.IntentID)
	if e == nil {
		var f browserFlowFact
		f, e = h.flows.fact(ctx, h.flows.pool, ref, false)
		if e == nil && f.provider == centerBrowserProvider {
			e = ErrBrowserDenied
		}
	}
	if e == nil {
		e = h.checkTarget(ctx, r, ref, target, in.State)
	}
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	out, e := h.flows.Complete(ctx, ref, in.State, in.HandoffRef)
	if e == nil {
		e = h.boundary.SetBusinessCookie(w, out.Secret, out.ExpiresAt)
	}
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	location, e := browserCompletionLocation(in.IntentID, target)
	if e != nil {
		browserHTTPFailure(w, e)
		return
	}
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusSeeOther)
}

var _ http.Handler = (*BrowserHTTPHandler)(nil)
