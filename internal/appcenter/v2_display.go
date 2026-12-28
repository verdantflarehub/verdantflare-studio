package appcenter

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// CanonicalGroups is the platform directory order and Chinese label set. It is
// presentation policy only and never affects actions or entry binding.
var CanonicalGroups = map[string]Group{
	"image":   {ID: "image", Label: "图像", Order: 10},
	"music":   {ID: "music", Label: "音乐", Order: 20},
	"video":   {ID: "video", Label: "视频", Order: 30},
	"channel": {ID: "channel", Label: "渠道管理", Order: 35},
	"desktop": {ID: "desktop", Label: "创作工具", Order: 40},
	"system":  {ID: "system", Label: "系统", Order: 50},
}

// NonCanonicalGroupOrder keeps unregistered groups after every canonical group
// while preserving their upstream relative order.
func NonCanonicalGroupOrder(upstream int) int {
	return min(1000+max(upstream, 0), 1000000)
}

var v2IconRefPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)

// ValidV2IconRef reports whether value satisfies the v2 display.iconRef contract.
func ValidV2IconRef(value string) bool { return v2IconRefPattern.MatchString(value) }

// ValidV2Description reports whether value fits the v2 display.description contract.
func ValidV2Description(value string) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= 2000
}

// CatalogV2Details exposes the Hub catalog display and sort order of one fact.
// hasMarketMeta is false when the catalog carries no published market copy.
func CatalogV2Details(f Fact) (display Display, sortOrder *int, hasMarketMeta bool) {
	display, _, _, sortOrder, hasMarketMeta = catalogDetails(f)
	return display, sortOrder, hasMarketMeta
}

var appBrandIcons = map[string]string{
	"chatgpt":     "brand:chatgpt",
	"grok":        "brand:grok",
	"google":      "brand:google",
	"google-flow": "brand:google",
	"fal":         "brand:fal",
	"higgsfield":  "brand:higgsfield",
	"midjourney":  "brand:midjourney",
	"apimart":     "brand:apimart",
	"jimeng":      "brand:jimeng",
	"muse":        "brand:muse",
	"blender":     "brand:blender",
	"comfyui":     "brand:comfyui",
}

var publisherBrandIcons = map[string]string{
	"vf":           "brand:vf",
	"verdantflare": "brand:vf",
	"minimax":      "brand:minimax",
	"github":       "brand:github",
	"blender":      "brand:blender",
	"comfyui":      "brand:comfyui",
}

// renderableIconRefs is the brand set the Studio AppIcon can draw. Any other
// value would render as the generic placeholder, so it is treated as absent.
var renderableIconRefs = map[string]bool{
	"brand:vf": true, "brand:minimax": true, "brand:github": true, "brand:blender": true,
	"brand:comfyui": true, "brand:higgsfield": true, "brand:fal": true, "brand:google": true,
	"brand:chatgpt": true, "brand:grok": true, "brand:midjourney": true, "brand:apimart": true, "brand:jimeng": true,
	"brand:muse": true,
}

// ResolveIconRef picks the first renderable candidate. A generic brand:vf mark
// yields to the dedicated brand of a well-known channel App; with no usable
// candidate the App/publisher fallback applies.
func ResolveIconRef(appID string, publisherID *string, candidates ...string) *string {
	for _, icon := range candidates {
		if !renderableIconRefs[icon] {
			continue
		}
		if specific, ok := appBrandIcons[strings.ToLower(appID)]; ok && icon == "brand:vf" {
			return Text(specific)
		}
		return Text(icon)
	}
	return FallbackIconRef(appID, publisherID)
}

// FallbackIconRef derives a brand icon for a listed App without registered
// icon metadata: well-known channel Apps first, then the publisher brand.
func FallbackIconRef(appID string, publisherID *string) *string {
	if icon, ok := appBrandIcons[strings.ToLower(appID)]; ok {
		return Text(icon)
	}
	if publisherID != nil {
		if icon, ok := publisherBrandIcons[strings.ToLower(*publisherID)]; ok {
			return Text(icon)
		}
	}
	return nil
}
