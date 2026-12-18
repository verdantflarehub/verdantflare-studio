package mcp

import (
	"encoding/json"
	"sort"
	"strings"
)

// OperatorCapability includes only declared tools eligible for current routing.
type OperatorCapability struct {
	AppID        string   `json:"app_id"`
	Capabilities []string `json:"capabilities"`
}

func mediaDomain(domain string) bool {
	switch domain {
	case "image", "speech", "world", "music", "video":
		return true
	}
	return false
}

// OperatorCapabilities uses the same installation, endpoint and release checks
// as calls. A runtime registration alone cannot advertise an operator.
func (g *Gateway) OperatorCapabilities(domain string) []OperatorCapability {
	out := []OperatorCapability{}
	if g == nil || !mediaDomain(domain) {
		return out
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	routes := g.resolveToolTableLocked()
	for appID, fact := range g.installedFacts {
		if fact.State != "installed" || fact.DesiredState == "stopped" || g.stoppedApps[appID] {
			continue
		}
		names := []string{}
		seen := map[string]bool{}
		for _, name := range fact.Capabilities {
			route, ok := routes[name]
			if ok && route.hasRelease && route.ownerKey == appID && !seen[name] {
				names = append(names, name)
				seen[name] = true
			}
		}
		if len(names) == 0 {
			continue
		}
		if operatorMediaDomain(fact.MediaDomain, appID, names) != domain {
			continue
		}
		sort.Strings(names)
		out = append(out, OperatorCapability{AppID: appID, Capabilities: names})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AppID < out[j].AppID })
	return out
}

// Infer only from tools that passed installed-release routing validation.
// Conflicting legacy declarations fail closed instead of leaking into two domains.
func operatorMediaDomain(explicit, appID string, tools []string) string {
	if mediaDomain(explicit) {
		return explicit
	}
	if explicit != "" && explicit != "system" {
		return ""
	}
	domain := ""
	add := func(candidate string) bool {
		if domain != "" && domain != candidate {
			return false
		}
		domain = candidate
		return true
	}
	for _, candidate := range []string{"speech", "world", "image", "music", "video"} {
		if strings.HasPrefix(appID, candidate+"-") || candidate == "speech" && appID == "indextts2" {
			if !add(candidate) {
				return ""
			}
		}
	}
	prefixes := map[string][]string{
		"speech": {"indextts2.", "cosyvoice3."},
		"world":  {"worldmirror.", "world3dgs.", "worlddlss5."},
		"image":  {"imagesr.", "imagemoss.", "facefusion."},
		"music":  {"music3.", "acestep.", "uvr5.", "rvc.", "yue2."},
		"video":  {"tela.", "videolipsync.", "h3charswap.", "h3motion.", "videoh3."},
	}
	for candidate, list := range prefixes {
		for _, prefix := range list {
			for _, name := range tools {
				if strings.HasPrefix(name, prefix) && !add(candidate) {
					return ""
				}
			}
		}
	}
	return domain
}

// Preserve opaque fields/numbers while projecting one snapshot into both MCP
// structuredContent and JSON text fallbacks. Error responses remain unchanged.
func (g *Gateway) projectOperatorCapabilities(name string, raw json.RawMessage) json.RawMessage {
	domain, found := strings.CutSuffix(name, ".capabilities")
	if !found || !mediaDomain(domain) {
		return raw
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(raw, &result) != nil || result == nil || string(result["isError"]) == "true" {
		return raw
	}
	blocks, _ := json.Marshal(g.OperatorCapabilities(domain))
	merge := func(value json.RawMessage) json.RawMessage {
		var object map[string]json.RawMessage
		if json.Unmarshal(value, &object) != nil || object == nil {
			return value
		}
		object["operators"] = blocks
		encoded, _ := json.Marshal(object)
		return encoded
	}
	if structured, ok := result["structuredContent"]; ok {
		result["structuredContent"] = merge(structured)
	}
	var content []map[string]json.RawMessage
	if json.Unmarshal(result["content"], &content) == nil {
		for _, item := range content {
			var kind, value string
			_ = json.Unmarshal(item["type"], &kind)
			if kind == "text" && json.Unmarshal(item["text"], &value) == nil {
				item["text"], _ = json.Marshal(string(merge(json.RawMessage(value))))
			}
		}
		result["content"], _ = json.Marshal(content)
	}
	if _, ok := result["content"]; !ok {
		if _, ok := result["structuredContent"]; !ok {
			return merge(raw)
		}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return raw
	}
	return encoded
}
