package mcp

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// In-process callers may use typed maps and slices. Validate the same JSON
// representation as a remote call without mutating the forwarded arguments.
func normalizedBusinessArgs(args map[string]any) (map[string]any, bool) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value map[string]any
	err = dec.Decode(&value)
	return value, err == nil
}

func validBusinessMedia(args map[string]any, domain string) bool {
	value, ok := normalizedBusinessArgs(args)
	return ok && validBusinessValue(value, domain, "")
}

// Media data URIs can carry percent-encoded bytes without a base64 marker.
const inlineMediaPattern = `data:\s*(?:(?:(?:audio|image|video)/[^,;\s]+|application/octet-stream)\s*(?:;[^,]*)?|[^,\s]*;\s*base64\s*),`

var inlineMedia = regexp.MustCompile(`(?i)` + inlineMediaPattern)

// Compare reserved names only. Never rewrite the user's keys before forwarding.
func compactMediaKey(key string) string {
	return strings.ReplaceAll(strings.ReplaceAll(key, "_", ""), "-", "")
}

func validResultLocator(args map[string]any, key string) bool {
	id, ok := args[key].(string)
	if !ok || strings.TrimSpace(id) == "" {
		return false
	}
	pid, _ := args["project_id"].(string)
	return len(args) == 1 || key == "task_id" && len(args) == 2 && project.ValidID(pid)
}

func transportField(key string) bool {
	switch compactMediaKey(key) {
	case "returnfile", "includefile", "returnmedia", "includemedia":
		return true
	case "inputstream", "outputstream", "filestream", "bytestream", "mediastream", "audiostream", "videostream", "imagestream",
		"chunkdata", "uploadchunk", "downloadchunk", "chunkbytes", "chunkb64",
		"audiobytes", "videobytes", "imagebytes", "filebytes", "mediabytes", "rawbytes", "contentbytes",
		"audiob64", "videob64", "imageb64", "fileb64", "mediab64", "rawb64", "contentb64":
		return true
	case "content", "contentref", "sourcecontentref", "cref", "contentpath", "base64", "datab64", "bytes", "data", "blob",
		"chunks", "chunk", "chunkindex", "chunksize", "chunkoffset", "chunkcount", "uploadid", "importid",
		"original", "returnoriginal", "includeoriginal", "file", "filename", "url", "uri", "path", "dataurl",
		"sourceurl", "downloadurl", "uploadurl", "audiourl", "videourl", "imageurl", "downloadpath", "filepath", "localpath", "storeid":
		return true
	}
	return strings.HasSuffix(key, "_url") || strings.HasSuffix(key, "_uri") || strings.HasSuffix(key, "_path") || strings.HasSuffix(key, "base64") || strings.HasSuffix(key, "_b64") || strings.HasSuffix(key, "_bytes")
}

// Version selection, revocation and the WAV basename are root arguments only.
func privateMediaField(name, key string, root bool) bool {
	if projectDocumentField(name, key, root) {
		return false
	}
	if root && (name == "image.result" && key == "original" ||
		name == "image.import_delete" && key == "import_id" ||
		name == "music.audio.bind" && key == "filename") {
		return false
	}
	key = strings.ToLower(key)
	return transportField(key) || videoMediaTool(name) && privateVideoBinding(key)
}

func mediaTransportSchemaSafe(name string, value any, depth int) bool {
	return checkMediaSchema(name, value, depth, depth == 0, nil)
}

// Speech publishes a shared definitions table. Only the local definitions
// reachable from this tool describe its inputs. Visit each at most once.
type speechSchemaRefs struct {
	defs map[string]any
	seen map[string]bool
}

func checkMediaSchema(name string, value any, depth int, root bool, refs *speechSchemaRefs) bool {
	if depth > 64 {
		return false
	}
	switch node := value.(type) {
	case map[string]any:
		format, _ := node["format"].(string)
		encoding, _ := node["contentEncoding"].(string)
		if encoding != "" || strings.EqualFold(format, "binary") || strings.EqualFold(format, "byte") {
			return false
		}
		if ref, exists := node["$ref"]; refs != nil && exists {
			path, _ := ref.(string)
			key, local := strings.CutPrefix(path, "#/$defs/")
			def, ok := refs.defs[key].(map[string]any)
			if !local || !ok || key == "" || strings.ContainsAny(key, "/~") {
				return false
			}
			if !refs.seen[key] {
				refs.seen[key] = true
				if !checkMediaSchema(name, def, depth+1, false, refs) {
					return false
				}
			}
		}
		props, _ := node["properties"].(map[string]any)
		for key, spec := range props {
			if privateMediaField(name, key, root) || !validMusicSchemaField(name, strings.ToLower(key), spec) {
				return false
			}
		}
		// A sibling branch can require fields absent from its own properties.
		switch required := node["required"].(type) {
		case []any:
			for _, item := range required {
				if key, ok := item.(string); !ok || privateMediaField(name, key, root) {
					return false
				}
			}
		case []string:
			for _, key := range required {
				if privateMediaField(name, key, root) {
					return false
				}
			}
		}
		for keyword, child := range node {
			if refs != nil && depth == 0 && keyword == "$defs" {
				continue
			}
			// Composition branches constrain the same object, unlike properties or items.
			same := keyword == "oneOf" || keyword == "allOf" || keyword == "anyOf" ||
				keyword == "if" || keyword == "then" || keyword == "else" || keyword == "not"
			if !checkMediaSchema(name, child, depth+1, root && same, refs) {
				return false
			}
		}
	case []any:
		for _, child := range node {
			if !checkMediaSchema(name, child, depth+1, root, refs) {
				return false
			}
		}
	}
	return true
}

func fixedVisualDefinition(t ToolDefinition) bool {
	domain, _, _ := strings.Cut(t.Name, ".")
	switch domain {
	case "image", "imagegen", "imageedit", "imagemoss", "imagesr", "facefusion":
		return mediaTransportSchemaSafe(t.Name, t.InputSchema, 0)
	}
	return !videoMediaTool(t.Name) || mediaTransportSchemaSafe(t.Name, t.InputSchema, 0)
}

func mediaIDFields(key string, music bool) (single, many bool) {
	if music {
		switch key {
		case "audio_asset_id", "source_audio_asset_id", "instrumental_asset_id", "vocal_asset_id", "female_asset_id", "male_asset_id", "voice_prefix_asset_id", "backing_vocal_asset_id", "carrier_asset_id":
			return true, false
		case "audio_asset_ids", "additional_vocal_asset_ids":
			return false, true
		}
	}
	compact := compactMediaKey(key)
	return strings.HasSuffix(compact, "artifactid"), strings.HasSuffix(compact, "artifactids")
}

// Only the private Video bridge may supply cache bindings.
func privateVideoBinding(key string) bool {
	switch compactMediaKey(key) {
	case "fixedsourceid", "fixedaudioid", "fixedmotioninputs", "fixedswapinputs",
		"fixedinputs", "stationinputs", "inputsha256":
		return true
	}
	return false
}

func validBusinessValue(value any, domain, field string) bool {
	if domain == "video" && field == "references" {
		if refs, ok := value.(map[string]any); ok && !validExplicitVideoFrames(refs) {
			return false
		}
	}
	// Shot keys are user-chosen asset names. Each value must be one fixed
	// image version, including in the arguments of a budget request.
	if domain == "video-shot" && field == "bindings" {
		bindings, ok := value.(map[string]any)
		if !ok {
			return false
		}
		for _, v := range bindings {
			id, _ := v.(string)
			if !validMediaID(id) {
				return false
			}
		}
		return true
	}
	switch node := value.(type) {
	case string:
		if inlineMedia.MatchString(node) {
			return false
		}
		if domain != "image" {
			switch field {
			case "prompt", "negative_prompt", "lyrics", "text", "title", "caption", "description":
				return true
			}
		}
		return !imageTransport.MatchString(node)
	case []any:
		for _, child := range node {
			if !validBusinessValue(child, domain, field) {
				return false
			}
		}
	case map[string]any:
		for raw, v := range node {
			key := strings.ToLower(raw)
			if domain == "tryon" || domain == "photocraft" {
				switch compactMediaKey(key) {
				case "upload", "uploadaccess", "sourcefileid", "patchfileid", "maskfileid":
					return false
				}
			}
			if (domain == "video" || domain == "video-shot") && privateVideoBinding(key) {
				return false
			}
			if transportField(key) {
				return false
			}
			single, many := mediaIDFields(key, domain == "music")
			if domain == "image" {
				switch key {
				case "channel_authority", "comfyui_authority", "channel_runtime", "comfyui_workflow":
					return false
				}
				single = single || key == "mask"
				many = many || key == "reference_images"
			}
			if v == nil {
				continue
			}
			switch {
			case single:
				id, _ := v.(string)
				if !validMediaID(id) {
					return false
				}
			case many:
				ids, ok := v.([]any)
				if !ok || domain == "image" && len(ids) > 32 {
					return false
				}
				for _, item := range ids {
					id, _ := item.(string)
					if !validMediaID(id) {
						return false
					}
				}
			default:
				if !validBusinessValue(v, domain, key) {
					return false
				}
			}
		}
	}
	return true
}
