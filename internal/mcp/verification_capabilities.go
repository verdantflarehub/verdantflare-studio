package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
	clientv3 "go.etcd.io/etcd/client/v3"
)

var ErrVerificationRegistry = errors.New("current verification capabilities unavailable")

// Registration envelopes are closed protocols, but inputSchema is an opaque
// JSON Schema: null defaults and const:null are legitimate schema values.
// Validate duplicates/bounds for the entire value, then close only the envelope.
func decodeVerificationRegistration(raw []byte) (ServiceRegistration, error) {
	var empty ServiceRegistration
	b, err := strictjson.ReadValue(bytes.NewReader(raw), 256<<10)
	if err != nil {
		return empty, ErrVerificationRegistry
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(b, &fields) != nil || len(fields) != 6 {
		return empty, ErrVerificationRegistry
	}
	for _, key := range []string{"domain", "endpoint", "health_endpoint", "version", "updated_at", "tools"} {
		if _, ok := fields[key]; !ok {
			return empty, ErrVerificationRegistry
		}
	}
	var tools []map[string]json.RawMessage
	if json.Unmarshal(fields["tools"], &tools) != nil || tools == nil {
		return empty, ErrVerificationRegistry
	}
	for _, tool := range tools {
		if len(tool) != 3 {
			return empty, ErrVerificationRegistry
		}
		for _, key := range []string{"name", "description", "inputSchema"} {
			if _, ok := tool[key]; !ok {
				return empty, ErrVerificationRegistry
			}
		}
		if bytes.Equal(bytes.TrimSpace(tool["name"]), []byte("null")) || bytes.Equal(bytes.TrimSpace(tool["description"]), []byte("null")) {
			return empty, ErrVerificationRegistry
		}
	}
	var r ServiceRegistration
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&r) != nil {
		return empty, ErrVerificationRegistry
	}
	if decoder.Decode(new(any)) != io.EOF {
		return empty, ErrVerificationRegistry
	}
	return r, nil
}

type verificationCapabilityDomain struct {
	Domain  string           `json:"domain"`
	Version string           `json:"version"`
	Tools   []ToolDefinition `json:"tools"`
}

func verificationDomains(required []string) ([]string, bool) {
	if len(required) == 0 || len(required) > 32 {
		return nil, false
	}
	domains := append([]string(nil), required...)
	sort.Strings(domains)
	for i, d := range domains {
		if !domainPattern.MatchString(d) || (i > 0 && d == domains[i-1]) {
			return nil, false
		}
	}
	return domains, true
}

func verificationCapabilityDigest(resp *clientv3.GetResponse, required []string) (string, error) {
	domains, ok := verificationDomains(required)
	if !ok || resp == nil || resp.Header == nil || resp.Header.Revision < 1 || resp.More || len(resp.Kvs) > 256 || resp.Count != int64(len(resp.Kvs)) {
		return "", ErrVerificationRegistry
	}
	registered := make(map[string]ServiceRegistration, len(resp.Kvs))
	total := 0
	for _, kv := range resp.Kvs {
		if kv == nil {
			return "", ErrVerificationRegistry
		}
		total += len(kv.Key) + len(kv.Value)
		if total > 1<<20 {
			return "", ErrVerificationRegistry
		}
		registration, err := decodeVerificationRegistration(kv.Value)
		if err != nil || !validRegistration(string(kv.Key), registration) {
			return "", ErrVerificationRegistry
		}
		if _, duplicate := registered[registration.Domain]; duplicate {
			return "", ErrVerificationRegistry
		}
		registered[registration.Domain] = registration
	}
	entries := make([]verificationCapabilityDomain, 0, len(domains))
	for _, d := range domains {
		r, exists := registered[d]
		if !exists {
			return "", ErrVerificationRegistry
		}
		tools := append([]ToolDefinition{}, r.Tools...)
		sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
		entries = append(entries, verificationCapabilityDomain{d, r.Version, tools})
	}
	raw, e := json.Marshal(entries)
	if e != nil {
		return "", ErrVerificationRegistry
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// CurrentVerificationCapabilities is a fresh linearizable registry read. It
// never consults g.services, starts discovery, probes endpoints or grants tool
// permissions. Required domains come from controlled constructor configuration.
func (g *Gateway) CurrentVerificationCapabilities(ctx context.Context, required []string) (string, error) {
	if g == nil || g.client == nil {
		return "", ErrVerificationRegistry
	}
	domains, ok := verificationDomains(required)
	if !ok {
		return "", ErrVerificationRegistry
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	resp, e := g.client.Get(ctx, ServicesPrefix, clientv3.WithPrefix(), clientv3.WithLimit(257))
	if e != nil {
		return "", ErrVerificationRegistry
	}
	return verificationCapabilityDigest(resp, domains)
}
