package desktopoauth

import (
	"crypto/x509"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"

	"github.com/verdantflarehub/verdantflare-studio/internal/serviceidentity"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

func OpenSiteHTTP(file, origin string, session SiteSession, next http.Handler) (http.Handler, func(), error) {
	if !filepath.IsAbs(file) {
		return nil, nil, ErrInvalid
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, nil, ErrInvalid
	}
	defer f.Close()
	var c struct {
		Station     string         `json:"station_id"`
		Origin      string         `json:"public_origin"`
		Paths       []string       `json:"resources"`
		RootAlias   bool           `json:"root_alias"`
		CoreOrigin  string         `json:"core_origin"`
		CA          string         `json:"core_ca_file"`
		Credentials string         `json:"core_credentials_file"`
		Salt        string         `json:"source_salt_file"`
		Gateways    []netip.Prefix `json:"trusted_gateways"`
	}
	if strictjson.Decode(f, 16<<10, &c) != nil || c.Origin != origin || !filepath.IsAbs(c.CA) || !filepath.IsAbs(c.Credentials) || !filepath.IsAbs(c.Salt) {
		return nil, nil, ErrInvalid
	}
	pem, err := os.ReadFile(c.CA)
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(pem) {
		return nil, nil, ErrInvalid
	}
	salt := FileSalt(c.Salt)
	if _, err = salt(); err != nil {
		return nil, nil, ErrInvalid
	}
	sources, err := NewSourceKeys(c.Station, salt, c.Gateways)
	if err != nil {
		return nil, nil, ErrInvalid
	}
	cred := serviceidentity.FileCredentials(c.Credentials)
	if _, _, err = cred(); err != nil {
		return nil, nil, ErrInvalid
	}
	core, err := serviceidentity.NewClient(c.CoreOrigin, "core", roots, cred)
	if err != nil {
		return nil, nil, ErrInvalid
	}
	h, err := NewSiteHTTP(origin, c.Paths, c.RootAlias, core, sources, session, next)
	if err != nil {
		core.CloseIdleConnections()
		return nil, nil, err
	}
	return h, core.CloseIdleConnections, nil
}
