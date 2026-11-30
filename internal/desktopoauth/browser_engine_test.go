package desktopoauth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// This is a real browser test of the production boundary functions and embedded
// receiver, not a persistent login, public ingress or native desktop test.
// Execute only in an existing dev container with its own browser installation.
func TestBrowserEngineAutomaticSecurityBoundary(t *testing.T) {
	python, chrome := os.Getenv("STUDIO_TEST_BROWSER_PYTHON"), os.Getenv("STUDIO_TEST_CHROME")
	if python == "" || chrome == "" {
		if os.Getenv("VERDANTFLARE_REQUIRE_BROWSER") == "1" {
			t.Fatal("required browser tools unavailable")
		}
		t.Skip("remote browser tools not configured")
	}
	if !filepath.IsAbs(python) || !filepath.IsAbs(chrome) {
		t.Fatal("controlled absolute browser tools required")
	}
	id1, id2, csrfID, oauthID := browserTestID(), browserTestID(), browserTestID(), browserTestID()
	binding, proof, err := NewBrowserFlowSecrets()
	if err != nil {
		t.Fatal("fixture secrets unavailable")
	}
	expires := time.Now().Add(2 * time.Minute)
	var boundary *BrowserBoundary
	var callbackCount atomic.Int64
	var fragmentSafe atomic.Bool
	fragmentSafe.Store(true)
	write := func(w http.ResponseWriter, status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	echo := func(w http.ResponseWriter, r *http.Request) {
		names := []string{}
		for _, c := range r.Cookies() {
			names = append(names, c.Name)
		}
		write(w, 200, map[string]any{"names": names, "site": r.Header.Get("Sec-Fetch-Site"), "method": r.Method})
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.URL.Path == "/echo" {
			echo(w, r)
			return
		}
		if r.Host != strings.TrimPrefix(boundary.origin, "https://") {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<!doctype html><title>Isolated cross-site fixture</title>")
			return
		}
		switch r.URL.Path {
		case "/bootstrap":
			errs := []error{
				boundary.SetFlowCookie(w, id1, binding, expires), boundary.SetFlowCookie(w, id2, binding, expires),
				boundary.SetBusinessCookie(w, binding, expires),
				boundary.SetCSRFCookie(w, BrowserCSRFIssue{BrowserCSRFProof{csrfID, binding, proof}, expires}),
				setBrowserCookie(w, oauthRequestCookiePrefix+oauthID, binding, expires, 5*time.Minute),
			}
			for _, e := range errs {
				if e != nil {
					write(w, 500, map[string]bool{"ok": false})
					return
				}
			}
			write(w, 200, map[string]bool{"ok": true})
		case "/clear-flow":
			_ = boundary.ClearFlowCookie(w, id1)
			write(w, 200, map[string]bool{"ok": true})
		case BrowserHTTPRoot + "csrf":
			if boundary.CSRFNavigation(r, r.URL.Path) != nil {
				write(w, 403, map[string]bool{"ok": false})
				return
			}
			write(w, 200, map[string]bool{"ok": true})
		case "/mutation":
			p, e := boundary.CSRFRequest(r)
			status := 403
			if e == nil && p.ID == csrfID && p.Binding == binding && p.Proof == proof {
				status = 200
			}
			write(w, status, map[string]bool{"ok": status == 200})
		case BrowserHTTPRoot + "callback":
			if r.Method == http.MethodGet {
				// The exact production HTML and nonce CSP, with no API interception.
				(&BrowserHTTPHandler{}).handoffReceiver(w, r)
				return
			}
			callbackCount.Add(1)
			if r.URL.Fragment != "" || strings.Contains(r.RequestURI, proof) || strings.Contains(r.Header.Get("Referer"), proof) || r.Header.Get("Referer") != "" {
				fragmentSafe.Store(false)
			}
			input, e := boundary.handoffPost(r)
			if e != nil || input.State != proof {
				write(w, 403, map[string]string{"error": "request_denied"})
				return
			}
			switch input.HandoffRef {
			case "fixture-unavailable":
				write(w, 503, map[string]string{"error": "temporarily_unavailable"})
			case "fixture-undelivered":
				write(w, 409, map[string]string{"error": "intent_consumed"})
			case "fixture-pending":
				if _, e = boundary.FlowCookie(r, id2); e != nil {
					write(w, 403, map[string]string{"error": "request_denied"})
					return
				}
				_ = boundary.SetBusinessCookie(w, binding, expires)
				write(w, 200, map[string]string{"status": "cookie_pending", "location": "/#/settings?browser_intent=" + id2})
			default:
				write(w, 403, map[string]string{"error": "request_denied"})
			}
		case "/stats":
			write(w, 200, map[string]any{"callbacks": callbackCount.Load(), "fragment_safe": fragmentSafe.Load()})
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<!doctype html><title>Isolated boundary fixture</title><p>Login remains unconfirmed.</p>")
		}
	}))
	defer server.Close()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal("fixture TLS key unavailable")
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Isolated boundary fixture"},
		DNSNames: []string{"vf-studio.test", "sub.vf-studio.test", "vf-provider.test"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal("fixture TLS certificate unavailable")
	}
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	port := strings.Split(server.Listener.Addr().String(), ":")[1]
	boundary, err = NewBrowserBoundary("https://vf-studio.test:" + port)
	if err != nil {
		t.Fatal("fixture boundary unavailable")
	}
	server.StartTLS()
	plain := httptest.NewServer(http.HandlerFunc(echo))
	defer plain.Close()
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal("fixture certificate parsing failed")
	}
	spki := sha256.Sum256(parsed.RawSubjectPublicKeyInfo)
	config, _ := json.Marshal(map[string]any{"origin": boundary.origin, "provider": "https://vf-provider.test:" + port,
		"subdomain": "https://sub.vf-studio.test:" + port, "http_origin": strings.Replace(plain.URL, "127.0.0.1", "vf-studio.test", 1),
		"spki": base64.StdEncoding.EncodeToString(spki[:]), "chrome": chrome, "proof": proof, "csrf_id": csrfID,
		"flow_names": []string{browserFlowCookiePrefix + id1, browserFlowCookiePrefix + id2}})
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "testdata/browser_engine_probe.py")
	cmd.Stdin = bytes.NewReader(config)
	// Raw browser output may contain URLs or fixture state; retain it only in
	// memory. The verifier emits named booleans and versions on success.
	out, err := cmd.Output()
	if err != nil || ctx.Err() != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			var failure struct {
				Error  string `json:"error"`
				Phase  string `json:"phase"`
				Reason string `json:"reason"`
			}
			if json.Unmarshal(exit.Stderr, &failure) == nil && len(failure.Error) < 100 && !strings.ContainsAny(failure.Error, " /:?&=\n") {
				t.Log("browser assertion", failure.Error)
				if len(failure.Phase) < 32 && len(failure.Reason) <= 150 && !strings.ContainsAny(failure.Reason, "\n\r") {
					t.Log("browser phase", failure.Phase, failure.Reason)
				}
			}
		}
		t.Fatal("isolated browser verification failed; no raw browser output logged")
	}
	var result struct {
		Schema  string   `json:"schema"`
		Browser string   `json:"browser"`
		Checks  []string `json:"checks"`
	}
	if json.Unmarshal(out, &result) != nil || result.Schema != "vf.browser-boundary-checks/v1" || len(result.Checks) != 23 || result.Browser == "" {
		t.Fatal("incomplete browser verification result")
	}
	seen := map[string]bool{}
	for _, check := range result.Checks {
		if seen[check] || !strings.HasPrefix(check, "browser_") {
			t.Fatal("invalid browser assertion set")
		}
		seen[check] = true
		t.Log("verified", check)
	}
	t.Log("browser", result.Browser)
}
