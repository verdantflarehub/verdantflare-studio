// Package desktopoauth consumes Core's desktop OAuth protocol at the Studio
// public boundary. Anonymous registration grants no user or device identity.
package desktopoauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
)

var ErrInvalid = errors.New("invalid desktop OAuth configuration")
var ErrUnavailable = errors.New("desktop OAuth unavailable")

// SaltSource must read the current controlled salt on every call. Neither the
// salt nor an underlying OS/configuration error may appear in public replies.
type SaltSource func() ([]byte, error)

// FileSalt reads 32..64 raw secret bytes from a controlled regular-file mount.
// It deliberately does not trim, decode or fall back to an older salt.
func FileSalt(path string) SaltSource {
	return func() ([]byte, error) {
		if !filepath.IsAbs(path) {
			return nil, ErrUnavailable
		}
		file, e := os.Open(path)
		if e != nil {
			return nil, ErrUnavailable
		}
		defer file.Close()
		if info, e := file.Stat(); e != nil || !info.Mode().IsRegular() {
			return nil, ErrUnavailable
		}
		value, e := io.ReadAll(io.LimitReader(file, 65))
		if e != nil || len(value) < 32 || len(value) > 64 {
			return nil, ErrUnavailable
		}
		return value, nil
	}
}

type SourceKeys struct {
	station  string
	salt     SaltSource
	gateways []netip.Prefix
}

// NewSourceKeys explicitly selects direct mode (no gateways) or a single-hop
// ingress which overwrites X-Forwarded-For and is protected from direct access.
// Configuration alone does not prove that the ingress enforces that contract.
func NewSourceKeys(station string, salt SaltSource, gateways []netip.Prefix) (*SourceKeys, error) {
	id, e := uuid.Parse(station)
	if e != nil || id.Version() != 7 || id.String() != station || salt == nil {
		return nil, ErrInvalid
	}
	for _, p := range gateways {
		if !p.IsValid() || p.Bits() == 0 || p != p.Masked() || p.Addr().Is4In6() || p.Addr().Zone() != "" {
			return nil, ErrInvalid
		}
	}
	return &SourceKeys{station: station, salt: salt, gateways: slices.Clone(gateways)}, nil
}

func sourceIP(raw string) (netip.Addr, bool) {
	ip, e := netip.ParseAddr(raw)
	if e != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}

func (s *SourceKeys) Key(r *http.Request) (string, error) {
	if s == nil || s.salt == nil || r == nil {
		return "", ErrUnavailable
	}
	host, port, e := net.SplitHostPort(r.RemoteAddr)
	ip, ok := sourceIP(host)
	if e != nil || port == "" || !ok {
		return "", ErrUnavailable
	}
	if len(s.gateways) > 0 {
		trusted := false
		for _, prefix := range s.gateways {
			trusted = trusted || prefix.Contains(ip)
		}
		values := r.Header.Values("X-Forwarded-For")
		if !trusted || len(values) != 1 || strings.TrimSpace(values[0]) != values[0] {
			return "", ErrUnavailable
		}
		ip, ok = sourceIP(values[0])
		if !ok {
			return "", ErrUnavailable
		}
	}
	salt, e := s.salt()
	if e != nil || len(salt) < 32 || len(salt) > 64 {
		return "", ErrUnavailable
	}
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte("vf-desktop-source-v1\x00" + s.station + "\x00" + ip.String()))
	return hex.EncodeToString(mac.Sum(nil)), nil
}
