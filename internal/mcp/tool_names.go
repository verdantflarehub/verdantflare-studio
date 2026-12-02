package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
)

const PortableToolNameProfile = "portable-v1"
const ToolNameProfileKey = "verdantflare.ai/tool-name-profile"
const ToolNameDigestKey = "verdantflare.ai/tool-name-map-digest"
const CanonicalToolMarker = "VF canonical tool: "

// PortableToolDirectory is a request-local explicit dispatch map. It never
// reverse-decodes arbitrary input or changes arguments, schemas or permissions.
type PortableToolDirectory struct {
	Tools     []ToolDefinition
	Canonical map[string]string
	Digest    string
}

func PortableTools(source []ToolDefinition) (PortableToolDirectory, error) {
	out := PortableToolDirectory{Tools: make([]ToolDefinition, 0, len(source)), Canonical: map[string]string{}}
	if len(source) > 2048 {
		return out, errors.New("tool-name profile unavailable")
	}
	ordered := append([]ToolDefinition(nil), source...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Name < ordered[j].Name })
	var mapping strings.Builder
	for _, tool := range ordered {
		if !toolPattern.MatchString(tool.Name) || strings.Contains(tool.Description, CanonicalToolMarker) {
			return PortableToolDirectory{}, errors.New("tool-name profile unavailable")
		}
		canonical := tool.Name
		visible := strings.ReplaceAll(strings.ReplaceAll(canonical, "_", "_u"), ".", "__")
		if len(visible) > 48 || out.Canonical[visible] != "" {
			return PortableToolDirectory{}, errors.New("tool-name profile unavailable")
		}
		out.Canonical[visible] = canonical
		mapping.WriteString(canonical + "\t" + visible + "\n")
		tool.Name = visible
		tool.Description += "\n\n" + CanonicalToolMarker + canonical + "."
		out.Tools = append(out.Tools, tool)
	}
	sum := sha256.Sum256([]byte(mapping.String()))
	out.Digest = "sha256:" + hex.EncodeToString(sum[:])
	return out, nil
}
