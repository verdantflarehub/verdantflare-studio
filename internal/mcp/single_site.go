package mcp

import (
	"context"
	"strings"
)

type siteOAuthKey struct{}

// WithSiteOAuth prevents legacy default-project injection on agent calls.
func WithSiteOAuth(ctx context.Context) context.Context {
	return context.WithValue(ctx, siteOAuthKey{}, true)
}

// Only established business domains are covered by vf:mcp. A new domain
// needs a scope review, while new tools in these domains use live discovery.
func siteBusinessTool(name string) bool {
	if privateTelaTool(name) || legacyMusicImport(name) || legacyVideoImport(name) || legacyImageImport(name) {
		return false
	}
	domain, operation, ok := strings.Cut(name, ".")
	if !ok || operation == "" {
		return false
	}
	switch domain {
	case "speech":
		_, known := speechInputs[name]
		return known
	case "tela":
		return operation == "render" || operation == "status" || operation == "budget"
	case "project", "artifact", "world", "photocraft", "tryon", "image", "imagegen", "imageedit", "imagemoss", "imagesr", "facefusion", "video", "videoh3", "h3charswap", "h3motion", "videolipsync", "music", "music3", "acestep", "uvr5", "rvc", "yue2", "indextts2", "cosyvoice3", "worldmirror", "world3dgs", "worlddlss5", "blender", "audio", "resources", "chatgpt", "google", "googleflow", "grok", "higgsfield", "midjourney", "apimart", "fal", "comfyui":
		return true
	}
	// Music also exposes operations under shared prefixes such as asset
	// and workflow. Restrict those prefixes to registered audio operations.
	return audioToolAllowed(name)
}

func SiteTools(tools []ToolDefinition) []ToolDefinition {
	selected := tools[:0]
	for _, tool := range tools {
		if siteBusinessTool(tool.Name) && fixedImageDefinition(tool) && fixedSpeechDefinition(tool) {
			selected = append(selected, tool)
		}
	}
	return selected
}
