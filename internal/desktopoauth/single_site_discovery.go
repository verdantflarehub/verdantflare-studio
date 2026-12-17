package desktopoauth

import (
	"encoding/json"
	"net/http"
	"strings"
)

const (
	siteIssuerPath   = "/identity/mcp/oauth"
	siteASPath       = "/.well-known/oauth-authorization-server"
	siteResourcePath = "/.well-known/oauth-protected-resource"
)

// SiteDiscovery wraps the site's handler before SPA fallback. Only install
// after the issuer's register/authorize/token/revoke handlers are ready.
type SiteDiscovery struct {
	origin    string
	documents map[string][]byte
	resources map[string]bool
	next      http.Handler
}

func NewSiteDiscovery(origin string, paths []string, rootAlias bool, next http.Handler) (*SiteDiscovery, error) {
	if _, err := NewBrowserBoundary(origin); err != nil || next == nil || len(paths) == 0 {
		return nil, ErrInvalid
	}
	d := &SiteDiscovery{origin, make(map[string][]byte), make(map[string]bool), next}
	issuer := origin + siteIssuerPath
	metadata, err := json.Marshal(map[string]any{
		"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token",
		"registration_endpoint": issuer + "/register", "revocation_endpoint": issuer + "/revoke",
		"authorization_response_iss_parameter_supported": true,
		"response_types_supported":                       []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported": []string{"none"}, "revocation_endpoint_auth_methods_supported": []string{"none"},
		"code_challenge_methods_supported": []string{"S256"}, "scopes_supported": []string{"vf:mcp"},
	})
	if err != nil {
		return nil, err
	}
	d.documents[siteASPath+siteIssuerPath] = metadata
	d.documents[siteIssuerPath+siteASPath] = metadata
	if rootAlias {
		d.documents[siteASPath] = metadata
	}
	for _, p := range paths {
		if (p != "/mcp" && p != "/studio/mcp/portable-v1") || d.resources[p] {
			return nil, ErrInvalid
		}
		d.resources[p] = true
		doc, err := json.Marshal(map[string]any{"resource": origin + p, "authorization_servers": []string{issuer}, "bearer_methods_supported": []string{"header"}, "scopes_supported": []string{"vf:mcp"}})
		if err != nil {
			return nil, err
		}
		d.documents[siteResourcePath+p] = doc
		if p == "/mcp" && rootAlias {
			d.documents[siteResourcePath] = doc
		}
	}
	return d, nil
}

func (d *SiteDiscovery) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	doc, discovery := d.documents[p]
	if !discovery && !d.resources[p] {
		if strings.HasPrefix(p, siteResourcePath+"/") {
			http.NotFound(w, r)
			return
		}
		d.next.ServeHTTP(w, r)
		return
	}
	if len(r.Header.Values("Authorization")) > 1 || len(r.Header.Values("Origin")) > 1 {
		w.WriteHeader(400)
		return
	}
	if orig := r.Header.Get("Origin"); orig != "" && orig != d.origin {
		w.WriteHeader(403)
		return
	}
	if !publicHTTPBoundary(d.origin, r) || r.URL.RawQuery != "" || r.URL.ForceQuery {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if discovery {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		_, _ = w.Write(doc)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		d.next.ServeHTTP(w, r)
		return
	}
	// Leave authenticated dispatch and the existing same-origin session guard
	// to the actual gateway. A native unauthenticated probe never reaches it.
	if r.Header.Get("Authorization") != "" || (r.Method == http.MethodPost && r.Header.Get("Origin") == d.origin && r.Header.Get("Cookie") != "") {
		d.next.ServeHTTP(w, r)
		return
	}
	w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+d.origin+siteResourcePath+p+`", scope="vf:mcp"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
}
